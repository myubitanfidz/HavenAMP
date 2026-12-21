//go:build windows

package main

import (
	"path/filepath"

	"havenamp/internal/core"
	"havenamp/internal/drivers"
)

func defaultLogCategoryRoots(paths drivers.RuntimePaths) []core.LogCategoryRoot {
	return []core.LogCategoryRoot{
		{
			Category:      core.LogCategoryNginx,
			Dir:           paths.LogsDir,
			RuntimeRoot:   paths.Root,
			NonRecursive:  true,
			IncludePrefix: []string{"nginx"},
		},
		{
			Category:      core.LogCategoryPHP,
			Dir:           paths.LogsDir,
			RuntimeRoot:   paths.Root,
			NonRecursive:  true,
			IncludePrefix: []string{"php"},
		},
		{
			Category:      core.LogCategoryMySQL,
			Dir:           paths.LogsDir,
			RuntimeRoot:   paths.Root,
			NonRecursive:  true,
			IncludePrefix: []string{"mysql", "mariadb"},
		},
		{
			Category:      core.LogCategoryApp,
			Dir:           paths.LogsDir,
			RuntimeRoot:   paths.Root,
			NonRecursive:  true,
			ExcludePrefix: []string{"nginx", "php", "mysql", "mariadb"},
		},
		{
			Category:    core.LogCategoryNginx,
			Dir:         filepath.Join(paths.LogsDir, "nginx"),
			RuntimeRoot: paths.Root,
		},
		{
			Category:    core.LogCategoryPHP,
			Dir:         filepath.Join(paths.LogsDir, "php"),
			RuntimeRoot: paths.Root,
		},
		{
			Category:    core.LogCategoryMySQL,
			Dir:         filepath.Join(paths.LogsDir, "mysql"),
			RuntimeRoot: paths.Root,
		},
		{
			Category:    core.LogCategoryApp,
			Dir:         filepath.Join(paths.LogsDir, "app"),
			RuntimeRoot: paths.Root,
		},
		{
			Category:    core.LogCategoryNginx,
			Dir:         filepath.Join(paths.NginxDir(), "logs"),
			RuntimeRoot: paths.Root,
		},
	}
}

func (a *App) logCleanerRoots(paths drivers.RuntimePaths) []core.LogCategoryRoot {
	a.stateMu.RLock()
	rootsFn := a.logCleanerRootsFn
	a.stateMu.RUnlock()

	if rootsFn != nil {
		return rootsFn(paths)
	}
	return defaultLogCategoryRoots(paths)
}

// GetLogDiskUsage scans allowed HavenAMP log directories on demand and returns per-category disk usage.
func (a *App) GetLogDiskUsage() core.LogDiskUsageReport {
	s, err := a.snapshot()
	if err != nil {
		return core.ScanLogDiskUsage(nil)
	}
	return core.ScanLogDiskUsage(a.logCleanerRoots(s.paths))
}

func quittingLogCleanResult() core.LogCleanResult {
	return core.LogCleanResult{
		Success:    false,
		Message:    "Aplikasi sedang ditutup",
		Categories: []string{},
	}
}

// ClearHavenAMPLogs safely cleans allowed log files in the requested categories (empty slice cleans all).
func (a *App) ClearHavenAMPLogs(categories []string) core.LogCleanResult {
	if a.quitting.Load() {
		return quittingLogCleanResult()
	}

	a.logCleanMu.Lock()
	defer a.logCleanMu.Unlock()

	if a.quitting.Load() {
		return quittingLogCleanResult()
	}

	s, err := a.snapshot()
	if err != nil {
		return core.LogCleanResult{
			Success:    false,
			Message:    err.Error(),
			Categories: []string{},
		}
	}
	return core.CleanLogs(a.logCleanerRoots(s.paths), categories)
}
