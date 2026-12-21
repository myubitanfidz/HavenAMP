//go:build windows

package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWriteFileAtomic(t *testing.T) {
	t.Run("writes atomically and leaves no temp files", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "config.json")
		first := []byte(`{"v":1}`)
		second := []byte(`{"v":2}`)

		var aclCalled string
		if err := WriteFileAtomic(target, first, 0o600, WithRestrictACL(func(p string) error {
			aclCalled = p
			return nil
		})); err != nil {
			t.Fatalf("first WriteFileAtomic failed: %v", err)
		}
		if aclCalled == "" || filepath.Dir(aclCalled) != dir {
			t.Fatalf("expected ACL callback on temp file in %s, got %q", dir, aclCalled)
		}

		if err := WriteFileAtomic(target, second, 0o644); err != nil {
			t.Fatalf("second WriteFileAtomic failed: %v", err)
		}

		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("ReadFile failed: %v", err)
		}
		if !bytes.Equal(got, second) {
			t.Fatalf("unexpected file content: got %q, want %q", got, second)
		}
		assertNoAtomicTempFiles(t, dir)
	})

	t.Run("rejects symlink or reparse point when WithRejectSymlink is set", func(t *testing.T) {
		dir := t.TempDir()
		realFile := filepath.Join(dir, "real.ini")
		if err := os.WriteFile(realFile, []byte("original"), 0o644); err != nil {
			t.Fatalf("seed real file: %v", err)
		}

		linkPath := filepath.Join(dir, "link.ini")
		if err := os.Symlink(realFile, linkPath); err != nil {
			// Without Developer Mode/SeCreateSymbolicLinkPrivilege, test non-regular directory target.
			dirTarget := filepath.Join(dir, "dir-as-target")
			if mkErr := os.Mkdir(dirTarget, 0o755); mkErr != nil {
				t.Fatalf("mkdir fallback target: %v", mkErr)
			}
			if err := WriteFileAtomic(dirTarget, []byte("bad"), 0o644, WithRejectSymlink()); err == nil {
				t.Fatal("expected WriteFileAtomic with WithRejectSymlink to reject non-regular target")
			}
			assertNoAtomicTempFiles(t, dir)
			return
		}

		if err := WriteFileAtomic(linkPath, []byte("overwritten"), 0o644, WithRejectSymlink()); err == nil {
			t.Fatal("expected WriteFileAtomic with WithRejectSymlink to reject symlink")
		}
		got, err := os.ReadFile(realFile)
		if err != nil {
			t.Fatalf("read real file: %v", err)
		}
		if string(got) != "original" {
			t.Fatalf("symlink target was modified: %q", got)
		}
		assertNoAtomicTempFiles(t, dir)
	})

	t.Run("cleans up temp file on ACL failure and rename failure", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "state.json")

		err := WriteFileAtomic(target, []byte("payload"), 0o600, WithRestrictACL(func(string) error {
			return errors.New("acl denied")
		}))
		if err == nil {
			t.Fatal("expected ACL failure")
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("target should not exist after ACL failure, statErr=%v", statErr)
		}
		assertNoAtomicTempFiles(t, dir)

		// Target is a directory -> os.Rename fails; temp file must be removed.
		dirTarget := filepath.Join(dir, "existing-dir")
		if mkErr := os.Mkdir(dirTarget, 0o755); mkErr != nil {
			t.Fatalf("mkdir target: %v", mkErr)
		}
		origBackoff := atomicRenameBackoffBase
		atomicRenameBackoffBase = time.Millisecond
		defer func() { atomicRenameBackoffBase = origBackoff }()

		if err := WriteFileAtomic(dirTarget, []byte("payload"), 0o644); err == nil {
			t.Fatal("expected rename failure when target is a directory")
		}
		assertNoAtomicTempFiles(t, dir)
	})

	t.Run("retries transient Windows sharing violation and succeeds", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "retry.conf")

		origRename := atomicRenameFn
		origBackoff := atomicRenameBackoffBase
		atomicRenameBackoffBase = time.Millisecond
		attempts := 0
		atomicRenameFn = func(oldpath, newpath string) error {
			attempts++
			if attempts < 3 {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.Errno(32)}
			}
			return os.Rename(oldpath, newpath)
		}
		defer func() {
			atomicRenameFn = origRename
			atomicRenameBackoffBase = origBackoff
		}()

		if err := WriteFileAtomic(target, []byte("retried"), 0o644); err != nil {
			t.Fatalf("expected WriteFileAtomic to succeed after retry: %v", err)
		}
		if attempts != 3 {
			t.Fatalf("expected 3 rename attempts, got %d", attempts)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "retried" {
			t.Fatalf("unexpected content after retry: got=%q err=%v", got, err)
		}
		assertNoAtomicTempFiles(t, dir)
	})
}

func assertNoAtomicTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".havenamp-") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover atomic temp file found: %s", entry.Name())
		}
	}
}
