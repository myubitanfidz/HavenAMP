package installer

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"havenamp/internal/updater"
)

const (
	// MailpitReleasesPageURL adalah tautan halaman rilis resmi Mailpit di GitHub.
	MailpitReleasesPageURL = "https://github.com/axllent/mailpit/releases"
	// DefaultMailpitLatestAPIURL adalah endpoint GitHub Releases API untuk rilis terbaru Mailpit.
	DefaultMailpitLatestAPIURL = "https://api.github.com/repos/axllent/mailpit/releases/latest"
	// MailpitWindowsAssetName adalah nama arsip resmi Windows amd64 pada rilis Mailpit.
	MailpitWindowsAssetName = "mailpit-windows-amd64.zip"
	// MailpitWindowsSHA256AssetName adalah nama berkas checksum pendamping opsional pada rilis Mailpit.
	MailpitWindowsSHA256AssetName = MailpitWindowsAssetName + ".sha256"
	// MailpitChecksumsAssetName adalah nama berkas manifest SHA-256 pada rilis Mailpit.
	MailpitChecksumsAssetName = "checksums.txt"

	defaultMailpitMaxArchiveBytes int64 = 64 << 20
	defaultMailpitMaxBinaryBytes  int64 = 128 << 20
	defaultMailpitAPITimeout            = 20 * time.Second
	maxMailpitRedirects                 = 5
	mailpitPEHeaderBytes                = 64
)

// MailpitInstallOptions mengatur endpoint, allowlist host, HTTP client, dan batas ukuran instalasi Mailpit.
type MailpitInstallOptions struct {
	APIURL          string
	AllowedHosts    []string
	HTTPClient      *http.Client
	MaxArchiveBytes int64
	MaxBinaryBytes  int64
}

// MailpitInstallResult merangkum hasil instalasi biner Mailpit yang telah terverifikasi.
type MailpitInstallResult struct {
	Version    string `json:"version"`
	BinaryPath string `json:"binaryPath"`
	SHA256     string `json:"sha256"`
	ReleaseURL string `json:"releaseUrl"`
}

type mailpitGitHubRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

type mailpitReleaseMeta struct {
	Release       mailpitGitHubRelease
	ArchiveURL    string
	ArchiveDigest string
	SidecarURL    string
	ChecksumsURL  string
	ReleaseURL    string
}

func defaultMailpitAllowedHosts() []string {
	hosts := make([]string, 0, 1+len(updater.DefaultAllowedHosts()))
	hosts = append(hosts, "api.github.com")
	hosts = append(hosts, updater.DefaultAllowedHosts()...)
	return hosts
}

func buildMailpitAPIHTTPClient(base *http.Client, allowedHosts []string) *http.Client {
	client := &http.Client{Timeout: defaultMailpitAPITimeout}
	if base != nil {
		client.Transport = base.Transport
		client.Jar = base.Jar
		if base.Timeout > 0 {
			client.Timeout = base.Timeout
		}
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxMailpitRedirects {
			return fmt.Errorf("mailpit API stopped after %d redirects", maxMailpitRedirects)
		}
		if err := updater.ValidateDownloadURL(req.URL.String(), allowedHosts, false); err != nil {
			return fmt.Errorf("mailpit API redirect blocked: %w", err)
		}
		return nil
	}
	return client
}

// StagedMailpitBinary menyimpan hasil unduhan & verifikasi Mailpit di direktori staging
// sebelum fase kritis stop-swap-restart pada biner tujuan.
type StagedMailpitBinary struct {
	Version    string
	StagedPath string
	SHA256     string
	ReleaseURL string
	workDir    string
}

// Cleanup menghapus direktori staging sementara secara idempoten.
func (s *StagedMailpitBinary) Cleanup() {
	if s == nil || s.workDir == "" {
		return
	}
	_ = os.RemoveAll(s.workDir)
	s.workDir = ""
}

