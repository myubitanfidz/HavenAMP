package updater

import (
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
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultReleaseAPIURL is the GitHub Releases API endpoint for latest release checks.
	DefaultReleaseAPIURL = "https://api.github.com/repos/myubitanfidz/HavenAMP/releases/latest"
	// DefaultMaxManifestBytes limits the maximum size of the release API JSON response.
	DefaultMaxManifestBytes int64 = 2 * 1024 * 1024
	// DefaultMaxChecksumsBytes limits the maximum size of checksums.sha256 manifest downloads.
	DefaultMaxChecksumsBytes int64 = 64 * 1024
	// DefaultMaxDownloadBytes limits the maximum size of a downloaded release archive.
	DefaultMaxDownloadBytes int64 = 512 * 1024 * 1024
	// ChecksumsAssetName is the expected filename for the release SHA256 manifest asset.
	ChecksumsAssetName = "checksums.sha256"

	defaultAPITimeout      = 15 * time.Second
	defaultDownloadTimeout = 15 * time.Minute
	maxDownloadRedirects   = 5
	progressEmitInterval   = 120 * time.Millisecond
)

// PackageKind classifies the scope of a release package.
type PackageKind string

const (
	PackageKindCore      PackageKind = "core"
	PackageKindFull      PackageKind = "full"
	PackageKindComponent PackageKind = "component"
)

// ComponentKind identifies a specific runtime component inside a package.
type ComponentKind string

const (
	ComponentNone    ComponentKind = ""
	ComponentNginx   ComponentKind = "nginx"
	ComponentPHP     ComponentKind = "php"
	ComponentMySQL   ComponentKind = "mysql"
	ComponentAdminer ComponentKind = "adminer"
)

// ReleaseAsset describes a downloadable ZIP asset from a GitHub release.
type ReleaseAsset struct {
	Name        string        `json:"name"`
	DownloadURL string        `json:"downloadUrl"`
	Size        int64         `json:"size"`
	Kind        PackageKind   `json:"kind"`
	Component   ComponentKind `json:"component,omitempty"`
	Label       string        `json:"label"`
}

// UpdateCheckResult summarizes the latest release check against the current version.
type UpdateCheckResult struct {
	CurrentVersion  string         `json:"currentVersion"`
	LatestVersion   string         `json:"latestVersion"`
	TagName         string         `json:"tagName"`
	ReleaseName     string         `json:"releaseName"`
	ReleaseURL      string         `json:"releaseUrl"`
	ReleaseNotes    string         `json:"releaseNotes"`
	PublishedAt     string         `json:"publishedAt"`
	AssetSize       int64          `json:"assetSize"`
	UpdateAvailable bool           `json:"updateAvailable"`
	ChecksumsURL    string         `json:"checksumsUrl,omitempty"`
	Assets          []ReleaseAsset `json:"assets"`
}

