//go:build windows

package share

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// CloudflaredReleaseAPIURL adalah endpoint resmi GitHub Releases API untuk cloudflared.
	CloudflaredReleaseAPIURL = "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"
	// CloudflaredDownloadURL adalah rilis resmi Windows 64-bit dari repositori cloudflare/cloudflared.
	CloudflaredDownloadURL = "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe"
	// NgrokDownloadURL adalah arsip zip resmi Windows 64-bit untuk ngrok v3 stable.
	// Catatan keamanan: endpoint rolling Equinox ini tidak menyediakan manifest SHA-256 resmi
	// dari upstream; integritas bergantung pada TLS + allowlist host + validasi ZIP/PE kecuali
	// hash pin diberikan melalui ngrokExpectedSHA256.
	NgrokDownloadURL = "https://bin.equinox.io/c/bNyj1mQVY4c/ngrok-v3-stable-windows-amd64.zip"

	cloudflaredAssetName    = "cloudflared-windows-amd64.exe"
	releaseAPITimeout       = 20 * time.Second
	downloadTimeout         = 5 * time.Minute
	maxDownloadRedirects    = 5
	maxReleaseManifestBytes = int64(2 * 1024 * 1024)
	minValidBinaryBytes     = 1024 * 1024 // Pastikan hasil unduhan bukan halaman error HTML kecil
	maxExtractedBinaryBytes = 128 * 1024 * 1024
	maxDownloadArchiveBytes = 160 * 1024 * 1024
)

var (
	cloudflaredAllowedHosts = []string{
		"api.github.com",
		"github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
	}
	ngrokAllowedHosts = []string{
		"bin.equinox.io",
		"dl.equinox.io",
		"equinox.io",
		"equinox-binaries.s3.amazonaws.com",
		"dl.ngrok.com",
	}
	sha256HexPattern = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)
)

// DownloadBinary mengunduh rilis resmi cloudflared-windows-amd64.exe ke runtime/bin/cloudflared/
// secara atomik dengan verifikasi SHA-256 fail-closed dari metadata rilis resmi serta header PE (MZ).
func (m *Manager) DownloadBinary(ctx context.Context) (string, error) {
	dstPath := m.ManagedBinaryPath()
	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", fmt.Errorf("gagal membuat folder cloudflared: %w", err)
	}

	dlURL, expectedDigest, err := m.resolveCloudflaredRelease(ctx)
	if err != nil {
		return "", err
	}

	minBytes := m.minBinaryBytes
	if minBytes <= 0 {
		minBytes = minValidBinaryBytes
	}

	tmpPath, written, total, err := m.downloadToTempFile(
		ctx,
		dlURL,
		cloudflaredAllowedHosts,
		expectedDigest,
		dstDir,
		"cloudflared-*.tmp",
		ProviderCloudflare,
		"cloudflared",
		100,
	)
	if err != nil {
		return "", err
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	if written < minBytes {
		return "", fmt.Errorf("ukuran file cloudflared terlalu kecil (%d byte), unduhan kemungkinan tidak utuh", written)
	}
	if !hasWindowsPEHeader(tmpPath) {
		return "", errors.New("file yang diunduh bukan executable Windows yang valid")
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		return "", fmt.Errorf("gagal menyimpan cloudflared.exe ke %s: %w", dstPath, err)
	}
	renamed = true

	m.emitDownloadProgress(DownloadProgress{
		Provider:   ProviderCloudflare,
		Stage:      "ready",
		Downloaded: written,
		Total:      total,
		Percent:    100,
	})

	m.setCachedBinary(dstPath)
	m.emitStatusChange()
	return dstPath, nil
}

