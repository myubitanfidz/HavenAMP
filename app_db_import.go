//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/core"
	"havenamp/internal/db"
	"havenamp/internal/drivers"
)

const dbImportCancelWaitTimeout = 5 * time.Second

// DatabaseImportStatus reports live or most recent streaming SQL import progress.
type DatabaseImportStatus struct {
	Running    bool   `json:"running"`
	Database   string `json:"database,omitempty"`
	FileName   string `json:"fileName,omitempty"`
	FilePath   string `json:"filePath,omitempty"`
	IsGzip     bool   `json:"isGzip,omitempty"`
	BytesRead  int64  `json:"bytesRead"`
	TotalBytes int64  `json:"totalBytes"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
	Completed  bool   `json:"completed,omitempty"`
	Error      string `json:"error,omitempty"`
}

type dbImportSession struct {
	cancel     context.CancelFunc
	done       chan struct{}
	database   string
	fileName   string
	filePath   string
	isGzip     bool
	bytesRead  atomic.Int64
	totalBytes int64
	startedAt  time.Time
}

func (s *dbImportSession) snapshotStatus() DatabaseImportStatus {
	return DatabaseImportStatus{
		Running:    true,
		Database:   s.database,
		FileName:   s.fileName,
		FilePath:   s.filePath,
		IsGzip:     s.isGzip,
		BytesRead:  s.bytesRead.Load(),
		TotalBytes: s.totalBytes,
		StartedAt:  s.startedAt.UTC().Format(time.RFC3339),
		DurationMs: time.Since(s.startedAt).Milliseconds(),
	}
}

// PickSQLDumpFile opens a single-instance native file dialog filtered to *.sql and *.sql.gz.
func (a *App) PickSQLDumpFile() ActionResult {
	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}
	if !a.sqlDialogOpen.CompareAndSwap(false, true) {
		return ActionResult{Success: false, Message: "Dialog pemilihan file SQL sedang terbuka"}
	}
	defer a.sqlDialogOpen.Store(false)

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	a.stateMu.RLock()
	pickFn := a.pickSQLFileFn
	a.stateMu.RUnlock()

	var selected string
	if pickFn != nil {
		selected, err = pickFn(snapshotContext(s))
	} else {
		if s.ctx == nil {
			return ActionResult{Success: false, Message: "Window context is not ready"}
		}
		selected, err = wailsRuntime.OpenFileDialog(s.ctx, wailsRuntime.OpenDialogOptions{
			Title: "Pilih File SQL Dump",
			Filters: []wailsRuntime.FileFilter{
				{
					DisplayName: "SQL & Gzip Dump (*.sql, *.sql.gz)",
					Pattern:     "*.sql;*.sql.gz",
				},
			},
		})
	}
	if err != nil {
		return ActionResult{Success: false, Message: fmt.Sprintf("open SQL dialog: %v", err)}
	}
	if strings.TrimSpace(selected) == "" {
		return ActionResult{Success: false, Message: ""}
	}

	if _, _, err := drivers.ValidateSQLDumpPath(selected); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	cleanPath := filepath.Clean(strings.TrimSpace(selected))
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("File SQL dipilih: %s", filepath.Base(cleanPath)),
		Data:    cleanPath,
	}
}

// ImportDatabaseSQL streams a .sql or .sql.gz file into dbName with live progress tracking and cancellation.
func (a *App) ImportDatabaseSQL(dbName string, filePath string) ActionResult {
	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}

	trimmedDB := strings.TrimSpace(dbName)
	if err := db.ValidateDatabaseName(trimmedDB); err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}
	trimmedPath := strings.TrimSpace(filePath)
	if trimmedPath == "" {
		return ActionResult{Success: false, Message: "path file SQL tidak boleh kosong"}
	}
	cleanPath := filepath.Clean(trimmedPath)
	isGzip := strings.HasSuffix(strings.ToLower(filepath.Base(cleanPath)), ".sql.gz")

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{Success: false, Message: err.Error()}
	}

	mysqlRunning := false
	if s.mysqlRunningFn != nil {
		mysqlRunning = s.mysqlRunningFn(s)
	} else if s.mysql != nil {
		mysqlRunning = s.mysql.Status().Running
	}
	if !mysqlRunning {
		return ActionResult{Success: false, Message: "MySQL sedang berhenti; nyalakan MySQL terlebih dahulu"}
	}

	a.dbImportMu.Lock()
	if a.quitting.Load() {
		a.dbImportMu.Unlock()
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}
	}
	if a.dbImportActive != nil {
		a.dbImportMu.Unlock()
		return ActionResult{Success: false, Message: "Impor database lain sedang berjalan"}
	}

	runCtx, cancel := context.WithCancel(snapshotContext(s))
	startedAt := time.Now()
	session := &dbImportSession{
		cancel:     cancel,
		done:       make(chan struct{}),
		database:   trimmedDB,
		fileName:   filepath.Base(cleanPath),
		filePath:   cleanPath,
		isGzip:     isGzip,
		totalBytes: 0,
		startedAt:  startedAt,
	}
	a.dbImportActive = session
	a.dbImportLast = session.snapshotStatus()
	runner := a.dbImportRunner
	a.dbImportMu.Unlock()

	finalStatus := DatabaseImportStatus{
		Database:   trimmedDB,
		FileName:   session.fileName,
		FilePath:   cleanPath,
		IsGzip:     isGzip,
		StartedAt:  startedAt.UTC().Format(time.RFC3339),
	}
	defer func() {
		cancel()
		finishedAt := time.Now()
		if finalStatus.FinishedAt == "" {
			finalStatus.FinishedAt = finishedAt.UTC().Format(time.RFC3339)
		}
		if finalStatus.DurationMs <= 0 {
			finalStatus.DurationMs = finishedAt.Sub(startedAt).Milliseconds()
		}
		if liveBytes := session.bytesRead.Load(); liveBytes > finalStatus.BytesRead {
			finalStatus.BytesRead = liveBytes
		}
		finalStatus.Running = false

		a.dbImportMu.Lock()
		a.dbImportLast = finalStatus
		a.dbImportActive = nil
		close(session.done)
		a.dbImportMu.Unlock()
	}()

	host, port, user, password := resolveMySQLClientCredentials(s)
	res, importErr := drivers.StreamImportSQL(
		runCtx,
		drivers.SQLImportConfig{
			MySQLBinDir: resolveMySQLClientBinDir(s.paths),
			Host:        host,
			Port:        port,
			User:        user,
			Password:    password,
			Runner:      runner,
		},
		trimmedDB,
		cleanPath,
		func(p drivers.SQLImportProgress) {
			if p.TotalBytes > 0 {
				a.dbImportMu.Lock()
				if a.dbImportActive == session && session.totalBytes == 0 {
					session.totalBytes = p.TotalBytes
				}
				a.dbImportMu.Unlock()
			}
			session.bytesRead.Store(p.BytesRead)
		},
	)

	finishedAt := time.Now()
	duration := res.Duration
	if duration <= 0 {
		duration = finishedAt.Sub(startedAt)
	}
	bytesRead := res.BytesRead
	if liveBytes := session.bytesRead.Load(); liveBytes > bytesRead {
		bytesRead = liveBytes
	}

	if res.TotalBytes > 0 {
		finalStatus.TotalBytes = res.TotalBytes
	} else {
		a.dbImportMu.Lock()
		finalStatus.TotalBytes = session.totalBytes
		a.dbImportMu.Unlock()
	}
	finalStatus.BytesRead = bytesRead
	finalStatus.FinishedAt = finishedAt.UTC().Format(time.RFC3339)
	finalStatus.DurationMs = duration.Milliseconds()

	if importErr != nil {
		cancelled := errors.Is(importErr, context.Canceled) || runCtx.Err() == context.Canceled
		finalStatus.Cancelled = cancelled
		if cancelled {
			return ActionResult{
				Success: false,
				Message: fmt.Sprintf("Impor database %s dibatalkan", trimmedDB),
			}
		}
		finalStatus.Error = importErr.Error()
		return ActionResult{
			Success: false,
			Message: fmt.Sprintf("Impor database %s gagal: %v", trimmedDB, importErr),
		}
	}

	finalStatus.Completed = true
	return ActionResult{
		Success: true,
		Message: fmt.Sprintf("Berhasil mengimpor %s ke %s (%s dalam %dms)", session.fileName, trimmedDB, core.FormatByteSize(bytesRead), duration.Milliseconds()),
	}
}

// CancelDatabaseImport cancels the active streaming SQL import if one is running.
func (a *App) CancelDatabaseImport() ActionResult {
	active, exited := a.cancelDatabaseImportWait()
	if !active {
		return ActionResult{Success: false, Message: "Tidak ada impor database yang sedang berjalan"}
	}
	if !exited {
		return ActionResult{Success: false, Message: "Pembatalan diminta, tetapi proses impor belum berhenti sepenuhnya"}
	}
	return ActionResult{Success: true, Message: "Impor database dibatalkan"}
}

func (a *App) cancelDatabaseImport() bool {
	active, _ := a.cancelDatabaseImportWait()
	return active
}

func (a *App) cancelDatabaseImportWait() (bool, bool) {
	a.dbImportMu.Lock()
	session := a.dbImportActive
	a.dbImportMu.Unlock()

	if session == nil {
		return false, true
	}
	session.cancel()

	timer := time.NewTimer(dbImportCancelWaitTimeout)
	defer timer.Stop()
	select {
	case <-session.done:
		return true, true
	case <-timer.C:
		return true, false
	}
}

// GetDatabaseImportStatus returns the current or last streaming SQL import status from memory.
func (a *App) GetDatabaseImportStatus() DatabaseImportStatus {
	a.dbImportMu.Lock()
	defer a.dbImportMu.Unlock()

	if a.dbImportActive != nil {
		return a.dbImportActive.snapshotStatus()
	}
	return a.dbImportLast
}