// ProgressEvent reports download or staging progress to callers.
type ProgressEvent struct {
	Stage      string `json:"stage"`
	Message    string `json:"message"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
}

// ApplyResult summarizes the outcome of applying an update package.
type ApplyResult struct {
	Success           bool          `json:"success"`
	RequiresRestart   bool          `json:"requiresRestart"`
	Kind              PackageKind   `json:"kind"`
	Component         ComponentKind `json:"component,omitempty"`
	AppliedFiles      []string      `json:"appliedFiles,omitempty"`
	BackupPaths       []string      `json:"backupPaths,omitempty"`
	RestartedServices []string      `json:"restartedServices,omitempty"`
	HelperScriptPath  string        `json:"helperScriptPath,omitempty"`
	Message           string        `json:"message"`
}

// Client checks for updates and downloads release assets securely.
type Client struct {
	CurrentVersion   string
	ReleaseAPIURL    string
	HTTPClient       *http.Client
	AllowedHosts     []string
	AllowHTTP        bool
	MaxDownloadBytes int64
}

// DefaultAllowedHosts returns the trusted hostnames permitted for release downloads.
func DefaultAllowedHosts() []string {
	return []string{
		"github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
	}
}

// NewClient constructs an updater Client configured with secure defaults.
func NewClient(currentVersion string) *Client {
	return &Client{
		CurrentVersion:   strings.TrimSpace(currentVersion),
		ReleaseAPIURL:    DefaultReleaseAPIURL,
		HTTPClient:       &http.Client{Timeout: defaultAPITimeout},
		AllowedHosts:     DefaultAllowedHosts(),
		AllowHTTP:        false,
		MaxDownloadBytes: DefaultMaxDownloadBytes,
	}
}

// ValidateDownloadURL ensures a download URL uses HTTPS (unless allowHTTP is true),
// contains no userinfo credentials, and matches an allowed hostname exactly.
func ValidateDownloadURL(rawURL string, allowedHosts []string, allowHTTP bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("download URL is empty")
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid download URL: %w", err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowHTTP && scheme == "http") {
		return fmt.Errorf("disallowed URL scheme %q", u.Scheme)
	}

	if u.User != nil {
		return errors.New("download URL must not contain userinfo")
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return errors.New("download URL has empty hostname")
	}

	for _, allowed := range allowedHosts {
		candidate := strings.ToLower(strings.TrimSpace(allowed))
		if candidate != "" && host == candidate {
			return nil
		}
	}

	return fmt.Errorf("download host %q is not in allowed hosts", host)
}

type githubReleasePayload struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

// CheckLatest fetches the latest GitHub release metadata and filters valid ZIP assets.
func (c *Client) CheckLatest(ctx context.Context) (UpdateCheckResult, error) {
	if c == nil {
		return UpdateCheckResult{}, errors.New("updater client is nil")
	}

	apiURL := strings.TrimSpace(c.ReleaseAPIURL)
	if apiURL == "" {
		apiURL = DefaultReleaseAPIURL
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultAPITimeout}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return UpdateCheckResult{}, fmt.Errorf("create release request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-updater/"+c.CurrentVersion)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return UpdateCheckResult{}, fmt.Errorf("fetch latest release: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return UpdateCheckResult{}, fmt.Errorf("release API returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, DefaultMaxManifestBytes+1))
	if err != nil {
		return UpdateCheckResult{}, fmt.Errorf("read release response: %w", err)
	}
	if int64(len(body)) > DefaultMaxManifestBytes {
		return UpdateCheckResult{}, fmt.Errorf("release manifest exceeds %d bytes", DefaultMaxManifestBytes)
	}

	var rel githubReleasePayload
	if err := json.Unmarshal(body, &rel); err != nil {
		return UpdateCheckResult{}, fmt.Errorf("parse release JSON: %w", err)
	}

	var checksumsURL string
	assets := make([]ReleaseAsset, 0, len(rel.Assets))
	for _, a := range rel.Assets {
		trimmedName := strings.TrimSpace(a.Name)
		if strings.EqualFold(trimmedName, ChecksumsAssetName) {
			if err := ValidateDownloadURL(a.BrowserDownloadURL, c.AllowedHosts, c.AllowHTTP); err == nil {
				checksumsURL = a.BrowserDownloadURL
			}
			continue
		}
		if !strings.HasSuffix(strings.ToLower(trimmedName), ".zip") {
			continue
		}
		if err := ValidateDownloadURL(a.BrowserDownloadURL, c.AllowedHosts, c.AllowHTTP); err != nil {
			continue
		}
		kind, component, label := ClassifyAssetName(a.Name)
		assets = append(assets, ReleaseAsset{
			Name:        a.Name,
			DownloadURL: a.BrowserDownloadURL,
			Size:        a.Size,
			Kind:        kind,
			Component:   component,
			Label:       label,
		})
	}

	sort.SliceStable(assets, func(i, j int) bool {
		return assets[i].Kind == PackageKindCore && assets[j].Kind != PackageKindCore
	})

	var assetSize int64
	if len(assets) > 0 {
		assetSize = assets[0].Size
	}

	latestVersion := trimVersionPrefix(rel.TagName)
	return UpdateCheckResult{
		CurrentVersion:  c.CurrentVersion,
		LatestVersion:   latestVersion,
		TagName:         rel.TagName,
		ReleaseName:     rel.Name,
		ReleaseURL:      ValidateReleaseURL(rel.HTMLURL),
		ReleaseNotes:    rel.Body,
		PublishedAt:     rel.PublishedAt,
		AssetSize:       assetSize,
		UpdateAvailable: IsNewerVersion(c.CurrentVersion, rel.TagName),
		ChecksumsURL:    checksumsURL,
		Assets:          assets,
	}, nil
}

// ValidateReleaseURL returns a normalized HTTPS release page URL without userinfo,
// or an empty string if the URL is invalid or uses a disallowed scheme.
func ValidateReleaseURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil || strings.TrimSpace(u.Hostname()) == "" {
		return ""
	}
	return u.String()
}

// ParseChecksumsManifest parses a sha256sum manifest supporting "<hash>  <filename>"
// and "<hash> *<filename>" lines with LF or CRLF endings.
func ParseChecksumsManifest(raw []byte) (map[string]string, error) {
	lines := strings.Split(string(raw), "\n")
	out := make(map[string]string)

	for idx, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}

		if len(line) < 67 {
			return nil, fmt.Errorf("malformed checksums line %d: entry too short", idx+1)
		}

		hashPart := line[:64]
		if _, err := decodeSHA256Hex(hashPart); err != nil {
			return nil, fmt.Errorf("malformed checksums line %d: %w", idx+1, err)
		}

		sep := line[64:66]
		if sep != "  " && sep != " *" {
			return nil, fmt.Errorf("malformed checksums line %d: invalid separator", idx+1)
		}

		filename := strings.TrimSpace(line[66:])
		if filename == "" {
			return nil, fmt.Errorf("malformed checksums line %d: empty filename", idx+1)
		}

		normalizedHash := strings.ToLower(hashPart)
		if existing, exists := out[filename]; exists && existing != normalizedHash {
			return nil, fmt.Errorf("conflicting checksum entries for %q", filename)
		}
		out[filename] = normalizedHash
	}

	if len(out) == 0 {
		return nil, errors.New("checksums manifest is empty")
	}
	return out, nil
}

// FetchChecksums downloads and parses a release checksums.sha256 manifest with strict host,
// redirect, and size limits (max 64 KiB).
func (c *Client) FetchChecksums(ctx context.Context, checksumsURL string) (map[string]string, error) {
	body, err := c.fetchChecksumsRaw(ctx, checksumsURL)
	if err != nil {
		return nil, err
	}
	return ParseChecksumsManifest(body)
}

// FetchChecksumsToFile downloads, validates, and atomically persists checksums.sha256 to destPath.
func (c *Client) FetchChecksumsToFile(ctx context.Context, checksumsURL, destPath string) (map[string]string, error) {
	if strings.TrimSpace(destPath) == "" {
		return nil, errors.New("updater: checksums destination path is empty")
	}
	body, err := c.fetchChecksumsRaw(ctx, checksumsURL)
	if err != nil {
		return nil, err
	}
	parsed, err := ParseChecksumsManifest(body)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(destPath, body, 0o644); err != nil {
		return nil, fmt.Errorf("updater: persist checksums manifest: %w", err)
	}
	return parsed, nil
}

func (c *Client) fetchChecksumsRaw(ctx context.Context, checksumsURL string) ([]byte, error) {
	if c == nil {
		return nil, errors.New("updater client is nil")
	}
	if strings.TrimSpace(checksumsURL) == "" {
		return nil, errors.New("release does not provide checksums.sha256")
	}
	if err := ValidateDownloadURL(checksumsURL, c.AllowedHosts, c.AllowHTTP); err != nil {
		return nil, err
	}

	dlClient := c.buildDownloadClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create checksums request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-updater/"+c.CurrentVersion)

	resp, err := dlClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download checksums manifest: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("checksums download returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, DefaultMaxChecksumsBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read checksums manifest: %w", err)
	}
	if int64(len(body)) > DefaultMaxChecksumsBytes {
		return nil, fmt.Errorf("checksums manifest exceeds %d bytes", DefaultMaxChecksumsBytes)
	}
	return body, nil
}

// LookupChecksum resolves the expected SHA256 hex digest for assetName from a parsed manifest.
func LookupChecksum(checksums map[string]string, assetName string) (string, error) {
	target := strings.TrimSpace(assetName)
	if len(checksums) == 0 || target == "" {
		return "", fmt.Errorf("asset %q not found in checksums.sha256", target)
	}
	if hash, ok := checksums[target]; ok {
		return hash, nil
	}
	for name, hash := range checksums {
		if strings.EqualFold(name, target) {
			return hash, nil
		}
	}
	return "", fmt.Errorf("asset %q not found in checksums.sha256", target)
}

func decodeSHA256Hex(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != sha256.Size*2 {
		return nil, fmt.Errorf("invalid sha256 hash length %d (want %d)", len(trimmed), sha256.Size*2)
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != sha256.Size {
		return nil, errors.New("invalid sha256 hex encoding")
	}
	return decoded, nil
}

// DownloadAsset downloads a release asset to destPath atomically via a .part temporary file
// and verifies its SHA256 digest in constant time before finalizing.
func (c *Client) DownloadAsset(ctx context.Context, downloadURL, destPath, expectedSHA256 string, onProgress func(ProgressEvent)) error {
	if c == nil {
		return errors.New("updater client is nil")
	}
	if err := ValidateDownloadURL(downloadURL, c.AllowedHosts, c.AllowHTTP); err != nil {
		return err
	}
	if strings.TrimSpace(destPath) == "" {
		return errors.New("destination path is empty")
	}
	expectedBytes, err := decodeSHA256Hex(expectedSHA256)
	if err != nil {
		return fmt.Errorf("missing or invalid expected sha256 checksum: %w", err)
	}

	maxBytes := c.MaxDownloadBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDownloadBytes
	}

	dlClient := c.buildDownloadClient()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return fmt.Errorf("create download request: %w", err)
	}
	req.Header.Set("User-Agent", "HavenAMP-updater/"+c.CurrentVersion)

	resp, err := dlClient.Do(req)
	if err != nil {
		return fmt.Errorf("download asset: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned status %d", resp.StatusCode)
	}

	if resp.ContentLength > maxBytes {
		return fmt.Errorf("asset size %d exceeds limit %d bytes", resp.ContentLength, maxBytes)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return fmt.Errorf("create download directory: %w", err)
	}

	partPath := destPath + ".part"
	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create partial download file: %w", err)
	}

	cleanupPart := true
	defer func() {
		_ = out.Close()
		if cleanupPart {
			_ = os.Remove(partPath)
		}
	}()

	total := resp.ContentLength
	if onProgress != nil {
		onProgress(ProgressEvent{
			Stage:   "downloading",
			Message: "Mengunduh paket pembaruan...",
			Total:   total,
			Percent: 0,
		})
	}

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
				return fmt.Errorf("downloaded bytes exceed maximum limit %d", maxBytes)
			}
			if _, writeErr := writer.Write(buf[:n]); writeErr != nil {
				return fmt.Errorf("write partial download: %w", writeErr)
			}
			if onProgress != nil && time.Since(lastEmit) >= progressEmitInterval {
				onProgress(ProgressEvent{
					Stage:      "downloading",
					Message:    "Mengunduh paket pembaruan...",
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
			return fmt.Errorf("read download stream: %w", readErr)
		}
	}

	if err := out.Close(); err != nil {
		return fmt.Errorf("flush partial download: %w", err)
	}

	actualBytes := hasher.Sum(nil)
	if subtle.ConstantTimeCompare(actualBytes, expectedBytes) != 1 {
		return fmt.Errorf(
			"sha256 checksum mismatch: expected %s, got %s",
			strings.ToLower(strings.TrimSpace(expectedSHA256)),
			hex.EncodeToString(actualBytes),
		)
	}

	if err := os.Rename(partPath, destPath); err != nil {
		return fmt.Errorf("finalize downloaded file: %w", err)
	}
	cleanupPart = false

	if onProgress != nil {
		percent := 100
		if total > 0 {
			percent = calcPercent(downloaded, total)
		}
		onProgress(ProgressEvent{
			Stage:      "downloading",
			Message:    "Unduhan selesai",
			Downloaded: downloaded,
			Total:      total,
			Percent:    percent,
		})
	}

	return nil
}

func (c *Client) buildDownloadClient() *http.Client {
	dlClient := &http.Client{Timeout: defaultDownloadTimeout}
	if c.HTTPClient != nil {
		dlClient.Transport = c.HTTPClient.Transport
		dlClient.Jar = c.HTTPClient.Jar
		if c.HTTPClient.Timeout >= 10*time.Minute {
			dlClient.Timeout = c.HTTPClient.Timeout
		}
	}
	dlClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxDownloadRedirects {
			return fmt.Errorf("stopped after %d redirects", maxDownloadRedirects)
		}
		if err := ValidateDownloadURL(req.URL.String(), c.AllowedHosts, c.AllowHTTP); err != nil {
			return fmt.Errorf("redirect blocked: %w", err)
		}
		return nil
	}
	return dlClient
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

// CompareSemver compares two semantic version strings, returning -1, 0, or 1.
func CompareSemver(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)

	for i := 0; i < 3; i++ {
		if pa.core[i] < pb.core[i] {
			return -1
		}
		if pa.core[i] > pb.core[i] {
			return 1
		}
	}

	if pa.prerelease == "" && pb.prerelease == "" {
		return 0
	}
	if pa.prerelease != "" && pb.prerelease == "" {
		return -1
	}
	if pa.prerelease == "" && pb.prerelease != "" {
		return 1
	}

	partsA := strings.Split(pa.prerelease, ".")
	partsB := strings.Split(pb.prerelease, ".")
	limit := len(partsA)
	if len(partsB) < limit {
		limit = len(partsB)
	}
	for i := 0; i < limit; i++ {
		cmp := comparePrereleaseID(partsA[i], partsB[i])
		if cmp != 0 {
			return cmp
		}
	}
	if len(partsA) < len(partsB) {
		return -1
	}
	if len(partsA) > len(partsB) {
		return 1
	}
	return 0
}

// IsNewerVersion returns true when latest represents a strictly newer version than current.
func IsNewerVersion(current, latest string) bool {
	if strings.TrimSpace(latest) == "" {
		return false
	}
	return CompareSemver(current, latest) < 0
}

// ClassifyAssetName infers the package kind, component, and human-readable label from an asset filename.
func ClassifyAssetName(name string) (PackageKind, ComponentKind, string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lower, "full"):
		return PackageKindFull, ComponentNone, "Full"
	case strings.Contains(lower, "nginx"):
		return PackageKindComponent, ComponentNginx, "Komponen (Nginx)"
	case strings.Contains(lower, "php"):
		return PackageKindComponent, ComponentPHP, "Komponen (PHP)"
	case strings.Contains(lower, "mysql"):
		return PackageKindComponent, ComponentMySQL, "Komponen (MySQL)"
	case strings.Contains(lower, "adminer"):
		return PackageKindComponent, ComponentAdminer, "Komponen (Adminer)"
	case strings.Contains(lower, "core"), strings.Contains(lower, "lite"):
		return PackageKindCore, ComponentNone, "Core"
	default:
		return PackageKindCore, ComponentNone, "Core"
	}
}

type parsedSemver struct {
	core       [3]int
	prerelease string
}

func trimVersionPrefix(v string) string {
	s := strings.TrimSpace(v)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		return s[1:]
	}
	return s
}

func parseSemver(v string) parsedSemver {
	s := trimVersionPrefix(v)
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}

	var out parsedSemver
	out.prerelease = pre
	parts := strings.Split(s, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err == nil && n >= 0 {
			out.core[i] = n
		}
	}
	return out
}

func comparePrereleaseID(a, b string) int {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
		return 0
	case errA == nil && errB != nil:
		return -1
	case errA != nil && errB == nil:
		return 1
	default:
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	}
}