// DownloadNgrok mengunduh arsip zip resmi ngrok v3 Windows amd64, memverifikasi SHA-256 bila
// pin hash dikonfigurasi, mengekstrak ngrok.exe secara aman, memverifikasi header PE (MZ),
// dan menyimpannya secara atomik ke runtime/bin/ngrok/ngrok.exe.
func (m *Manager) DownloadNgrok(ctx context.Context) (string, error) {
	dstPath := m.ManagedNgrokBinaryPath()
	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", fmt.Errorf("gagal membuat folder ngrok: %w", err)
	}

	dlURL := m.ngrokDownloadURL
	if dlURL == "" {
		dlURL = NgrokDownloadURL
	}
	var expectedDigest []byte
	if strings.TrimSpace(m.ngrokExpectedSHA256) != "" {
		var err error
		expectedDigest, err = decodeSHA256Hex(m.ngrokExpectedSHA256)
		if err != nil {
			return "", fmt.Errorf("checksum SHA-256 ngrok tidak valid: %w", err)
		}
	}

	minBytes := m.minBinaryBytes
	if minBytes <= 0 {
		minBytes = minValidBinaryBytes
	}

	tmpZipPath, written, total, err := m.downloadToTempFile(
		ctx,
		dlURL,
		ngrokAllowedHosts,
		expectedDigest,
		dstDir,
		"ngrok-*.zip.tmp",
		ProviderNgrok,
		"ngrok",
		90,
	)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.Remove(tmpZipPath)
	}()

	zr, err := zip.OpenReader(tmpZipPath)
	if err != nil {
		return "", fmt.Errorf("file unduhan ngrok bukan arsip ZIP yang valid: %w", err)
	}
	zrClosed := false
	defer func() {
		if !zrClosed {
			_ = zr.Close()
		}
	}()

	var targetEntry *zip.File
	for _, entry := range zr.File {
		slashName := filepath.ToSlash(entry.Name)
		if strings.Contains(slashName, "..") || strings.Contains(entry.Name, "..") {
			return "", fmt.Errorf("arsip zip ngrok mengandung path tidak aman: %q", entry.Name)
		}
		info := entry.FileInfo()
		if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if strings.EqualFold(filepath.Base(slashName), "ngrok.exe") {
			targetEntry = entry
			break
		}
	}
	if targetEntry == nil {
		return "", errors.New("ngrok.exe tidak ditemukan di dalam arsip ZIP unduhan")
	}

	m.emitDownloadProgress(DownloadProgress{
		Provider:   ProviderNgrok,
		Stage:      "extracting",
		Downloaded: written,
		Total:      total,
		Percent:    95,
	})

	rc, err := targetEntry.Open()
	if err != nil {
		return "", fmt.Errorf("gagal membuka entri ngrok.exe dari arsip ZIP: %w", err)
	}

	exeFile, err := os.CreateTemp(dstDir, "ngrok-*.exe.tmp")
	if err != nil {
		_ = rc.Close()
		return "", fmt.Errorf("gagal membuat file sementara ekstraksi ngrok: %w", err)
	}
	tmpExePath := exeFile.Name()
	exeRenamed := false
	defer func() {
		if !exeRenamed {
			_ = os.Remove(tmpExePath)
		}
	}()

	extractedBytes, copyErr := io.Copy(exeFile, io.LimitReader(rc, maxExtractedBinaryBytes+1))
	_ = rc.Close()
	_ = zr.Close()
	zrClosed = true

	if copyErr != nil {
		_ = exeFile.Close()
		return "", fmt.Errorf("gagal mengekstrak ngrok.exe: %w", copyErr)
	}
	if err := exeFile.Close(); err != nil {
		return "", fmt.Errorf("gagal menutup file hasil ekstraksi ngrok.exe: %w", err)
	}

	if extractedBytes > maxExtractedBinaryBytes {
		return "", fmt.Errorf("ukuran ngrok.exe melebihi batas aman (%d byte)", maxExtractedBinaryBytes)
	}
	if extractedBytes < minBytes {
		return "", fmt.Errorf("ukuran file ngrok.exe terlalu kecil (%d byte), unduhan kemungkinan tidak utuh", extractedBytes)
	}
	if !hasWindowsPEHeader(tmpExePath) {
		return "", errors.New("file ngrok.exe hasil ekstraksi bukan executable Windows yang valid")
	}

	if err := os.Rename(tmpExePath, dstPath); err != nil {
		return "", fmt.Errorf("gagal menyimpan ngrok.exe ke %s: %w", dstPath, err)
	}
	exeRenamed = true

	m.emitDownloadProgress(DownloadProgress{
		Provider:   ProviderNgrok,
		Stage:      "ready",
		Downloaded: written,
		Total:      total,
		Percent:    100,
	})

	m.setCachedNgrokBinary(dstPath)
	m.emitStatusChange()
	return dstPath, nil
}

