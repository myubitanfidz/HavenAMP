package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// PHPVersionGlobal marks a domain or selector as following HavenAMP's global PHP version.
	PHPVersionGlobal = "global"

	// DefaultSinglePHPPort is the backward-compatible default FastCGI port for single-PHP layouts.
	DefaultSinglePHPPort = 9000

	fallbackPortStart = 9100
)

var (
	safePHPVersionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	versionedPHPDirPattern  = regexp.MustCompile(`(?i)^php[-_]\d+\.\d+`)
	folderVersionPattern    = regexp.MustCompile(`(?i)(?:^|[^0-9])php[-_]?(\d+\.\d+(?:\.\d+)?)`)
	cliPHPVersionPattern    = regexp.MustCompile(`(?i)\bPHP\s+(\d+\.\d+(?:\.\d+)?)`)
)

// PHPVersionInfo describes one discovered PHP installation and its isolated FastCGI port.
type PHPVersionInfo struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	Label      string `json:"label"`
	Dir        string `json:"dir"`
	PHPExePath string `json:"phpExePath"`
	CGIExePath string `json:"cgiExePath"`
	IniPath    string `json:"iniPath"`
	ExtDir     string `json:"extDir"`
	Port       int    `json:"port"`
	IsGlobal   bool   `json:"isGlobal"`
	Running    bool   `json:"running"`
	Legacy     bool   `json:"legacy"`
}

// PHPDiscoveryOptions configures deterministic multi-PHP discovery and port assignment.
type PHPDiscoveryOptions struct {
	RuntimeRoot     string
	ConfiguredDirs  map[string]string
	SavedPorts      map[string]int
	GlobalVersionID string
	PrimaryPort     int
	ReservedPorts   map[int]bool
	RunningVersions map[string]bool
	Runner          CommandRunner
}

type semverTuple struct {
	major int
	minor int
	patch int
	valid bool
}

// IsSafePHPVersionID validates a PHP version identifier before using it in paths or config.
func IsSafePHPVersionID(id string) bool {
	trimmed := strings.TrimSpace(id)
	if trimmed != id || trimmed == "" {
		return false
	}
	return safePHPVersionIDPattern.MatchString(trimmed)
}

