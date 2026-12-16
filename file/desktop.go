package file

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type FolderInfo struct {
	Name    string       `json:"name"`
	Path    string       `json:"path"`
	IsDir   bool         `json:"is_dir"`
	Folders []FolderInfo `json:"folders"`
	Files   []FileInfo   `json:"files"`
}

type FileInfo struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	IsDir        bool   `json:"is_dir"`
	BaseName     string `json:"baseName"`
	Extension    string `json:"extension"`
	Size         int64  `json:"size"`
	ReadableSize string `json:"readable_size"`
	Mode         string `json:"mode"`
	ModTime      string `json:"modTime"`
}

type DesktopScanProgress struct {
	Loading bool `json:"loading"`
	Percent int  `json:"percent"`
	Scanned int  `json:"scanned"`
	Total   int  `json:"total"`
}

var desktopProgress struct {
	sync.RWMutex
	DesktopScanProgress
}

func GetDesktopScanProgress() DesktopScanProgress {
	desktopProgress.RLock()
	defer desktopProgress.RUnlock()
	return desktopProgress.DesktopScanProgress
}

func updateDesktopScanProgress(progress DesktopScanProgress) {
	desktopProgress.Lock()
	desktopProgress.DesktopScanProgress = progress
	desktopProgress.Unlock()
}

func GetDesktopInfo() (*FolderInfo, error) {
	desktopPath, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	desktopPath = filepath.Join(desktopPath, "Desktop")

	total, err := countDesktopEntries(desktopPath)
	if err != nil {
		return nil, err
	}
	updateDesktopScanProgress(DesktopScanProgress{Loading: true, Total: total})

	scanned := 0
	folderInfo, err := searchFolder(desktopPath, func() {
		scanned++
		percent := 100
		if total > 0 {
			percent = scanned * 100 / total
			if percent > 99 {
				percent = 99
			}
		}
		updateDesktopScanProgress(DesktopScanProgress{
			Loading: true,
			Percent: percent,
			Scanned: scanned,
			Total:   total,
		})
	})
	if err != nil {
		updateDesktopScanProgress(DesktopScanProgress{})
		return nil, err
	}
	updateDesktopScanProgress(DesktopScanProgress{Percent: 100, Scanned: scanned, Total: total})

	return folderInfo, nil
}

func SearchFolder(path string) (*FolderInfo, error) {
	return searchFolder(path, nil)
}

func countDesktopEntries(path string) (int, error) {
	count := 0
	err := filepath.WalkDir(path, func(entryPath string, entry os.DirEntry, err error) error {
		if err != nil {
			if entryPath == path {
				return err
			}
			return nil
		}
		if entryPath != path {
			count++
		}
		return nil
	})
	return count, err
}

func searchFolder(path string, onEntry func()) (*FolderInfo, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("This path is not a directory: %s", absPath)
	}

	folder := &FolderInfo{
		Name:    info.Name(),
		Path:    absPath,
		IsDir:   true,
		Folders: make([]FolderInfo, 0),
		Files:   make([]FileInfo, 0),
	}

	entries, err := os.ReadDir(absPath)
	if err != nil {
		return nil, err
	}

	for _, entry := range entries {
		if onEntry != nil {
			onEntry()
		}
		entryPath := filepath.Join(absPath, entry.Name())

		if entry.IsDir() {
			subFolder, err := searchFolder(entryPath, onEntry)
			if err != nil {
				continue
			}

			folder.Folders = append(folder.Folders, *subFolder)
		} else {
			fileInfo, err := entry.Info()
			if err != nil {
				continue
			}

			extension := filepath.Ext(entry.Name())

			file := FileInfo{
				Name:         entry.Name(),
				Path:         entryPath,
				IsDir:        false,
				BaseName:     entry.Name()[:len(entry.Name())-len(extension)],
				Extension:    extension,
				Size:         fileInfo.Size(),
				ReadableSize: formatSize(fileInfo.Size()),
				Mode:         fileInfo.Mode().String(),
				ModTime:      fileInfo.ModTime().Format("2006-01-02 15:04:05"),
			}

			folder.Files = append(folder.Files, file)
		}
	}

	return folder, nil
}

func formatSize(size int64) string {
	const unit = 1024

	if size < unit {
		return fmt.Sprintf("%d B", size)
	}

	div, exp := int64(unit), 0

	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.2f %cB",
		float64(size)/float64(div),
		"KMGTPE"[exp])
}