// StageLatestMailpit mengunduh rilis resmi terbaru axllent/mailpit, memverifikasi SHA-256,
// mencegah Zip-Slip, dan memvalidasi header PE ke direktori staging sementara tanpa menyentuh biner aktif.
func StageLatestMailpit(ctx context.Context, stagingParentDir string, opts MailpitInstallOptions) (StagedMailpitBinary, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	destDir := strings.TrimSpace(stagingParentDir)
	if destDir == "" {
		return StagedMailpitBinary{}, errors.New("staging parent directory for mailpit.exe is empty")
	}
	destDir = filepath.Clean(destDir)

	apiURL := strings.TrimSpace(opts.APIURL)
	if apiURL == "" {
		apiURL = DefaultMailpitLatestAPIURL
	}

	allowedHosts := opts.AllowedHosts
	if len(allowedHosts) == 0 {
		allowedHosts = defaultMailpitAllowedHosts()
	}

	maxArchiveBytes := opts.MaxArchiveBytes
	if maxArchiveBytes <= 0 {
		maxArchiveBytes = defaultMailpitMaxArchiveBytes
	}

	maxBinaryBytes := opts.MaxBinaryBytes
	if maxBinaryBytes <= 0 {
		maxBinaryBytes = defaultMailpitMaxBinaryBytes
	}

	if err := updater.ValidateDownloadURL(apiURL, allowedHosts, false); err != nil {
		return StagedMailpitBinary{}, fmt.Errorf("invalid Mailpit release API URL: %w", err)
	}

	meta, err := fetchLatestMailpitRelease(ctx, apiURL, allowedHosts, opts.HTTPClient)
	if err != nil {
		return StagedMailpitBinary{}, err
	}

	dlClient := &updater.Client{
		CurrentVersion:   "mailpit-installer",
		HTTPClient:       opts.HTTPClient,
		AllowedHosts:     allowedHosts,
		AllowHTTP:        false,
		MaxDownloadBytes: maxArchiveBytes,
	}

	expectedSHA256, err := resolveExpectedMailpitSHA256(ctx, meta, dlClient, allowedHosts, opts.HTTPClient)
	if err != nil {
		return StagedMailpitBinary{}, err
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return StagedMailpitBinary{}, fmt.Errorf("create Mailpit directory: %w", err)
	}

	workDir, err := os.MkdirTemp(destDir, ".mailpit-install-*")
	if err != nil {
		return StagedMailpitBinary{}, fmt.Errorf("create Mailpit staging directory: %w", err)
	}
	keepWorkDir := false
	defer func() {
		if !keepWorkDir {
			_ = os.RemoveAll(workDir)
		}
	}()

	archivePath := filepath.Join(workDir, MailpitWindowsAssetName)
	if err := dlClient.DownloadAsset(ctx, meta.ArchiveURL, archivePath, expectedSHA256, nil); err != nil {
		return StagedMailpitBinary{}, fmt.Errorf("download Mailpit archive: %w", err)
	}

	stagedExePath := filepath.Join(workDir, "mailpit.exe")
	if err := extractVerifiedMailpitBinary(archivePath, stagedExePath, maxBinaryBytes); err != nil {
		return StagedMailpitBinary{}, err
	}

	keepWorkDir = true
	return StagedMailpitBinary{
		Version:    strings.TrimSpace(meta.Release.TagName),
		StagedPath: stagedExePath,
		SHA256:     expectedSHA256,
		ReleaseURL: meta.ReleaseURL,
		workDir:    workDir,
	}, nil
}

// ApplyStagedMailpit memindahkan biner Mailpit yang sudah terverifikasi dari staging ke destBinaryPath secara atomik.
func ApplyStagedMailpit(staged StagedMailpitBinary, destBinaryPath string) (MailpitInstallResult, error) {
	cleanedDest := strings.TrimSpace(destBinaryPath)
	if cleanedDest == "" {
		return MailpitInstallResult{}, errors.New("destination path for mailpit.exe is empty")
	}
	cleanedDest = filepath.Clean(cleanedDest)

	if strings.TrimSpace(staged.StagedPath) == "" {
		return MailpitInstallResult{}, errors.New("staged mailpit.exe path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(cleanedDest), 0o755); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("create Mailpit directory: %w", err)
	}

	if err := swapFileSafely(staged.StagedPath, cleanedDest, renameWithRetry); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("install mailpit.exe: %w", err)
	}

	return MailpitInstallResult{
		Version:    staged.Version,
		BinaryPath: cleanedDest,
		SHA256:     staged.SHA256,
		ReleaseURL: staged.ReleaseURL,
	}, nil
}

// InstallLatestMailpit mengunduh rilis resmi terbaru axllent/mailpit, memverifikasi SHA-256
// melalui field digest GitHub API, berkas .sha256 pendamping, atau checksums.txt, mencegah Zip-Slip,
// memvalidasi header PE, lalu mengganti destBinaryPath secara atomik.
func InstallLatestMailpit(ctx context.Context, destBinaryPath string, opts MailpitInstallOptions) (MailpitInstallResult, error) {
	cleanedDest := strings.TrimSpace(destBinaryPath)
	if cleanedDest == "" {
		return MailpitInstallResult{}, errors.New("destination path for mailpit.exe is empty")
	}
	cleanedDest = filepath.Clean(cleanedDest)

	staged, err := StageLatestMailpit(ctx, filepath.Dir(cleanedDest), opts)
	if err != nil {
		return MailpitInstallResult{}, err
	}
	defer staged.Cleanup()

	return ApplyStagedMailpit(staged, cleanedDest)
}