// CopyPortMap returns a shallow copy of a port map to prevent shared map mutation.
func CopyPortMap(src map[string]int) map[string]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]int, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// DiscoverPHPVersions scans standard and configured PHP directories, extracts versions,
// assigns stable isolated 127.0.0.1 FastCGI ports, and returns sorted versions plus merged port map.
func DiscoverPHPVersions(opts PHPDiscoveryOptions) ([]PHPVersionInfo, map[string]int) {
	seenPaths := make(map[string]bool)
	seenIDs := make(map[string]bool)
	discovered := make([]PHPVersionInfo, 0, 4)

	var currentTargetKey string
	var currentDir string
	if strings.TrimSpace(opts.RuntimeRoot) != "" {
		binPHPDir := filepath.Join(opts.RuntimeRoot, "bin", "php")
		currentDir = filepath.Join(binPHPDir, "current")
		if target := readJunctionOrSymlinkTarget(currentDir); target != "" {
			currentTargetKey = canonicalDirKey(target)
		}

		if entries, err := os.ReadDir(binPHPDir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() || strings.EqualFold(entry.Name(), "current") {
					continue
				}
				candidate := filepath.Join(binPHPDir, entry.Name())
				addDiscoveredCandidate(&discovered, seenPaths, seenIDs, candidate, entry.Name(), false, opts.Runner)
			}
		}

		// Backward-compatible legacy fallback if binaries live directly in runtime/bin/php or current.
		if hasPHPBinary(binPHPDir) {
			addDiscoveredCandidate(&discovered, seenPaths, seenIDs, binPHPDir, "", true, opts.Runner)
		}
		if hasPHPBinary(currentDir) {
			addDiscoveredCandidate(&discovered, seenPaths, seenIDs, currentDir, "", true, opts.Runner)
		}

		// Legacy single layout: runtime/php
		legacyPHPDir := filepath.Join(opts.RuntimeRoot, "php")
		if hasPHPBinary(legacyPHPDir) {
			addDiscoveredCandidate(&discovered, seenPaths, seenIDs, legacyPHPDir, "", true, opts.Runner)
		}

		// Multi-version directories directly under runtime/: runtime/php-8.1*, runtime/php-8.2*, etc.
		if entries, err := os.ReadDir(opts.RuntimeRoot); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() || !versionedPHPDirPattern.MatchString(entry.Name()) {
					continue
				}
				candidate := filepath.Join(opts.RuntimeRoot, entry.Name())
				addDiscoveredCandidate(&discovered, seenPaths, seenIDs, candidate, entry.Name(), false, opts.Runner)
			}
		}

		// Multi-version directories directly under runtime/bin/: runtime/bin/php-8.2*, etc.
		binDir := filepath.Join(opts.RuntimeRoot, "bin")
		if entries, err := os.ReadDir(binDir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() || !versionedPHPDirPattern.MatchString(entry.Name()) {
					continue
				}
				candidate := filepath.Join(binDir, entry.Name())
				addDiscoveredCandidate(&discovered, seenPaths, seenIDs, candidate, entry.Name(), false, opts.Runner)
			}
		}
	}

	if len(opts.ConfiguredDirs) > 0 {
		keys := make([]string, 0, len(opts.ConfiguredDirs))
		for k := range opts.ConfiguredDirs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			dir := strings.TrimSpace(opts.ConfiguredDirs[k])
			if dir == "" {
				continue
			}
			cleaned := filepath.Clean(dir)
			if !hasPHPBinary(cleaned) {
				continue
			}
			overrideID := ""
			if IsSafePHPVersionID(k) {
				overrideID = k
			}
			addDiscoveredCandidate(&discovered, seenPaths, seenIDs, cleaned, overrideID, false, opts.Runner)
		}
	}

	sortPHPVersionInfos(discovered)

	// Assign isolated FastCGI ports deterministically.
	used := make(map[int]bool, len(opts.ReservedPorts)+len(discovered))
	for p, taken := range opts.ReservedPorts {
		if taken && isValidTCPPort(p) {
			used[p] = true
		}
	}

	savedLower := make(map[string]int, len(opts.SavedPorts))
	for k, v := range opts.SavedPorts {
		savedLower[strings.ToLower(strings.TrimSpace(k))] = v
	}

	assigned := make([]bool, len(discovered))

	// Pass 1: Honor persisted ports (in deterministic sorted ID order).
	pass1Idx := make([]int, len(discovered))
	for i := range discovered {
		pass1Idx[i] = i
	}
	sort.Slice(pass1Idx, func(i, j int) bool {
		return strings.ToLower(discovered[pass1Idx[i]].ID) < strings.ToLower(discovered[pass1Idx[j]].ID)
	})
	for _, idx := range pass1Idx {
		id := discovered[idx].ID
		port, ok := opts.SavedPorts[id]
		if !ok {
			port, ok = savedLower[strings.ToLower(id)]
		}
		if ok && isValidTCPPort(port) && !used[port] {
			discovered[idx].Port = port
			used[port] = true
			assigned[idx] = true
		}
	}

	primaryPort := opts.PrimaryPort
	if !isValidTCPPort(primaryPort) {
		primaryPort = DefaultSinglePHPPort
	}

	// Pass 2: Single installed version or legacy unversioned runtime/php gets primaryPort (default 9000).
	if len(discovered) == 1 && !assigned[0] {
		if !used[primaryPort] {
			discovered[0].Port = primaryPort
			used[primaryPort] = true
			assigned[0] = true
		}
	} else {
		for i := range discovered {
			if !assigned[i] && discovered[i].Legacy && !used[primaryPort] {
				discovered[i].Port = primaryPort
				used[primaryPort] = true
				assigned[i] = true
				break
			}
		}
	}

	// Pass 3: Versioned installs get deterministic 9081/9082/9083/9084 (sorted ascending by semver then ID).
	ascIdx := make([]int, len(discovered))
	for i := range discovered {
		ascIdx[i] = i
	}
	sort.Slice(ascIdx, func(i, j int) bool {
		a, b := discovered[ascIdx[i]], discovered[ascIdx[j]]
		ta, tb := parseSemverTuple(a.Version), parseSemverTuple(b.Version)
		if ta.valid != tb.valid {
			return ta.valid
		}
		if cmp := compareSemverTuple(ta, tb); cmp != 0 {
			return cmp < 0
		}
		return strings.ToLower(a.ID) < strings.ToLower(b.ID)
	})
	for _, idx := range ascIdx {
		if assigned[idx] {
			continue
		}
		if candidate, ok := preferredPortForVersion(discovered[idx].Version); ok && !used[candidate] {
			discovered[idx].Port = candidate
			used[candidate] = true
			assigned[idx] = true
		}
	}

	// Pass 4: First free fallback port starting at 9100.
	nextFree := fallbackPortStart
	for _, idx := range ascIdx {
		if assigned[idx] {
			continue
		}
		for nextFree <= 65535 && used[nextFree] {
			nextFree++
		}
		if nextFree <= 65535 {
			discovered[idx].Port = nextFree
			used[nextFree] = true
			assigned[idx] = true
			nextFree++
		}
	}

	// Mark running versions.
	runningLower := make(map[string]bool, len(opts.RunningVersions))
	for k, v := range opts.RunningVersions {
		if v {
			runningLower[strings.ToLower(strings.TrimSpace(k))] = true
		}
	}
	for i := range discovered {
		if runningLower[strings.ToLower(discovered[i].ID)] {
			discovered[i].Running = true
		}
	}

	// Mark active global PHP version.
	globalIdx := -1
	wantedGlobal := strings.TrimSpace(opts.GlobalVersionID)
	if wantedGlobal != "" {
		for i := range discovered {
			if strings.EqualFold(discovered[i].ID, wantedGlobal) {
				globalIdx = i
				break
			}
		}
	}
	if globalIdx == -1 && currentTargetKey != "" {
		for i := range discovered {
			if canonicalDirKey(discovered[i].Dir) == currentTargetKey {
				globalIdx = i
				break
			}
		}
	}
	if globalIdx == -1 && len(discovered) > 0 {
		globalIdx = 0
	}
	if globalIdx >= 0 {
		discovered[globalIdx].IsGlobal = true
	}

	mergedPorts := make(map[string]int, len(opts.SavedPorts)+len(discovered))
	for k, v := range opts.SavedPorts {
		if isValidTCPPort(v) {
			mergedPorts[k] = v
		}
	}
	for _, v := range discovered {
		if isValidTCPPort(v.Port) {
			mergedPorts[v.ID] = v.Port
		}
	}

	return discovered, mergedPorts
}

