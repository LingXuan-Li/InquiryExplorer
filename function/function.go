package function

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"time"

	"InquiryExplorer/account"
	"InquiryExplorer/auth"
	"InquiryExplorer/database"
	"InquiryExplorer/file"
	"InquiryExplorer/scan"

	"gorm.io/gorm"
)

type App struct {
	AccountManager *account.Manager
	DB             *gorm.DB
	// Desktop keeps the desktop tree in memory. When nil, GetDesktopInfo
	// falls back to reading SQLite on every call.
	Desktop *DesktopCache
}

// Functions exposed to JavaScript.

func (a *App) GetStorageInfo() ([]scan.StorageInfo, error) {
	storage, err := scan.GetStorageInfo()
	if err != nil {
		return nil, err
	}

	return storage, nil
}

func (a *App) GetMemoryInfo() (scan.MemoryInfo, error) {
	return scan.GetMemoryInfo()
}

// Restart relaunches the current executable after the bridge call has returned.
func (a *App) Restart() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return err
	}
	args := append([]string(nil), os.Args[1:]...)

	time.AfterFunc(time.Second, func() {
		cmd := exec.Command(executable, args...)
		cmd.Dir = workingDirectory
		if err := cmd.Start(); err != nil {
			log.Printf("failed to restart application: %v", err)
			return
		}
		os.Exit(0)
	})
	return nil
}

// StoreFileBinary reads a file and stores its DEFLATE-compressed contents in SQLite.
func (a *App) StoreFileBinary(path string) (string, error) {
	data, err := file.ReadBinary(path)
	if err != nil {
		return "", err
	}
	return database.SaveBinary(a.DB, data)
}

// GetDesktopInfo returns the desktop tree.
//
// With the in-memory cache the cached tree is returned immediately and a
// rescan runs in the background; the database is updated only when something
// changed. Pass true to force a rescan and wait for it.
func (a *App) GetDesktopInfo(forceRefresh ...bool) (*file.FolderInfo, error) {
	force := len(forceRefresh) > 0 && forceRefresh[0]
	if a.Desktop != nil {
		return a.Desktop.Get(force)
	}
	return a.getDesktopInfoUncached(force)
}

// GetDesktopVersion returns a number that increases whenever the desktop
// tree changes in the background. Poll it and call GetDesktopInfo again when
// the value differs from the one seen last.
func (a *App) GetDesktopVersion() int64 {
	if a.Desktop == nil {
		return 0
	}
	return a.Desktop.Version()
}

// getDesktopInfoUncached is the original behavior without the memory cache.
func (a *App) getDesktopInfoUncached(forceRefresh bool) (*file.FolderInfo, error) {
	if forceRefresh {
		folder, err := file.GetDesktopInfo()
		if err != nil {
			return nil, err
		}
		if err := database.SaveDesktopFiles(a.DB, folder); err != nil {
			return nil, err
		}
		return folder, nil
	}

	// DBからキャッシュを取得
	cached, err := database.GetDesktopFiles(a.DB)
	if err != nil {
		return nil, err
	}

	// キャッシュが存在する場合
	if cached != nil {
		return cached, nil
	}

	// キャッシュがない場合は実際のファイル情報を取得
	folder, err := file.GetDesktopInfo()
	if err != nil {
		return nil, err
	}

	if err := database.SaveDesktopFiles(a.DB, folder); err != nil {
		return nil, err
	}

	return folder, nil
}

type DesktopProgress struct {
	Loading   bool   `json:"loading"`
	Percent   int    `json:"percent"`
	Scanned   int    `json:"scanned"`
	Total     int    `json:"total"`
	Retrieved int    `json:"retrieved"`
	Phase     string `json:"phase"`
}

// GetDesktopScanProgress reports progress that a waiting caller can see.
// Background refreshes are not reported, so the loading display does not
// appear while the cached tree is already on screen.
func (a *App) GetDesktopScanProgress() DesktopProgress {
	if a.Desktop != nil {
		if !a.Desktop.Ready() {
			read := database.GetDesktopReadProgress()
			return DesktopProgress{
				Loading: true, Percent: read.Percent, Retrieved: read.Retrieved,
				Total: read.Total, Phase: "records",
			}
		}
		if !a.Desktop.ForegroundScanning() {
			return DesktopProgress{}
		}
		scan := file.GetDesktopScanProgress()
		if scan.Loading {
			return DesktopProgress{
				Loading: true, Percent: scan.Percent, Scanned: scan.Scanned,
				Total: scan.Total, Phase: "files",
			}
		}
		return DesktopProgress{}
	}

	read := database.GetDesktopReadProgress()
	if read.Loading {
		return DesktopProgress{
			Loading: true, Percent: read.Percent, Retrieved: read.Retrieved,
			Total: read.Total, Phase: "records",
		}
	}

	scan := file.GetDesktopScanProgress()
	if scan.Loading {
		return DesktopProgress{
			Loading: true, Percent: scan.Percent, Scanned: scan.Scanned,
			Total: scan.Total, Phase: "files",
		}
	}
	return DesktopProgress{}
}

// RegisterGoogleAccount starts Google OAuth authentication.
func (a *App) RegisterGoogleAccount() error {
	if a.AccountManager == nil {
		return errors.New("account manager is not initialized")
	}

	_, err := auth.GoogleAuth(
		context.Background(),
		a.AccountManager,
	)
	if err != nil {
		return err
	}

	return nil
}

// GetAccounts returns all registered accounts.
func (a *App) GetAccounts() ([]account.Account, error) {
	if a.AccountManager == nil {
		return nil, errors.New("account manager is not initialized")
	}

	return a.AccountManager.List(), nil
}