// InstallMailpitFromLocalFile mengimpor arsip .zip atau biner .exe Mailpit lokal,
// memvalidasi Zip-Slip/header PE Windows (MZ), menghitung SHA-256, dan memasangnya secara atomik.
func InstallMailpitFromLocalFile(sourcePath string, destBinaryPath string) (MailpitInstallResult, error) {
	cleanedSource := strings.TrimSpace(sourcePath)
	if cleanedSource == "" {
		return MailpitInstallResult{}, errors.New("source file path for Mailpit is empty")
	}
	cleanedSource = filepath.Clean(cleanedSource)

	cleanedDest := strings.TrimSpace(destBinaryPath)
	if cleanedDest == "" {
		return MailpitInstallResult{}, errors.New("destination path for mailpit.exe is empty")
	}
	cleanedDest = filepath.Clean(cleanedDest)

	info, err := os.Stat(cleanedSource)
	if err != nil {
		return MailpitInstallResult{}, fmt.Errorf("stat local Mailpit file: %w", err)
	}
	if info.IsDir() {
		return MailpitInstallResult{}, fmt.Errorf("local Mailpit path %s is a directory", cleanedSource)
	}

	destDir := filepath.Dir(cleanedDest)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("create Mailpit directory: %w", err)
	}

	workDir, err := os.MkdirTemp(destDir, ".mailpit-import-*")
	if err != nil {
		return MailpitInstallResult{}, fmt.Errorf("create Mailpit staging directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(workDir)
	}()

	stagedExePath := filepath.Join(workDir, "mailpit.exe")
	var sha256Hex string

	switch strings.ToLower(filepath.Ext(cleanedSource)) {
	case ".zip":
		if err := extractVerifiedMailpitBinary(cleanedSource, stagedExePath, defaultMailpitMaxBinaryBytes); err != nil {
			return MailpitInstallResult{}, err
		}
		sha256Hex, err = hashFileSHA256(stagedExePath)
		if err != nil {
			return MailpitInstallResult{}, fmt.Errorf("hash extracted mailpit.exe: %w", err)
		}
	case ".exe":
		if info.Size() <= 0 {
			return MailpitInstallResult{}, errors.New("local mailpit.exe file is empty")
		}
		if info.Size() > defaultMailpitMaxBinaryBytes {
			return MailpitInstallResult{}, fmt.Errorf("local mailpit.exe size exceeds limit (%d bytes)", defaultMailpitMaxBinaryBytes)
		}
		sha256Hex, err = copyVerifiedLocalMailpitExe(cleanedSource, stagedExePath, defaultMailpitMaxBinaryBytes)
		if err != nil {
			return MailpitInstallResult{}, err
		}
	default:
		return MailpitInstallResult{}, fmt.Errorf("unsupported Mailpit file format %q (use .zip or .exe)", filepath.Ext(cleanedSource))
	}

	if err := swapFileSafely(stagedExePath, cleanedDest, renameWithRetry); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("install mailpit.exe: %w", err)
	}

	return MailpitInstallResult{
		BinaryPath: cleanedDest,
		SHA256:     sha256Hex,
		ReleaseURL: MailpitReleasesPageURL,
	}, nil
}

