//go:build windows

package drivers

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const versionProbeTimeout = 2 * time.Second

var semverRegex = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

type versionCacheEntry struct {
	modTimeUnixNano int64
	size            int64
	version         string
	verifiedAt      time.Time
}

// BinaryVersionCache menyimpan versi bersih binary (Nginx, MySQL) secara thread-safe
// agar ekstraksi subprocess hanya terjadi maksimal sekali per path/perubahan binary.
type BinaryVersionCache struct {
	mu      sync.RWMutex
	entries map[string]versionCacheEntry
	statTTL time.Duration
	probeFn func(ctx context.Context, binaryPath string, args ...string) (string, error)
}

// NewBinaryVersionCache membuat cache versi binary dengan validasi stat ketat (statTTL=0).
func NewBinaryVersionCache() *BinaryVersionCache {
	return NewBinaryVersionCacheWithTTL(0)
}

// NewBinaryVersionCacheWithTTL membuat cache versi binary dengan TTL skip-os.Stat singkat
// untuk hot-path polling; mutasi biner tetap wajib memanggil Invalidate/Reset.
func NewBinaryVersionCacheWithTTL(statTTL time.Duration) *BinaryVersionCache {
	if statTTL < 0 {
		statTTL = 0
	}
	return &BinaryVersionCache{
		entries: make(map[string]versionCacheEntry, 4),
		statTTL: statTTL,
		probeFn: func(ctx context.Context, binaryPath string, args ...string) (string, error) {
			return runHiddenCommand(ctx, filepath.Dir(binaryPath), binaryPath, args...)
		},
	}
}

// Lookup mengembalikan versi ter-cache bila tersedia dan masih valid dalam jendela statTTL atau stat disk.
func (c *BinaryVersionCache) Lookup(binaryPath string) (string, bool) {
	if c == nil || binaryPath == "" {
		return "", false
	}

	c.mu.RLock()
	ttl := c.statTTL
	entry, ok := c.entries[binaryPath]
	if ok && ttl > 0 && time.Since(entry.verifiedAt) < ttl {
		ver := entry.version
		c.mu.RUnlock()
		return ver, true
	}
	c.mu.RUnlock()

	cleaned := filepath.Clean(binaryPath)
	if cleaned != binaryPath {
		c.mu.RLock()
		entry, ok = c.entries[cleaned]
		if ok && ttl > 0 && time.Since(entry.verifiedAt) < ttl {
			ver := entry.version
			c.mu.RUnlock()
			return ver, true
		}
		c.mu.RUnlock()
	}

	info, err := os.Stat(cleaned)
	if err != nil || info.IsDir() {
		return "", false
	}
	if !ok || entry.modTimeUnixNano != info.ModTime().UnixNano() || entry.size != info.Size() {
		return "", false
	}
	if ttl > 0 {
		now := time.Now()
		c.mu.Lock()
		if cur, exists := c.entries[cleaned]; exists && cur.modTimeUnixNano == entry.modTimeUnixNano && cur.size == entry.size {
			cur.verifiedAt = now
			c.entries[cleaned] = cur
		}
		c.mu.Unlock()
	}
	return entry.version, true
}

// Resolve mengambil versi dari cache atau menjalankan binary maksimal satu kali dengan timeout 2 detik.
func (c *BinaryVersionCache) Resolve(binaryPath string, args ...string) string {
	if c == nil || binaryPath == "" {
		return ""
	}
	cleaned := filepath.Clean(binaryPath)
	info, err := os.Stat(cleaned)
	if err != nil || info.IsDir() {
		c.Invalidate(cleaned)
		return ""
	}

	modNano := info.ModTime().UnixNano()
	size := info.Size()
	now := time.Now()

	c.mu.Lock()
	if entry, ok := c.entries[cleaned]; ok && entry.modTimeUnixNano == modNano && entry.size == size {
		entry.verifiedAt = now
		c.entries[cleaned] = entry
		c.mu.Unlock()
		return entry.version
	}
	probe := c.probeFn
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	raw, _ := probe(ctx, cleaned, args...)
	cancel()

	ver := ParseCleanVersion(raw)

	c.mu.Lock()
	c.entries[cleaned] = versionCacheEntry{
		modTimeUnixNano: modNano,
		size:            size,
		version:         ver,
		verifiedAt:      time.Now(),
	}
	c.mu.Unlock()
	return ver
}

// Invalidate menghapus satu entri cache berdasarkan path binary.
func (c *BinaryVersionCache) Invalidate(binaryPath string) {
	if c == nil || binaryPath == "" {
		return
	}
	cleaned := filepath.Clean(binaryPath)
	c.mu.Lock()
	delete(c.entries, cleaned)
	c.mu.Unlock()
}

// Reset mengosongkan seluruh cache versi binary.
func (c *BinaryVersionCache) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

// ParseCleanVersion mengekstrak nomor versi bersih (mis. "1.30.8" atau "8.4.13") dari output CLI.
func ParseCleanVersion(raw string) string {
	return semverRegex.FindString(raw)
}