// ResolvePHPVersion selects either the active global version (empty or "global") or a specific installed version.
func ResolvePHPVersion(versions []PHPVersionInfo, targetID string) (PHPVersionInfo, error) {
	if len(versions) == 0 {
		return PHPVersionInfo{}, errors.New("tidak ada runtime PHP yang terdeteksi")
	}

	trimmed := strings.TrimSpace(targetID)
	if trimmed == "" || strings.EqualFold(trimmed, PHPVersionGlobal) {
		for _, v := range versions {
			if v.IsGlobal {
				return v, nil
			}
		}
		return versions[0], nil
	}

	if !IsSafePHPVersionID(trimmed) {
		return PHPVersionInfo{}, fmt.Errorf("ID versi PHP %q tidak valid", targetID)
	}

	for _, v := range versions {
		if strings.EqualFold(v.ID, trimmed) {
			return v, nil
		}
	}
	return PHPVersionInfo{}, fmt.Errorf("versi PHP %q tidak ditemukan", targetID)
}

func addDiscoveredCandidate(
	out *[]PHPVersionInfo,
	seenPaths map[string]bool,
	seenIDs map[string]bool,
	dir string,
	overrideID string,
	legacy bool,
	runner CommandRunner,
) {
	if !hasPHPBinary(dir) {
		return
	}

	canon := canonicalDirKey(dir)
	if seenPaths[canon] {
		return
	}

	folderName := filepath.Base(filepath.Clean(dir))
	folderVer := extractVersionFromFolder(folderName)
	extractedVer := folderVer

	var id string
	var label string
	if overrideID != "" && IsSafePHPVersionID(overrideID) {
		id = overrideID
		if extractedVer == "" {
			extractedVer = extractVersionFromFolder(overrideID)
		}
	} else if folderVer != "" && IsSafePHPVersionID(folderName) {
		id = folderName
	} else {
		id = "default"
	}

	if extractedVer == "" {
		extractedVer = probePHPVersionFromBinary(dir, runner)
	}

	if extractedVer != "" {
		label = "PHP " + extractedVer
	} else {
		label = "PHP Default"
	}

	if seenIDs[strings.ToLower(id)] {
		if overrideID == "" && IsSafePHPVersionID(folderName) && !seenIDs[strings.ToLower(folderName)] {
			id = folderName
		} else {
			base := id
			for n := 2; ; n++ {
				cand := fmt.Sprintf("%s-%d", base, n)
				if !seenIDs[strings.ToLower(cand)] {
					id = cand
					break
				}
			}
		}
	}

	seenPaths[canon] = true
	seenIDs[strings.ToLower(id)] = true

	cleanedDir := filepath.Clean(dir)
	*out = append(*out, PHPVersionInfo{
		ID:         id,
		Version:    extractedVer,
		Label:      label,
		Dir:        cleanedDir,
		PHPExePath: filepath.Join(cleanedDir, "php.exe"),
		CGIExePath: filepath.Join(cleanedDir, "php-cgi.exe"),
		IniPath:    filepath.Join(cleanedDir, "php.ini"),
		ExtDir:     filepath.Join(cleanedDir, "ext"),
		Legacy:     legacy,
	})
}