func fetchLatestMailpitRelease(
	ctx context.Context,
	apiURL string,
	allowedHosts []string,
	baseClient *http.Client,
) (mailpitReleaseMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return mailpitReleaseMeta{}, fmt.Errorf("create Mailpit release request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-mailpit-installer")
	req.Header.Set("Accept", "application/vnd.github+json")

	apiClient := buildMailpitAPIHTTPClient(baseClient, allowedHosts)
	resp, err := apiClient.Do(req)
	if err != nil {
		return mailpitReleaseMeta{}, fmt.Errorf("fetch Mailpit latest release: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return mailpitReleaseMeta{}, fmt.Errorf("Mailpit release API returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, updater.DefaultMaxManifestBytes+1))
	if err != nil {
		return mailpitReleaseMeta{}, fmt.Errorf("read Mailpit release response: %w", err)
	}
	if int64(len(body)) > updater.DefaultMaxManifestBytes {
		return mailpitReleaseMeta{}, fmt.Errorf("Mailpit release manifest exceeds %d bytes", updater.DefaultMaxManifestBytes)
	}

	var rel mailpitGitHubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return mailpitReleaseMeta{}, fmt.Errorf("parse Mailpit release JSON: %w", err)
	}

	var meta mailpitReleaseMeta
	meta.Release = rel
	for _, a := range rel.Assets {
		name := strings.TrimSpace(a.Name)
		switch {
		case strings.EqualFold(name, MailpitWindowsAssetName):
			meta.ArchiveURL = strings.TrimSpace(a.BrowserDownloadURL)
			meta.ArchiveDigest = strings.TrimSpace(a.Digest)
		case strings.EqualFold(name, MailpitWindowsSHA256AssetName):
			meta.SidecarURL = strings.TrimSpace(a.BrowserDownloadURL)
		case strings.EqualFold(name, MailpitChecksumsAssetName):
			meta.ChecksumsURL = strings.TrimSpace(a.BrowserDownloadURL)
		}
	}

	if meta.ArchiveURL == "" {
		return mailpitReleaseMeta{}, fmt.Errorf("Mailpit release does not contain asset %s", MailpitWindowsAssetName)
	}
	if err := updater.ValidateDownloadURL(meta.ArchiveURL, allowedHosts, false); err != nil {
		return mailpitReleaseMeta{}, fmt.Errorf("untrusted Mailpit archive URL: %w", err)
	}

	releaseURL := updater.ValidateReleaseURL(rel.HTMLURL)
	if releaseURL == "" {
		releaseURL = MailpitReleasesPageURL
	}
	meta.ReleaseURL = releaseURL

	return meta, nil
}

func parseSHA256Digest(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty SHA-256 digest")
	}
	if len(trimmed) >= len("sha256:") && strings.EqualFold(trimmed[:len("sha256:")], "sha256:") {
		trimmed = strings.TrimSpace(trimmed[len("sha256:"):])
	}
	if len(trimmed) != sha256.Size*2 {
		return "", fmt.Errorf("invalid SHA-256 length (%d chars, expected %d)", len(trimmed), sha256.Size*2)
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		return "", fmt.Errorf("invalid SHA-256 hex digest: %w", err)
	}
	return strings.ToLower(trimmed), nil
}

func resolveExpectedMailpitSHA256(
	ctx context.Context,
	meta mailpitReleaseMeta,
	dlClient *updater.Client,
	allowedHosts []string,
	baseClient *http.Client,
) (string, error) {
	if meta.ArchiveDigest != "" {
		hash, err := parseSHA256Digest(meta.ArchiveDigest)
		if err != nil {
			return "", fmt.Errorf("invalid Mailpit asset SHA-256 digest: %w", err)
		}
		return hash, nil
	}

	if meta.SidecarURL != "" {
		if err := updater.ValidateDownloadURL(meta.SidecarURL, allowedHosts, false); err != nil {
			return "", fmt.Errorf("untrusted Mailpit sidecar checksum URL: %w", err)
		}
		return fetchSidecarSHA256(ctx, meta.SidecarURL, allowedHosts, baseClient)
	}

	if meta.ChecksumsURL != "" {
		if err := updater.ValidateDownloadURL(meta.ChecksumsURL, allowedHosts, false); err != nil {
			return "", fmt.Errorf("untrusted Mailpit checksums URL: %w", err)
		}
		checksums, err := dlClient.FetchChecksums(ctx, meta.ChecksumsURL)
		if err != nil {
			return "", fmt.Errorf("fetch Mailpit checksums: %w", err)
		}
		expectedSHA256, err := updater.LookupChecksum(checksums, MailpitWindowsAssetName)
		if err != nil {
			return "", fmt.Errorf("lookup Mailpit archive checksum: %w", err)
		}
		return expectedSHA256, nil
	}

	return "", fmt.Errorf(
		"Mailpit release does not provide a valid SHA-256 digest, %s, or %s for %s",
		MailpitWindowsSHA256AssetName,
		MailpitChecksumsAssetName,
		MailpitWindowsAssetName,
	)
}

