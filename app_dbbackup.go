//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/dbbackup"
)

func (a *App) dbBackupManager() (*dbbackup.Manager, bool, error) {
	a.stateMu.RLock()
	initErr := a.initErr
	mgr := a.dbBackupMgr
	mysqlDriver := a.mysql
	runningFn := a.dbBackupRunningFn
	a.stateMu.RUnlock()

	if initErr != nil {
		return nil, false, initErr
	}
	if mgr == nil {
		return nil, false, errors.New("manajer snapshot database belum diinisialisasi")
	}

	running := false
	if runningFn != nil {
		running = runningFn()
	} else if mysqlDriver != nil {
		running = mysqlDriver.Status().Running
	}
	return mgr, running, nil
}

func (a *App) requireRunningDBBackupManager() (*dbbackup.Manager, error) {
	mgr, running, err := a.dbBackupManager()
	if err != nil {
		return nil, err
	}
	if !running {
		return nil, errors.New("MySQL/MariaDB sedang berhenti; nyalakan layanan database terlebih dahulu")
	}
	return mgr, nil
}

// ListUserDatabases returns non-system user databases when the database service is running.
func (a *App) ListUserDatabases() ([]string, error) {
	mgr, running, err := a.dbBackupManager()
	if err != nil {
		return nil, err
	}
	if !running {
		return []string{}, nil
	}
	return mgr.ListUserDatabases(context.Background())
}

// ListDatabaseSnapshots returns all .sql.gz snapshots stored under runtime/data/snapshots.
func (a *App) ListDatabaseSnapshots() ([]dbbackup.SnapshotInfo, error) {
	mgr, _, err := a.dbBackupManager()
	if err != nil {
		return nil, err
	}
	return mgr.ListSnapshots()
}

// CreateDatabaseSnapshot exports dbName atomically into <dataDir>/snapshots/<db>-<timestamp>.sql.gz.
func (a *App) CreateDatabaseSnapshot(dbName string) (dbbackup.SnapshotInfo, error) {
	mgr, err := a.requireRunningDBBackupManager()
	if err != nil {
		return dbbackup.SnapshotInfo{}, err
	}
	return mgr.CreateSnapshot(context.Background(), dbName)
}

// RestoreDatabaseFromSnapshot restores a stored snapshot into targetDB after a mandatory pre-restore backup.
func (a *App) RestoreDatabaseFromSnapshot(snapshotFileName string, targetDB string) (dbbackup.RestoreResult, error) {
	mgr, err := a.requireRunningDBBackupManager()
	if err != nil {
		return dbbackup.RestoreResult{}, err
	}
	return mgr.RestoreFromSnapshot(context.Background(), snapshotFileName, targetDB)
}

// SelectAndRestoreDatabaseFile opens a file picker for .sql/.sql.gz and restores into targetDB safely.
func (a *App) SelectAndRestoreDatabaseFile(targetDB string) (dbbackup.RestoreResult, error) {
	mgr, err := a.requireRunningDBBackupManager()
	if err != nil {
		return dbbackup.RestoreResult{}, err
	}
	if err := dbbackup.ValidateDatabaseName(targetDB); err != nil {
		return dbbackup.RestoreResult{}, err
	}

	if !a.dbRestoreDialogOpen.CompareAndSwap(false, true) {
		return dbbackup.RestoreResult{}, errors.New("dialog pemilihan file restore sedang terbuka")
	}
	defer a.dbRestoreDialogOpen.Store(false)

	var selectedPath string
	if a.pickDBRestoreFileFn != nil {
		selectedPath, err = a.pickDBRestoreFileFn(context.Background(), targetDB)
	} else {
		var ctx context.Context
		ctx, err = a.wailsContext()
		if err != nil {
			return dbbackup.RestoreResult{}, err
		}
		selectedPath, err = wailsRuntime.OpenFileDialog(ctx, wailsRuntime.OpenDialogOptions{
			Title: fmt.Sprintf("Pilih File .sql atau .sql.gz untuk Restore %s", targetDB),
			Filters: []wailsRuntime.FileFilter{
				{
					DisplayName: "SQL & Gzip Snapshot (*.sql, *.sql.gz)",
					Pattern:     "*.sql;*.sql.gz",
				},
				{
					DisplayName: "Gzip SQL Snapshot (*.sql.gz)",
					Pattern:     "*.sql.gz",
				},
				{
					DisplayName: "SQL Dump (*.sql)",
					Pattern:     "*.sql",
				},
			},
		})
	}
	if err != nil {
		return dbbackup.RestoreResult{}, err
	}
	if selectedPath == "" {
		return dbbackup.RestoreResult{
			Restored:  false,
			Cancelled: true,
			TargetDB:  targetDB,
			Message:   "Restore dibatalkan oleh pengguna.",
		}, nil
	}

	return mgr.RestoreFromExternalFile(context.Background(), selectedPath, targetDB)
}

// DeleteDatabaseSnapshot deletes a stored .sql.gz snapshot after path-traversal validation.
func (a *App) DeleteDatabaseSnapshot(snapshotFileName string) error {
	mgr, _, err := a.dbBackupManager()
	if err != nil {
		return err
	}
	return mgr.DeleteSnapshot(snapshotFileName)
}
