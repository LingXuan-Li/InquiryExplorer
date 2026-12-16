package function

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"InquiryExplorer/database"
	"InquiryExplorer/file"

	"gorm.io/gorm"
)

// desktopRefreshInterval is the minimum time between two background rescans
// triggered by GetDesktopInfo calls.
const desktopRefreshInterval = 10 * time.Second

// DesktopCache keeps the desktop tree in memory.
//
//   - Start loads the tree from SQLite in the background right after launch.
//   - Get returns the in-memory tree immediately.
//   - A rescan runs in the background; only when it finds a difference is the
//     database updated and the in-memory tree replaced.
//
// The tree is never modified after it has been stored, so it can be read
// (and serialized for JavaScript) without holding a lock.
type DesktopCache struct {
	db     *gorm.DB
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu   sync.RWMutex
	tree *file.FolderInfo
	sig  map[string]string

	ready     chan struct{}
	readyOnce sync.Once

	// refreshMu serializes scans. Background refreshes use TryLock and give
	// up if a scan is already running; foreground refreshes wait.
	refreshMu  sync.Mutex
	foreground atomic.Bool
	lastCheck  atomic.Int64 // UnixNano of the last finished comparison
	version    atomic.Int64
}

func NewDesktopCache(db *gorm.DB) *DesktopCache {
	ctx, cancel := context.WithCancel(context.Background())
	return &DesktopCache{
		db:     db,
		ctx:    ctx,
		cancel: cancel,
		ready:  make(chan struct{}),
	}
}

// Start loads the cached tree and then refreshes it, without blocking.
func (c *DesktopCache) Start() {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()

		tree, err := database.GetDesktopFiles(c.db)
		if err != nil {
			log.Printf("desktop cache preload: %v", err)
		} else if tree != nil {
			c.setTree(tree)
		}
		c.readyOnce.Do(func() { close(c.ready) })

		// With nothing cached the first GetDesktopInfo call scans on demand.
		if c.snapshot() != nil {
			c.backgroundRefresh()
		}
	}()
}

// Stop cancels background work and waits briefly for it to finish.
// Call it before closing the database.
func (c *DesktopCache) Stop() {
	c.cancel()
	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		log.Println("desktop cache: background work did not stop in time")
	}
}

// Ready reports whether the initial load from SQLite has finished.
func (c *DesktopCache) Ready() bool {
	select {
	case <-c.ready:
		return true
	default:
		return false
	}
}

// ForegroundScanning reports whether a scan that a caller is waiting for
// (forced refresh or first run without cache) is in progress.
func (c *DesktopCache) ForegroundScanning() bool {
	return c.foreground.Load()
}

// Version increases every time the in-memory tree is replaced. The frontend
// can poll it and call GetDesktopInfo again when it changes.
func (c *DesktopCache) Version() int64 {
	return c.version.Load()
}

// Get returns the desktop tree.
//
// Without forceRefresh it returns the in-memory tree immediately and, if the
// last check is old enough, starts a background rescan. A scan is run in the
// foreground only when forceRefresh is set or nothing is cached yet.
func (c *DesktopCache) Get(forceRefresh bool) (*file.FolderInfo, error) {
	select {
	case <-c.ready:
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}

	if !forceRefresh {
		if tree := c.snapshot(); tree != nil {
			c.maybeRefreshAsync()
			return tree, nil
		}
	}
	return c.refreshForeground(forceRefresh)
}

func (c *DesktopCache) snapshot() *file.FolderInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.tree
}

func (c *DesktopCache) setTree(tree *file.FolderInfo) {
	sig := treeSignature(tree)
	c.mu.Lock()
	c.tree = tree
	c.sig = sig
	c.mu.Unlock()
	c.version.Add(1)
}

func (c *DesktopCache) maybeRefreshAsync() {
	if c.ctx.Err() != nil {
		return
	}
	last := c.lastCheck.Load()
	now := time.Now().UnixNano()
	if now-last < int64(desktopRefreshInterval) {
		return
	}
	// Only one caller wins, so a burst of calls starts a single rescan.
	if !c.lastCheck.CompareAndSwap(last, now) {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.backgroundRefresh()
	}()
}

func (c *DesktopCache) backgroundRefresh() {
	if !c.refreshMu.TryLock() {
		return
	}
	defer c.refreshMu.Unlock()
	if c.ctx.Err() != nil {
		return
	}

	fresh, err := file.GetDesktopInfo()
	if err != nil {
		log.Printf("desktop background scan: %v", err)
		return
	}
	if c.ctx.Err() != nil {
		return
	}
	if _, err := c.applyLocked(fresh); err != nil {
		log.Printf("desktop background update: %v", err)
	}
}

func (c *DesktopCache) refreshForeground(force bool) (*file.FolderInfo, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	// A background refresh may have filled the cache while we waited.
	if !force {
		if tree := c.snapshot(); tree != nil {
			return tree, nil
		}
	}

	c.foreground.Store(true)
	defer c.foreground.Store(false)

	fresh, err := file.GetDesktopInfo()
	if err != nil {
		return nil, err
	}
	if _, err := c.applyLocked(fresh); err != nil {
		return nil, err
	}
	return fresh, nil
}

// applyLocked compares a fresh scan with the cache and, only when they
// differ, writes the difference to SQLite and replaces the in-memory tree.
// refreshMu must be held.
func (c *DesktopCache) applyLocked(fresh *file.FolderInfo) (bool, error) {
	freshSig := treeSignature(fresh)

	c.mu.RLock()
	same := c.tree != nil && sameSignature(c.sig, freshSig)
	c.mu.RUnlock()

	c.lastCheck.Store(time.Now().UnixNano())
	if same {
		return false, nil
	}

	if err := database.SaveDesktopFiles(c.db, fresh); err != nil {
		return false, err
	}
	c.setTree(fresh)
	return true, nil
}

// treeSignature flattens a tree into path -> "size|modtime" (folders map to
// an empty string) so that two trees can be compared cheaply.
func treeSignature(root *file.FolderInfo) map[string]string {
	sig := make(map[string]string)
	var walk func(f *file.FolderInfo)
	walk = func(f *file.FolderInfo) {
		sig["d:"+f.Path] = ""
		for i := range f.Files {
			fi := &f.Files[i]
			sig["f:"+fi.Path] = fmt.Sprintf("%d|%s", fi.Size, fi.ModTime)
		}
		for i := range f.Folders {
			walk(&f.Folders[i])
		}
	}
	if root != nil {
		walk(root)
	}
	return sig
}

func sameSignature(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}