func fetchSidecarSHA256(
	ctx context.Context,
	sidecarURL string,
	allowedHosts []string,
	baseClient *http.Client,
) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sidecarURL, nil)
	if err != nil {
		return "", fmt.Errorf("create Mailpit sidecar checksum request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-mailpit-installer")

	resp, err := buildMailpitAPIHTTPClient(baseClient, allowedHosts).Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch Mailpit sidecar checksum: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Mailpit sidecar checksum returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, updater.DefaultMaxChecksumsBytes+1))
	if err != nil {
		return "", fmt.Errorf("read Mailpit sidecar checksum: %w", err)
	}
	if int64(len(body)) > updater.DefaultMaxChecksumsBytes {
		return "", fmt.Errorf("Mailpit sidecar checksum exceeds %d bytes", updater.DefaultMaxChecksumsBytes)
	}

	for _, rawLine := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 1 {
			hash, err := parseSHA256Digest(fields[0])
			if err != nil {
				return "", fmt.Errorf("invalid Mailpit sidecar SHA-256: %w", err)
			}
			return hash, nil
		}
		break
	}

	checksums, err := updater.ParseChecksumsManifest(body)
	if err != nil {
		return "", fmt.Errorf("parse Mailpit sidecar checksum: %w", err)
	}
	hash, err := updater.LookupChecksum(checksums, MailpitWindowsAssetName)
	if err != nil {
		return "", fmt.Errorf("lookup Mailpit sidecar checksum: %w", err)
	}
	return hash, nil
}

func hashFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = f.Close()
	}()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyVerifiedLocalMailpitExe(srcPath, stagedExePath string, maxBinaryBytes int64) (string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", fmt.Errorf("open local mailpit.exe: %w", err)
	}
	defer func() {
		_ = src.Close()
	}()

	dst, err := os.OpenFile(stagedExePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", fmt.Errorf("create staged mailpit.exe: %w", err)
	}

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(dst, hasher), io.LimitReader(src, maxBinaryBytes+1))
	closeErr := dst.Close()
	if copyErr != nil {
		_ = os.Remove(stagedExePath)
		return "", fmt.Errorf("copy local mailpit.exe: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(stagedExePath)
		return "", fmt.Errorf("close staged mailpit.exe: %w", closeErr)
	}
	if written == 0 {
		_ = os.Remove(stagedExePath)
		return "", errors.New("local mailpit.exe file is empty")
	}
	if written > maxBinaryBytes {
		_ = os.Remove(stagedExePath)
		return "", fmt.Errorf("local mailpit.exe size exceeds limit (%d bytes)", maxBinaryBytes)
	}

	if err := validatePEFileHeader(stagedExePath); err != nil {
		_ = os.Remove(stagedExePath)
		return "", fmt.Errorf("invalid mailpit.exe PE binary: %w", err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractVerifiedMailpitBinary(archivePath, stagedExePath string, maxBinaryBytes int64) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open Mailpit zip archive: %w", err)
	}
	defer func() {
		_ = reader.Close()
	}()

	var targetEntry *zip.File
	for _, entry := range reader.File {
		if entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink entry not allowed in Mailpit archive: %s", entry.Name)
		}
		endsWithSlash := strings.HasSuffix(entry.Name, "/") || strings.HasSuffix(entry.Name, "\\")
		if endsWithSlash && entry.UncompressedSize64 > 0 {
			return fmt.Errorf("non-directory zip entry ends with slash: %q", entry.Name)
		}
		isDir := entry.FileInfo().IsDir() || endsWithSlash
		norm, err := updater.ValidateZipEntryPath(entry.Name, isDir)
		if err != nil {
			return err
		}
		if isDir {
			continue
		}
		if strings.EqualFold(path.Base(norm), "mailpit.exe") {
			if targetEntry != nil {
				return fmt.Errorf("duplicate mailpit.exe entry in archive: %s", entry.Name)
			}
			targetEntry = entry
		}
	}

	if targetEntry == nil {
		return errors.New("mailpit.exe not found in archive")
	}
	if targetEntry.UncompressedSize64 > uint64(maxBinaryBytes) {
		return fmt.Errorf("mailpit.exe uncompressed size exceeds limit (%d bytes)", maxBinaryBytes)
	}

	if _, err := extractSingleFile(targetEntry, stagedExePath, maxBinaryBytes, maxBinaryBytes); err != nil {
		return fmt.Errorf("extract mailpit.exe: %w", err)
	}

	if err := validatePEFileHeader(stagedExePath); err != nil {
		_ = os.Remove(stagedExePath)
		return fmt.Errorf("invalid mailpit.exe PE binary: %w", err)
	}
	return nil
}

func validatePEFileHeader(exePath string) error {
	f, err := os.Open(exePath)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	header := make([]byte, mailpitPEHeaderBytes)
	n, err := io.ReadFull(f, header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	return updater.ValidatePEHeader(header[:n])
}
