package composer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultDownloadURL is the official Composer stable PHAR download endpoint.
	DefaultDownloadURL = "https://getcomposer.org/download/latest-stable/composer.phar"
	// DefaultChecksumURL is the official Composer SHA-256 checksum endpoint for latest-stable.
	DefaultChecksumURL = "https://getcomposer.org/download/latest-stable/composer.phar.sha256sum"
	// MaxDownloadBytes caps the maximum accepted composer.phar download size (15 MB).
	MaxDownloadBytes int64 = 15 * 1024 * 1024

	downloadTimeout      = 5 * time.Minute
	maxRedirects         = 5
	maxChecksumBytes     = int64(4096)
	progressEmitInterval = 120 * time.Millisecond
	pharHeaderReadLimit  = 512 * 1024
)

var allowedDownloadHosts = map[string]struct{}{
	"getcomposer.org":                    {},
	"github.com":                         {},
	"objects.githubusercontent.com":      {},
	"release-assets.githubusercontent.com": {},
}

// Progress reports Composer PHAR download progress to callers.
type Progress struct {
	Stage      string `json:"stage"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
}

// Manager manages the portable composer.phar binary and Windows batch wrapper.
type Manager struct {
	composerDir string
	phpExePath  string
	downloadURL string
	checksumURL string
	maxBytes    int64
	httpClient  *http.Client
}

// NewManager creates a portable Composer manager rooted at composerDir.
func NewManager(composerDir, phpExePath string) *Manager {
	return &Manager{
		composerDir: filepath.Clean(strings.TrimSpace(composerDir)),
		phpExePath:  filepath.Clean(strings.TrimSpace(phpExePath)),
		downloadURL: DefaultDownloadURL,
		checksumURL: DefaultChecksumURL,
		maxBytes:    MaxDownloadBytes,
		httpClient:  &http.Client{Timeout: downloadTimeout},
	}
}

// PharPath returns the expected path to composer.phar.
func (m *Manager) PharPath() string {
	return filepath.Join(m.composerDir, "composer.phar")
}

// WrapperPath returns the expected path to composer.bat.
func (m *Manager) WrapperPath() string {
	return filepath.Join(m.composerDir, "composer.bat")
}

// IsInstalled returns true when composer.phar exists and has non-zero size.
func (m *Manager) IsInstalled() bool {
	if m == nil || strings.TrimSpace(m.composerDir) == "" {
		return false
	}
	info, err := os.Stat(m.PharPath())
	return err == nil && !info.IsDir() && info.Size() > 0
}

// EnsureWrapper creates or updates composer.bat atomically using the portable PHP layout.
func (m *Manager) EnsureWrapper() error {
	if m == nil || strings.TrimSpace(m.composerDir) == "" {
		return errors.New("composer directory is not configured")
	}
	if err := os.MkdirAll(m.composerDir, 0o755); err != nil {
		return fmt.Errorf("create composer directory: %w", err)
	}

	const wrapperContent = "@echo off\r\n\"%~dp0..\\php\\current\\php.exe\" \"%~dp0composer.phar\" %*\r\n"
	return writeFileAtomic(m.WrapperPath(), []byte(wrapperContent))
}

// Ensure guarantees composer.bat and a validated composer.phar exist, downloading if needed.
func (m *Manager) Ensure(ctx context.Context, onProgress func(Progress)) (string, error) {
	if m == nil || strings.TrimSpace(m.composerDir) == "" {
		return "", errors.New("composer manager is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if err := os.MkdirAll(m.composerDir, 0o755); err != nil {
		return "", fmt.Errorf("create composer directory: %w", err)
	}
	if err := m.EnsureWrapper(); err != nil {
		return "", err
	}

	pharPath := m.PharPath()
	if m.IsInstalled() && validatePharFile(pharPath) == nil {
		return pharPath, nil
	}

	downloadURL := strings.TrimSpace(m.downloadURL)
	if downloadURL == "" {
		downloadURL = DefaultDownloadURL
	}
	if err := validateDownloadURL(downloadURL); err != nil {
		return "", err
	}

	maxBytes := m.maxBytes
	if maxBytes <= 0 {
		maxBytes = MaxDownloadBytes
	}

	client := m.buildHTTPClient()
	checksumURL := m.resolveChecksumURL(downloadURL)
	expectedDigest, err := fetchExpectedSHA256(ctx, client, checksumURL)
	if err != nil {
		return "", fmt.Errorf("verify composer.phar checksum manifest: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("create composer download request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-composer-manager")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download composer.phar: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("composer download returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return "", fmt.Errorf("composer.phar size %d exceeds limit %d bytes", resp.ContentLength, maxBytes)
	}

	tmpPath := pharPath + ".tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", fmt.Errorf("create temporary composer.phar: %w", err)
	}

	cleanupTmp := true
	defer func() {
		_ = out.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	total := resp.ContentLength
	emitProgress(onProgress, Progress{
		Stage:   "downloading",
		Total:   total,
		Percent: 0,
	})

	limited := io.LimitReader(resp.Body, maxBytes+1)
	hasher := sha256.New()
	writer := io.MultiWriter(out, hasher)
	buf := make([]byte, 32*1024)
	var downloaded int64
	lastEmit := time.Now()

	for {
		n, readErr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxBytes {
				return "", fmt.Errorf("composer.phar download exceeded %d bytes", maxBytes)
			}
			if _, writeErr := writer.Write(buf[:n]); writeErr != nil {
				return "", fmt.Errorf("write temporary composer.phar: %w", writeErr)
			}
			if onProgress != nil && time.Since(lastEmit) >= progressEmitInterval {
				emitProgress(onProgress, Progress{
					Stage:      "downloading",
					Downloaded: downloaded,
					Total:      total,
					Percent:    calcPercent(downloaded, total),
				})
				lastEmit = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("read composer.phar stream: %w", readErr)
		}
	}

	if err := out.Close(); err != nil {
		return "", fmt.Errorf("flush temporary composer.phar: %w", err)
	}

	actualDigest := hasher.Sum(nil)
	if subtle.ConstantTimeCompare(actualDigest, expectedDigest) != 1 {
		return "", fmt.Errorf(
			"composer.phar sha256 checksum mismatch: expected %s, got %s",
			hex.EncodeToString(expectedDigest),
			hex.EncodeToString(actualDigest),
		)
	}

	if err := validatePharFile(tmpPath); err != nil {
		return "", fmt.Errorf("invalid composer.phar download: %w", err)
	}

	if err := os.Rename(tmpPath, pharPath); err != nil {
		return "", fmt.Errorf("finalize composer.phar: %w", err)
	}
	cleanupTmp = false

	emitProgress(onProgress, Progress{
		Stage:      "downloading",
		Downloaded: downloaded,
		Total:      total,
		Percent:    100,
	})

	return pharPath, nil
}

func (m *Manager) resolveChecksumURL(downloadURL string) string {
	trimmed := strings.TrimSpace(m.checksumURL)
	if trimmed != "" && (downloadURL == DefaultDownloadURL || trimmed != DefaultChecksumURL) {
		return trimmed
	}
	if downloadURL == DefaultDownloadURL {
		return DefaultChecksumURL
	}
	return downloadURL + ".sha256sum"
}

func fetchExpectedSHA256(ctx context.Context, client *http.Client, checksumURL string) ([]byte, error) {
	if err := validateDownloadURL(checksumURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create checksum request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-composer-manager")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download checksum: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("checksum endpoint returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read checksum response: %w", err)
	}
	if int64(len(body)) > maxChecksumBytes {
		return nil, fmt.Errorf("checksum response exceeds %d bytes", maxChecksumBytes)
	}
	return parseSHA256Checksum(body)
}

func parseSHA256Checksum(raw []byte) ([]byte, error) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil, errors.New("composer checksum response is empty")
	}
	// Accept either raw 64-hex digest or sha256sum format ("<hash>  composer.phar" / "<hash> *composer.phar").
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) != 1 {
		return nil, errors.New("malformed composer checksum response: expected single line")
	}
	fields := strings.Fields(lines[0])
	if len(fields) == 0 || len(fields) > 2 {
		return nil, errors.New("malformed composer checksum format")
	}
	if len(fields) == 2 {
		name := strings.TrimPrefix(fields[1], "*")
		if !strings.EqualFold(filepath.Base(name), "composer.phar") {
			return nil, fmt.Errorf("unexpected filename %q in composer checksum", name)
		}
	}
	hashHex := strings.TrimSpace(fields[0])
	if len(hashHex) != sha256.Size*2 {
		return nil, fmt.Errorf("invalid sha256 length %d (want %d)", len(hashHex), sha256.Size*2)
	}
	digest, err := hex.DecodeString(hashHex)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("invalid sha256 hex encoding")
	}
	return digest, nil
}

func (m *Manager) buildHTTPClient() *http.Client {
	client := &http.Client{Timeout: downloadTimeout}
	if m.httpClient != nil {
		client.Transport = m.httpClient.Transport
		client.Jar = m.httpClient.Jar
		if m.httpClient.Timeout > 0 {
			client.Timeout = m.httpClient.Timeout
		}
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if err := validateDownloadURL(req.URL.String()); err != nil {
			return fmt.Errorf("redirect blocked: %w", err)
		}
		return nil
	}
	return client
}

func validateDownloadURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("composer download URL is empty")
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid composer download URL: %w", err)
	}
	if u.User != nil {
		return errors.New("composer download URL must not contain userinfo")
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return errors.New("composer download URL has empty hostname")
	}

	isLoopback := host == "127.0.0.1" || host == "localhost"
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http":
		if !isLoopback {
			return fmt.Errorf("insecure http scheme disallowed for host %q", host)
		}
		return nil
	case "https":
		if isLoopback {
			return nil
		}
		if _, ok := allowedDownloadHosts[host]; ok {
			return nil
		}
		return fmt.Errorf("composer download host %q is not in allowlist", host)
	default:
		return fmt.Errorf("disallowed URL scheme %q", u.Scheme)
	}
}

func validatePharFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() || info.Size() == 0 {
		return errors.New("composer.phar is empty")
	}

	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	header, err := io.ReadAll(io.LimitReader(f, pharHeaderReadLimit))
	if err != nil {
		return err
	}

	hasPHPSig := bytes.Contains(header, []byte("#!/usr/bin/env php")) || bytes.Contains(header, []byte("<?php"))
	hasPharMarker := bytes.Contains(header, []byte("__HALT_COMPILER();")) ||
		bytes.Contains(header, []byte("Phar::mapPhar")) ||
		bytes.Contains(header, []byte("Composer"))
	if !hasPHPSig || !hasPharMarker {
		return errors.New("file missing PHP/Phar signature markers")
	}
	return nil
}

func writeFileAtomic(targetPath string, data []byte) error {
	tmpPath := targetPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func emitProgress(cb func(Progress), p Progress) {
	if cb != nil {
		cb(p)
	}
}

func calcPercent(downloaded, total int64) int {
	if total <= 0 {
		return 0
	}
	pct := int((downloaded * 100) / total)
	if pct > 100 {
		return 100
	}
	if pct < 0 {
		return 0
	}
	return pct
}