func probePHPVersionFromBinary(dir string, runner CommandRunner) string {
	if runner == nil {
		return ""
	}
	bin := filepath.Join(dir, "php.exe")
	if !isRegularFile(bin) {
		bin = filepath.Join(dir, "php-cgi.exe")
		if !isRegularFile(bin) {
			return ""
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()

	out, err := runner(ctx, dir, bin, "-v")
	if err != nil && strings.TrimSpace(out) == "" {
		return ""
	}
	if m := cliPHPVersionPattern.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

func extractVersionFromFolder(name string) string {
	if m := folderVersionPattern.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

func preferredPortForVersion(ver string) (int, bool) {
	t := parseSemverTuple(ver)
	if !t.valid {
		return 0, false
	}
	if t.major >= 5 && t.major <= 9 && t.minor >= 0 && t.minor <= 9 {
		return 9000 + t.major*10 + t.minor, true
	}
	return 0, false
}

func sortPHPVersionInfos(items []PHPVersionInfo) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ta, tb := parseSemverTuple(a.Version), parseSemverTuple(b.Version)
		if ta.valid != tb.valid {
			return ta.valid
		}
		if a.Legacy != b.Legacy && !ta.valid && !tb.valid {
			return !a.Legacy
		}
		if cmp := compareSemverTuple(ta, tb); cmp != 0 {
			return cmp > 0
		}
		if a.Legacy != b.Legacy {
			return !a.Legacy
		}
		return strings.ToLower(a.ID) > strings.ToLower(b.ID)
	})
}

func parseSemverTuple(ver string) semverTuple {
	trimmed := strings.TrimSpace(ver)
	if trimmed == "" {
		return semverTuple{}
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semverTuple{}
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return semverTuple{}
	}
	patch := 0
	if len(parts) == 3 {
		var err3 error
		patch, err3 = strconv.Atoi(parts[2])
		if err3 != nil {
			return semverTuple{}
		}
	}
	return semverTuple{major: major, minor: minor, patch: patch, valid: true}
}

func compareSemverTuple(a, b semverTuple) int {
	if a.major != b.major {
		if a.major < b.major {
			return -1
		}
		return 1
	}
	if a.minor != b.minor {
		if a.minor < b.minor {
			return -1
		}
		return 1
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1
		}
		return 1
	}
	return 0
}

func hasPHPBinary(dir string) bool {
	return isRegularFile(filepath.Join(dir, "php-cgi.exe")) || isRegularFile(filepath.Join(dir, "php.exe"))
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isValidTCPPort(port int) bool {
	return port >= 1 && port <= 65535
}

func canonicalDirKey(dir string) string {
	cleaned := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = resolved
	} else if abs, absErr := filepath.Abs(cleaned); absErr == nil {
		cleaned = abs
	}
	return strings.ToLower(filepath.Clean(cleaned))
}

func readJunctionOrSymlinkTarget(linkPath string) string {
	raw, err := os.Readlink(linkPath)
	if err != nil {
		return ""
	}
	cleaned := strings.TrimPrefix(raw, `\??\`)
	cleaned = strings.TrimPrefix(cleaned, `\\?\`)
	cleaned = filepath.Clean(cleaned)
	info, err := os.Stat(cleaned)
	if err != nil || !info.IsDir() {
		return ""
	}
	return cleaned
}