type githubReleaseResponse struct {
	Body   string `json:"body"`
	Assets []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

func (m *Manager) resolveCloudflaredRelease(ctx context.Context) (string, []byte, error) {
	apiURL := strings.TrimSpace(m.cloudflaredReleaseAPIURL)
	if apiURL == "" {
		apiURL = CloudflaredReleaseAPIURL
	}
	if err := validateTunnelDownloadURL(apiURL, cloudflaredAllowedHosts, m.allowLoopbackHTTP); err != nil {
		return "", nil, fmt.Errorf("URL API rilis cloudflared tidak valid: %w", err)
	}

	apiCtx, cancel := ensureTimeout(ctx, releaseAPITimeout)
	defer cancel()

	client := m.buildDownloadClient(cloudflaredAllowedHosts, releaseAPITimeout)
	req, err := http.NewRequestWithContext(apiCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", nil, fmt.Errorf("gagal menyiapkan permintaan metadata rilis cloudflared: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-local-dev/1.0")
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("gagal mengambil metadata rilis cloudflared: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("API rilis cloudflared mengembalikan status HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseManifestBytes+1))
	if err != nil {
		return "", nil, fmt.Errorf("gagal membaca metadata rilis cloudflared: %w", err)
	}
	if int64(len(raw)) > maxReleaseManifestBytes {
		return "", nil, fmt.Errorf("metadata rilis cloudflared melebihi batas %d byte", maxReleaseManifestBytes)
	}

	var rel githubReleaseResponse
	if err := json.Unmarshal(raw, &rel); err != nil {
		return "", nil, fmt.Errorf("format JSON rilis cloudflared tidak valid: %w", err)
	}

	var assetURL string
	var digestRaw string
	for _, asset := range rel.Assets {
		if strings.EqualFold(strings.TrimSpace(asset.Name), cloudflaredAssetName) {
			assetURL = strings.TrimSpace(asset.BrowserDownloadURL)
			digestRaw = strings.TrimSpace(asset.Digest)
			break
		}
	}
	if assetURL == "" {
		return "", nil, fmt.Errorf("aset %s tidak ditemukan pada rilis terbaru cloudflared", cloudflaredAssetName)
	}
	if err := validateTunnelDownloadURL(assetURL, cloudflaredAllowedHosts, m.allowLoopbackHTTP); err != nil {
		return "", nil, fmt.Errorf("URL aset cloudflared tidak tepercaya: %w", err)
	}

	var expectedDigest []byte
	if digestRaw != "" {
		lower := strings.ToLower(digestRaw)
		if !strings.HasPrefix(lower, "sha256:") {
			return "", nil, fmt.Errorf("format digest aset cloudflared tidak didukung: %q", digestRaw)
		}
		expectedDigest, err = decodeSHA256Hex(digestRaw[len("sha256:"):])
		if err != nil {
			return "", nil, fmt.Errorf("digest SHA-256 aset cloudflared tidak valid: %w", err)
		}
	} else {
		expectedDigest, err = extractNamedSHA256FromReleaseBody(rel.Body, cloudflaredAssetName)
		if err != nil {
			return "", nil, fmt.Errorf("checksum SHA-256 untuk %s tidak ditemukan pada rilis cloudflared: %w", cloudflaredAssetName, err)
		}
	}

	return assetURL, expectedDigest, nil
}

func extractNamedSHA256FromReleaseBody(body string, assetName string) ([]byte, error) {
	target := strings.ToLower(strings.TrimSpace(assetName))
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.Contains(strings.ToLower(line), target) {
			continue
		}
		match := sha256HexPattern.FindString(line)
		if match == "" {
			continue
		}
		digest, err := decodeSHA256Hex(match)
		if err == nil {
			return digest, nil
		}
	}
	return nil, errors.New("checksum SHA-256 tidak tersedia atau korup")
}

func decodeSHA256Hex(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != sha256.Size*2 {
		return nil, fmt.Errorf("panjang hash SHA-256 tidak valid (%d karakter)", len(trimmed))
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != sha256.Size {
		return nil, errors.New("encoding hex SHA-256 tidak valid")
	}
	return decoded, nil
}

func validateTunnelDownloadURL(rawURL string, allowedHosts []string, allowLoopbackHTTP bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("URL unduhan kosong")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("URL unduhan tidak valid: %w", err)
	}
	if u.User != nil {
		return errors.New("URL unduhan tidak boleh mengandung userinfo")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return errors.New("hostname URL unduhan kosong")
	}

	scheme := strings.ToLower(u.Scheme)
	isLoopback := host == "127.0.0.1" || host == "localhost"
	if scheme == "http" {
		if allowLoopbackHTTP && isLoopback {
			return nil
		}
		return fmt.Errorf("skema HTTP tidak aman ditolak untuk host %q", host)
	}
	if scheme != "https" {
		return fmt.Errorf("skema URL %q tidak diizinkan", u.Scheme)
	}
	if allowLoopbackHTTP && isLoopback {
		return nil
	}
	for _, allowed := range allowedHosts {
		if strings.EqualFold(strings.TrimSpace(allowed), host) {
			return nil
		}
	}
	return fmt.Errorf("host unduhan %q tidak masuk daftar tepercaya", host)
}

