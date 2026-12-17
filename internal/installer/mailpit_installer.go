package installer

import (
	"archive/zip"
	"context"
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
	} `json:"assets"`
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

// InstallLatestMailpit mengunduh rilis resmi terbaru axllent/mailpit, memverifikasi SHA-256
// melalui checksums.txt, mencegah Zip-Slip, memvalidasi header PE, lalu mengganti destBinaryPath secara atomik.
func InstallLatestMailpit(ctx context.Context, destBinaryPath string, opts MailpitInstallOptions) (MailpitInstallResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	cleanedDest := strings.TrimSpace(destBinaryPath)
	if cleanedDest == "" {
		return MailpitInstallResult{}, errors.New("destination path for mailpit.exe is empty")
	}
	cleanedDest = filepath.Clean(cleanedDest)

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
		return MailpitInstallResult{}, fmt.Errorf("invalid Mailpit release API URL: %w", err)
	}

	rel, archiveURL, checksumsURL, releaseURL, err := fetchLatestMailpitRelease(ctx, apiURL, allowedHosts, opts.HTTPClient)
	if err != nil {
		return MailpitInstallResult{}, err
	}

	dlClient := &updater.Client{
		CurrentVersion:   "mailpit-installer",
		HTTPClient:       opts.HTTPClient,
		AllowedHosts:     allowedHosts,
		AllowHTTP:        false,
		MaxDownloadBytes: maxArchiveBytes,
	}

	checksums, err := dlClient.FetchChecksums(ctx, checksumsURL)
	if err != nil {
		return MailpitInstallResult{}, fmt.Errorf("fetch Mailpit checksums: %w", err)
	}
	expectedSHA256, err := updater.LookupChecksum(checksums, MailpitWindowsAssetName)
	if err != nil {
		return MailpitInstallResult{}, fmt.Errorf("lookup Mailpit archive checksum: %w", err)
	}

	destDir := filepath.Dir(cleanedDest)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("create Mailpit directory: %w", err)
	}

	workDir, err := os.MkdirTemp(destDir, ".mailpit-install-*")
	if err != nil {
		return MailpitInstallResult{}, fmt.Errorf("create Mailpit staging directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(workDir)
	}()

	archivePath := filepath.Join(workDir, MailpitWindowsAssetName)
	if err := dlClient.DownloadAsset(ctx, archiveURL, archivePath, expectedSHA256, nil); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("download Mailpit archive: %w", err)
	}

	stagedExePath := filepath.Join(workDir, "mailpit.exe")
	if err := extractVerifiedMailpitBinary(archivePath, stagedExePath, maxBinaryBytes); err != nil {
		return MailpitInstallResult{}, err
	}

	if err := swapFileSafely(stagedExePath, cleanedDest, renameWithRetry); err != nil {
		return MailpitInstallResult{}, fmt.Errorf("install mailpit.exe: %w", err)
	}

	return MailpitInstallResult{
		Version:    strings.TrimSpace(rel.TagName),
		BinaryPath: cleanedDest,
		SHA256:     expectedSHA256,
		ReleaseURL: releaseURL,
	}, nil
}

func fetchLatestMailpitRelease(
	ctx context.Context,
	apiURL string,
	allowedHosts []string,
	baseClient *http.Client,
) (mailpitGitHubRelease, string, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("create Mailpit release request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-mailpit-installer")
	req.Header.Set("Accept", "application/vnd.github+json")

	apiClient := buildMailpitAPIHTTPClient(baseClient, allowedHosts)
	resp, err := apiClient.Do(req)
	if err != nil {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("fetch Mailpit latest release: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("Mailpit release API returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, updater.DefaultMaxManifestBytes+1))
	if err != nil {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("read Mailpit release response: %w", err)
	}
	if int64(len(body)) > updater.DefaultMaxManifestBytes {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("Mailpit release manifest exceeds %d bytes", updater.DefaultMaxManifestBytes)
	}

	var rel mailpitGitHubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("parse Mailpit release JSON: %w", err)
	}

	var archiveURL, checksumsURL string
	for _, a := range rel.Assets {
		name := strings.TrimSpace(a.Name)
		switch {
		case strings.EqualFold(name, MailpitWindowsAssetName):
			archiveURL = a.BrowserDownloadURL
		case strings.EqualFold(name, MailpitChecksumsAssetName):
			checksumsURL = a.BrowserDownloadURL
		}
	}

	if strings.TrimSpace(archiveURL) == "" {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("Mailpit release does not contain asset %s", MailpitWindowsAssetName)
	}
	if strings.TrimSpace(checksumsURL) == "" {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("Mailpit release does not contain asset %s", MailpitChecksumsAssetName)
	}

	if err := updater.ValidateDownloadURL(archiveURL, allowedHosts, false); err != nil {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("untrusted Mailpit archive URL: %w", err)
	}
	if err := updater.ValidateDownloadURL(checksumsURL, allowedHosts, false); err != nil {
		return mailpitGitHubRelease{}, "", "", "", fmt.Errorf("untrusted Mailpit checksums URL: %w", err)
	}

	releaseURL := updater.ValidateReleaseURL(rel.HTMLURL)
	if releaseURL == "" {
		releaseURL = MailpitReleasesPageURL
	}

	return rel, archiveURL, checksumsURL, releaseURL, nil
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
