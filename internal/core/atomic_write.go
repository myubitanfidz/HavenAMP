//go:build windows

package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	atomicWriteMaxRenameAttempts = 5
	defaultAtomicRenameBackoff   = 30 * time.Millisecond
)

var (
	atomicRenameFn          = os.Rename
	atomicRenameBackoffBase = defaultAtomicRenameBackoff
)

type atomicWriteConfig struct {
	restrictACL   func(string) error
	rejectSymlink bool
}

// AtomicWriteOption configures optional security guards for WriteFileAtomic.
type AtomicWriteOption func(*atomicWriteConfig)

// WithRestrictACL runs an ACL restriction callback on the temporary file before atomic rename.
func WithRestrictACL(fn func(string) error) AtomicWriteOption {
	return func(cfg *atomicWriteConfig) {
		cfg.restrictACL = fn
	}
}

// WithRejectSymlink rejects target paths that are existing symlinks, reparse points, or non-regular files.
func WithRejectSymlink() AtomicWriteOption {
	return func(cfg *atomicWriteConfig) {
		cfg.rejectSymlink = true
	}
}

// WriteFileAtomic writes data to a unique temp file in path's directory, syncs and closes it,
// applies permissions and optional ACL/symlink checks, then renames it into place with Windows retry backoff.
func WriteFileAtomic(path string, data []byte, perm os.FileMode, opts ...AtomicWriteOption) error {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return errors.New("atomic write: target path cannot be empty")
	}

	var cfg atomicWriteConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.rejectSymlink {
		info, err := os.Lstat(cleaned)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("atomic write lstat %s: %w", cleaned, err)
			}
		} else if info.Mode()&os.ModeSymlink != 0 || IsReparsePoint(cleaned, info) || !info.Mode().IsRegular() {
			return fmt.Errorf("atomic write: target %s is a symlink, reparse point, or non-regular file", cleaned)
		}
	}

	dir := filepath.Dir(cleaned)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("atomic write mkdir %s: %w", dir, err)
	}

	tmpFile, err := os.CreateTemp(dir, ".havenamp-*.tmp")
	if err != nil {
		return fmt.Errorf("atomic write create temp in %s: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	n, writeErr := tmpFile.Write(data)
	if writeErr != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("atomic write data %s: %w", cleaned, writeErr)
	}
	if n != len(data) {
		_ = tmpFile.Close()
		return fmt.Errorf("atomic write data %s: %w", cleaned, io.ErrShortWrite)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("atomic write sync %s: %w", cleaned, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("atomic write close %s: %w", cleaned, err)
	}

	if perm == 0 {
		perm = 0o644
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return fmt.Errorf("atomic write chmod %s: %w", cleaned, err)
	}
	if cfg.restrictACL != nil {
		if err := cfg.restrictACL(tmpPath); err != nil {
			return fmt.Errorf("atomic write restrict ACL %s: %w", cleaned, err)
		}
	}

	var renameErr error
	for attempt := 0; attempt < atomicWriteMaxRenameAttempts; attempt++ {
		renameErr = atomicRenameFn(tmpPath, cleaned)
		if renameErr == nil {
			committed = true
			return nil
		}
		if attempt == atomicWriteMaxRenameAttempts-1 || !isTransientWindowsRenameError(renameErr) {
			break
		}
		time.Sleep(time.Duration(attempt+1) * atomicRenameBackoffBase)
	}

	return fmt.Errorf("atomic write rename %s: %w", cleaned, renameErr)
}

func isTransientWindowsRenameError(err error) bool {
	var sysErr syscall.Errno
	if errors.As(err, &sysErr) {
		switch windows.Errno(sysErr) {
		case windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_ACCESS_DENIED:
			return true
		}
	}
	var winErr windows.Errno
	if errors.As(err, &winErr) {
		switch winErr {
		case windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_ACCESS_DENIED:
			return true
		}
	}
	return false
}