func (m *Manager) buildDownloadClient(allowedHosts []string, timeout time.Duration) *http.Client {
	client := &http.Client{Timeout: timeout}
	if m.httpClient != nil {
		client.Transport = m.httpClient.Transport
		client.Jar = m.httpClient.Jar
		if m.httpClient.Timeout > 0 && m.httpClient.Timeout < timeout {
			client.Timeout = m.httpClient.Timeout
		}
	}
	allowLoopback := m.allowLoopbackHTTP
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxDownloadRedirects {
			return fmt.Errorf("unduhan dihentikan setelah %d redirect", maxDownloadRedirects)
		}
		if err := validateTunnelDownloadURL(req.URL.String(), allowedHosts, allowLoopback); err != nil {
			return fmt.Errorf("redirect diblokir: %w", err)
		}
		return nil
	}
	return client
}

func (m *Manager) downloadToTempFile(
	ctx context.Context,
	dlURL string,
	allowedHosts []string,
	expectedDigest []byte,
	dstDir string,
	tempPattern string,
	provider string,
	label string,
	maxPercent int,
) (string, int64, int64, error) {
	if err := validateTunnelDownloadURL(dlURL, allowedHosts, m.allowLoopbackHTTP); err != nil {
		return "", 0, 0, fmt.Errorf("URL unduhan %s ditolak: %w", label, err)
	}

	dlCtx, cancel := ensureTimeout(ctx, downloadTimeout)
	defer cancel()

	client := m.buildDownloadClient(allowedHosts, downloadTimeout)

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", 0, 0, fmt.Errorf("gagal menyiapkan permintaan unduh %s: %w", label, err)
	}
	req.Header.Set("User-Agent", "HavenAMP-local-dev/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, 0, fmt.Errorf("gagal mengunduh %s: %w", label, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return "", 0, 0, fmt.Errorf("server unduhan %s mengembalikan status HTTP %d", label, resp.StatusCode)
	}
	if resp.ContentLength > maxDownloadArchiveBytes {
		return "", 0, 0, fmt.Errorf("ukuran unduhan %s melebihi batas aman (%d byte)", label, maxDownloadArchiveBytes)
	}

	outFile, err := os.CreateTemp(dstDir, tempPattern)
	if err != nil {
		return "", 0, 0, fmt.Errorf("gagal membuat file sementara di %s: %w", dstDir, err)
	}
	tmpPath := outFile.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	total := resp.ContentLength
	limitedBody := io.LimitReader(resp.Body, maxDownloadArchiveBytes+1)
	hasher := sha256.New()
	writer := io.MultiWriter(outFile, hasher)
	var written int64
	buf := make([]byte, 32*1024)
	lastEmitAt := time.Time{}
	lastPercent := -1

	for {
		n, readErr := limitedBody.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxDownloadArchiveBytes {
				_ = outFile.Close()
				return "", 0, 0, fmt.Errorf("ukuran unduhan %s melebihi batas aman (%d byte)", label, maxDownloadArchiveBytes)
			}
			if _, writeErr := writer.Write(buf[:n]); writeErr != nil {
				_ = outFile.Close()
				return "", 0, 0, fmt.Errorf("gagal menulis unduhan %s: %w", label, writeErr)
			}
			percent := 0
			if total > 0 {
				percent = int(written * int64(maxPercent) / total)
				if percent > maxPercent {
					percent = maxPercent
				}
			}
			now := time.Now()
			if lastEmitAt.IsZero() || now.Sub(lastEmitAt) >= 100*time.Millisecond || (total > 0 && percent-lastPercent >= 2) {
				lastEmitAt = now
				lastPercent = percent
				m.emitDownloadProgress(DownloadProgress{
					Provider:   provider,
					Stage:      "downloading",
					Downloaded: written,
					Total:      total,
					Percent:    percent,
				})
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = outFile.Close()
			return "", 0, 0, fmt.Errorf("unduhan %s terputus: %w", label, readErr)
		}
	}

	if err := outFile.Close(); err != nil {
		return "", 0, 0, fmt.Errorf("gagal menutup file unduhan %s: %w", label, err)
	}

	if len(expectedDigest) > 0 {
		actualDigest := hasher.Sum(nil)
		if subtle.ConstantTimeCompare(actualDigest, expectedDigest) != 1 {
			return "", 0, 0, fmt.Errorf(
				"checksum SHA-256 %s tidak cocok: harap %s, dapat %s",
				label,
				hex.EncodeToString(expectedDigest),
				hex.EncodeToString(actualDigest),
			)
		}
	}

	if total <= 0 {
		total = written
	}
	keepTmp = true
	return tmpPath, written, total, nil
}

func hasWindowsPEHeader(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() {
		_ = file.Close()
	}()

	var header [2]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return false
	}
	return header[0] == 'M' && header[1] == 'Z'
}
