//go:build windows

package drivers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"havenamp/internal/core"
)

const (
	LogcatMaxEntries          = 200
	LogcatMaxBytes            = 32 * 1024
	LogcatMaxLineBytes        = 1024
	LogcatScannerMaxTokenBytes = 64 * 1024
	LogcatTailLines           = 50

	LogcatFilterAll   = "all"
	LogcatFilterWarn  = "warn"
	LogcatFilterError = "error"
)

// ErrAppNotRunning indicates the target Android application has no active PID on the device.
var ErrAppNotRunning = errors.New("application process is not running on target device")

var (
	pidofUnknownOptionSubstrings = []string{
		"invalid option",
		"unknown option",
		"usage: pidof",
		"bad option",
	}
	psUnknownOptionSubstrings = []string{
		"invalid option",
		"unknown option",
		"bad option",
		"bad pid",
		"usage: ps",
	}
	adbTransportErrorSubstrings = []string{
		"device offline",
		"unauthorized",
		"device not found",
		"no devices/emulators found",
		"no devices found",
		"cannot connect to daemon",
		"daemon still not running",
		"more than one",
		"error: closed",
		"protocol fault",
		"adb.exe: error:",
		"adb: error:",
	}
	reADBDeviceNotFound = regexp.MustCompile(`(?i)\bdevice\s+['"][^'"]+['"]\s+not\s+found\b`)
)

func isADBTransportError(s string) bool {
	if s == "" {
		return false
	}
	return containsAnySubstr(s, adbTransportErrorSubstrings) || reADBDeviceNotFound.MatchString(s)
}

func isPidofUnavailable(rawOut string, err error) bool {
	var exitErr *exec.ExitError
	if err != nil && errors.As(err, &exitErr) && exitErr.ExitCode() == 127 {
		return true
	}
	lower := strings.ToLower(rawOut)
	if strings.Contains(lower, "pidof") &&
		(strings.Contains(lower, "not found") ||
			strings.Contains(lower, "inaccessible") ||
			strings.Contains(lower, "no such file")) {
		return true
	}
	return false
}

// ParsePSOutputForApp parses `ps -A` or `ps` output and returns the PID whose NAME column matches appID exactly.
// Auxiliary processes such as appID:remote or appID:push are ignored so the main app process is selected.
func ParsePSOutputForApp(raw, appID string) (int, bool) {
	validAppID, err := ValidateApplicationID(appID)
	if err != nil {
		return 0, false
	}
	stripped := stripADBDaemonLines(raw)
	for _, rawLine := range strings.Split(stripped, "\n") {
		fields := strings.Fields(rawLine)
		if len(fields) < 2 {
			continue
		}
		if fields[len(fields)-1] != validAppID {
			continue
		}
		// Standard Android ps columns: USER PID ... NAME (fields[1]), or compact PID NAME (fields[0]).
		for _, candidate := range []string{fields[1], fields[0]} {
			if isASCIIDigits(candidate) {
				if pid, convErr := strconv.Atoi(candidate); convErr == nil && pid > 0 {
					return pid, true
				}
			}
		}
	}
	return 0, false
}

func resolveAppPIDViaPS(ctx context.Context, runner AndroidRunner, adbPath, serial, appID string) (int, error) {
	out, err := runner.Run(ctx, adbPath, "-s", serial, "shell", "ps", "-A")
	if !isCanceledErr(ctx, err) &&
		!isADBTransportError(out) &&
		(err == nil || !isADBTransportError(err.Error())) &&
		(err != nil || containsAnySubstr(out, psUnknownOptionSubstrings) || strings.TrimSpace(stripADBDaemonLines(out)) == "") {
		out, err = runner.Run(ctx, adbPath, "-s", serial, "shell", "ps")
	}

	rawTrimmed := strings.TrimSpace(out)
	if err != nil {
		var execErr *exec.Error
		if isCanceledErr(ctx, err) ||
			errors.As(err, &execErr) ||
			isADBTransportError(rawTrimmed) ||
			isADBTransportError(err.Error()) {
			return 0, wrapADBErr("adb ps "+appID, rawTrimmed, err)
		}
		return 0, wrapADBErr("adb ps "+appID, rawTrimmed, err)
	}
	if isADBTransportError(rawTrimmed) {
		return 0, fmt.Errorf("adb ps %s failed: %s", appID, rawTrimmed)
	}
	if pid, ok := ParsePSOutputForApp(out, appID); ok {
		return pid, nil
	}
	return 0, ErrAppNotRunning
}

// LogcatEntry represents a single parsed and sanitized Android logcat line.
type LogcatEntry struct {
	Seq       uint64 `json:"seq"`
	Timestamp string `json:"timestamp,omitempty"`
	Level     string `json:"level"` // "V" | "D" | "I" | "W" | "E" | "F" | "?"
	Tag       string `json:"tag,omitempty"`
	Message   string `json:"message"`
}

// LogcatBufferSnapshot summarizes a filtered read from BoundedLogcatBuffer.
type LogcatBufferSnapshot struct {
	Entries       []LogcatEntry
	TotalBuffered int
	DroppedCount  uint64
	LevelFilter   string
}

// LogcatStream abstracts a running `adb logcat` subprocess stream for testability.
type LogcatStream interface {
	ReadCloser() io.ReadCloser
	Close() error
	Wait() error
}

// NormalizeLogcatFilter trims, lowercases, and allowlists logcat level filters.
func NormalizeLogcatFilter(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", LogcatFilterAll:
		return LogcatFilterAll, nil
	case LogcatFilterWarn:
		return LogcatFilterWarn, nil
	case LogcatFilterError:
		return LogcatFilterError, nil
	default:
		return "", fmt.Errorf("invalid logcat filter %q: must be all, warn, or error", raw)
	}
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ParsePIDOutput returns the first positive decimal ASCII integer found in whitespace-separated output.
func ParsePIDOutput(raw string) (int, bool) {
	for _, field := range strings.Fields(raw) {
		if !isASCIIDigits(field) {
			continue
		}
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 0 {
			continue
		}
		return pid, true
	}
	return 0, false
}

func validateADBPath(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("adb path contains invalid control characters")
	}
	trimmedADB := strings.TrimSpace(raw)
	if !isSafePathInput(trimmedADB) {
		return "", errors.New("invalid adb path")
	}
	return trimmedADB, nil
}

func stripADBDaemonLines(raw string) string {
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	kept := lines[:0]
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "* daemon ") {
			continue
		}
		if trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "\n")
}

// ResolveAppPID resolves the active PID of appID on serial via `adb shell pidof`.
func ResolveAppPID(ctx context.Context, runner AndroidRunner, adbPath, serial, appID string) (int, error) {
	trimmedADB, err := validateADBPath(adbPath)
	if err != nil {
		return 0, err
	}
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return 0, err
	}
	validAppID, err := ValidateApplicationID(appID)
	if err != nil {
		return 0, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if runner == nil {
		runner = defaultAndroidRunner{}
	}

	out, err := runner.Run(ctx, trimmedADB, "-s", validSerial, "shell", "pidof", "-s", validAppID)
	if !isCanceledErr(ctx, err) && containsAnySubstr(out, pidofUnknownOptionSubstrings) {
		out, err = runner.Run(ctx, trimmedADB, "-s", validSerial, "shell", "pidof", validAppID)
	}

	rawTrimmed := strings.TrimSpace(out)
	strippedOut := stripADBDaemonLines(out)

	if !isCanceledErr(ctx, err) &&
		!isADBTransportError(rawTrimmed) &&
		(err == nil || !isADBTransportError(err.Error())) &&
		isPidofUnavailable(rawTrimmed, err) {
		return resolveAppPIDViaPS(ctx, runner, trimmedADB, validSerial, validAppID)
	}

	if err != nil {
		var execErr *exec.Error
		var exitErr *exec.ExitError
		if isCanceledErr(ctx, err) ||
			errors.As(err, &execErr) ||
			isADBTransportError(rawTrimmed) ||
			isADBTransportError(err.Error()) {
			return 0, wrapADBErr("adb pidof "+validAppID, rawTrimmed, err)
		}
		// Android toybox/toolbox pidof exits with status 1 and empty output when no matching process exists.
		if strippedOut == "" && errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return 0, ErrAppNotRunning
		}
		return 0, wrapADBErr("adb pidof "+validAppID, rawTrimmed, err)
	}

	if isADBTransportError(rawTrimmed) {
		return 0, fmt.Errorf("adb pidof %s failed: %s", validAppID, rawTrimmed)
	}
	if strippedOut == "" {
		return 0, ErrAppNotRunning
	}
	pid, ok := ParsePIDOutput(strippedOut)
	if !ok {
		return 0, fmt.Errorf("adb pidof %s returned invalid PID output: %s", validAppID, strippedOut)
	}
	return pid, nil
}

// ResolveAppPID resolves the running PID for appID on serial using the manager's configured runner.
func (m *AndroidManager) ResolveAppPID(ctx context.Context, tools MobileToolStatus, serial, appID string) (int, error) {
	if err := requireADB(tools); err != nil {
		return 0, err
	}
	return ResolveAppPID(ctx, m.runner(), tools.ADBPath, serial, appID)
}

func isCanceledErr(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func sanitizeLogcatText(s string) string {
	needsSanitize := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b < 0x20 && b != '\t') || b == 0x7f {
			needsSanitize = true
			break
		}
	}
	if !needsSanitize {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "..."
	if maxBytes <= len(ellipsis) {
		end := 0
		for i := range s {
			if i > maxBytes {
				break
			}
			end = i
		}
		return s[:end]
	}
	limit := maxBytes - len(ellipsis)
	end := 0
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > limit {
			break
		}
		i += size
		end = i
	}
	return s[:end] + ellipsis
}

func normalizeLogcatLevel(raw string) string {
	if len(raw) != 1 {
		return "?"
	}
	switch raw[0] {
	case 'V', 'v':
		return "V"
	case 'D', 'd':
		return "D"
	case 'I', 'i':
		return "I"
	case 'W', 'w':
		return "W"
	case 'E', 'e':
		return "E"
	case 'F', 'f':
		return "F"
	default:
		return "?"
	}
}

func nextToken(s string) (token string, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	idx := strings.IndexAny(s, " \t")
	if idx < 0 {
		return s, "", true
	}
	return s[:idx], s[idx:], true
}

func isThreadtimeDate(s string) bool {
	return len(s) == 5 && s[2] == '-' && isASCIIDigits(s[:2]) && isASCIIDigits(s[3:])
}

func isThreadtimeTime(s string) bool {
	if len(s) < 8 || s[2] != ':' || s[5] != ':' {
		return false
	}
	if !isASCIIDigits(s[:2]) || !isASCIIDigits(s[3:5]) || !isASCIIDigits(s[6:8]) {
		return false
	}
	if len(s) == 8 {
		return true
	}
	return s[8] == '.' && len(s) > 9 && isASCIIDigits(s[9:])
}

func entryTextBytes(e LogcatEntry) int {
	return len(e.Timestamp) + len(e.Level) + len(e.Tag) + len(e.Message)
}

func clampLogcatEntry(e LogcatEntry, maxLineBytes int) LogcatEntry {
	if maxLineBytes <= 0 {
		return LogcatEntry{Level: "?"}
	}
	e.Level = normalizeLogcatLevel(e.Level)
	if len(e.Message) > maxLineBytes {
		e.Message = truncateUTF8Bytes(e.Message, maxLineBytes)
	}
	if entryTextBytes(e) > maxLineBytes {
		if rem := maxLineBytes - len(e.Timestamp) - len(e.Level) - len(e.Tag); rem >= 0 {
			e.Message = truncateUTF8Bytes(e.Message, rem)
		} else {
			e.Message = ""
			if tagBudget := maxLineBytes - len(e.Timestamp) - len(e.Level); tagBudget >= 0 {
				e.Tag = truncateUTF8Bytes(e.Tag, tagBudget)
			} else {
				e.Tag = ""
				if tsBudget := maxLineBytes - len(e.Level); tsBudget >= 0 {
					e.Timestamp = truncateUTF8Bytes(e.Timestamp, tsBudget)
				} else {
					e.Timestamp = ""
				}
			}
		}
	}
	e.Timestamp = strings.Clone(e.Timestamp)
	e.Tag = strings.Clone(e.Tag)
	e.Message = strings.Clone(e.Message)
	return e
}

func parseLogcatLineWithLimit(raw string, maxLineBytes int) LogcatEntry {
	cleaned := sanitizeLogcatText(strings.TrimRight(raw, "\r\n"))
	if cleaned == "" || strings.HasPrefix(cleaned, "---------") {
		return clampLogcatEntry(LogcatEntry{
			Level:   "?",
			Message: cleaned,
		}, maxLineBytes)
	}

	dateTok, rem, ok := nextToken(cleaned)
	if !ok || !isThreadtimeDate(dateTok) {
		return clampLogcatEntry(LogcatEntry{Level: "?", Message: cleaned}, maxLineBytes)
	}
	timeTok, rem, ok := nextToken(rem)
	if !ok || !isThreadtimeTime(timeTok) {
		return clampLogcatEntry(LogcatEntry{Level: "?", Message: cleaned}, maxLineBytes)
	}
	pidTok, rem, ok := nextToken(rem)
	if !ok || !isASCIIDigits(pidTok) {
		return clampLogcatEntry(LogcatEntry{Level: "?", Message: cleaned}, maxLineBytes)
	}
	tidTok, rem, ok := nextToken(rem)
	if !ok || !isASCIIDigits(tidTok) {
		return clampLogcatEntry(LogcatEntry{Level: "?", Message: cleaned}, maxLineBytes)
	}
	levelTok, rem, ok := nextToken(rem)
	if !ok || len(levelTok) != 1 {
		return clampLogcatEntry(LogcatEntry{Level: "?", Message: cleaned}, maxLineBytes)
	}

	body := strings.TrimLeft(rem, " \t")
	var tag, msg string
	if colonIdx := strings.IndexByte(body, ':'); colonIdx >= 0 {
		tag = strings.TrimSpace(body[:colonIdx])
		msg = strings.TrimPrefix(body[colonIdx+1:], " ")
	} else if sepIdx := strings.IndexAny(body, " \t"); sepIdx >= 0 {
		tag = body[:sepIdx]
		msg = strings.TrimLeft(body[sepIdx:], " \t")
	} else {
		tag = strings.TrimSpace(body)
	}

	return clampLogcatEntry(LogcatEntry{
		Timestamp: dateTok + " " + timeTok,
		Level:     normalizeLogcatLevel(levelTok),
		Tag:       tag,
		Message:   msg,
	}, maxLineBytes)
}

// ParseLogcatLine parses an `adb logcat -v threadtime` line with safe control-char stripping and UTF-8 truncation.
func ParseLogcatLine(raw string) LogcatEntry {
	return parseLogcatLineWithLimit(raw, LogcatMaxLineBytes)
}

// BoundedLogcatBuffer is a thread-safe fixed-capacity ring buffer bounded by entry count and byte size.
type BoundedLogcatBuffer struct {
	mu           sync.Mutex
	entries      []LogcatEntry
	maxEntries   int
	maxBytes     int
	head         int
	count        int
	totalBytes   int
	nextSeq      uint64
	droppedCount uint64
}

// NewBoundedLogcatBuffer allocates a fixed-capacity ring buffer using default caps when bounds are <= 0.
func NewBoundedLogcatBuffer(maxEntries, maxBytes int) *BoundedLogcatBuffer {
	if maxEntries <= 0 {
		maxEntries = LogcatMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = LogcatMaxBytes
	}
	return &BoundedLogcatBuffer{
		entries:    make([]LogcatEntry, maxEntries),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
}

func (b *BoundedLogcatBuffer) lineLimit() int {
	if b.maxBytes < LogcatMaxLineBytes {
		return b.maxBytes
	}
	return LogcatMaxLineBytes
}

func (b *BoundedLogcatBuffer) appendPrepared(entry LogcatEntry) uint64 {
	entryBytes := entryTextBytes(entry)

	b.mu.Lock()
	defer b.mu.Unlock()

	for b.count > 0 && (b.count >= b.maxEntries || b.totalBytes+entryBytes > b.maxBytes) {
		oldest := b.entries[b.head]
		b.totalBytes -= entryTextBytes(oldest)
		b.entries[b.head] = LogcatEntry{}
		b.head = (b.head + 1) % b.maxEntries
		b.count--
		b.droppedCount++
	}

	b.nextSeq++
	entry.Seq = b.nextSeq
	tail := (b.head + b.count) % b.maxEntries
	b.entries[tail] = entry
	b.count++
	b.totalBytes += entryBytes
	return entry.Seq
}

// Append sanitizes, clamps, assigns a monotonic Seq, and appends entry, evicting oldest entries as needed.
func (b *BoundedLogcatBuffer) Append(entry LogcatEntry) uint64 {
	entry.Timestamp = sanitizeLogcatText(entry.Timestamp)
	entry.Tag = sanitizeLogcatText(entry.Tag)
	entry.Message = sanitizeLogcatText(entry.Message)
	entry = clampLogcatEntry(entry, b.lineLimit())
	return b.appendPrepared(entry)
}

// AppendLine parses, sanitizes, clamps once, assigns a monotonic Seq, and appends a raw logcat line.
func (b *BoundedLogcatBuffer) AppendLine(raw string) uint64 {
	return b.appendPrepared(parseLogcatLineWithLimit(raw, b.lineLimit()))
}

// Clear empties buffered entries and resets drop counters while keeping Seq monotonic.
func (b *BoundedLogcatBuffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()

	for i := 0; i < b.count; i++ {
		idx := (b.head + i) % b.maxEntries
		b.entries[idx] = LogcatEntry{}
	}
	b.head = 0
	b.count = 0
	b.totalBytes = 0
	b.droppedCount = 0
}

func matchesLogcatFilter(level, normalizedFilter string) bool {
	switch normalizedFilter {
	case LogcatFilterWarn:
		return level == "W" || level == "E" || level == "F"
	case LogcatFilterError:
		return level == "E" || level == "F"
	default:
		return true
	}
}

// Snapshot returns buffered entries matching levelFilter along with total buffer count and drop count.
func (b *BoundedLogcatBuffer) Snapshot(levelFilter string) (LogcatBufferSnapshot, error) {
	norm, err := NormalizeLogcatFilter(levelFilter)
	if err != nil {
		return LogcatBufferSnapshot{Entries: []LogcatEntry{}}, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	snap := LogcatBufferSnapshot{
		Entries:       []LogcatEntry{},
		TotalBuffered: b.count,
		DroppedCount:  b.droppedCount,
		LevelFilter:   norm,
	}
	if b.count == 0 {
		return snap, nil
	}
	out := make([]LogcatEntry, 0, b.count)
	for i := 0; i < b.count; i++ {
		e := b.entries[(b.head+i)%b.maxEntries]
		if matchesLogcatFilter(e.Level, norm) {
			out = append(out, e)
		}
	}
	snap.Entries = out
	return snap, nil
}

type adbLogcatStream struct {
	proc      *core.JobProcess
	stdout    io.ReadCloser
	stderr    *core.RingBuffer
	closeOnce sync.Once
	closeErr  error
	waitOnce  sync.Once
	waitErr   error
}

func (s *adbLogcatStream) ReadCloser() io.ReadCloser {
	return s.stdout
}

func (s *adbLogcatStream) Close() error {
	s.closeOnce.Do(func() {
		var procErr, pipeErr error
		if s.proc != nil {
			procErr = s.proc.Close()
		}
		if s.stdout != nil {
			pipeErr = s.stdout.Close()
		}
		s.closeErr = errors.Join(procErr, pipeErr)
	})
	return s.closeErr
}

func (s *adbLogcatStream) Wait() error {
	s.waitOnce.Do(func() {
		if s.proc != nil {
			err := s.proc.Wait()
			if err != nil && s.stderr != nil {
				if msg := strings.TrimSpace(s.stderr.String()); msg != "" {
					err = fmt.Errorf("%s: %w", msg, err)
				}
			}
			s.waitErr = err
			_ = s.proc.Close()
		}
	})
	return s.waitErr
}

// StartADBLogcatStream launches `adb logcat -v threadtime -T 50 --pid=<pid>` bound to a KillOnClose Job Object.
func StartADBLogcatStream(ctx context.Context, adbPath, serial string, pid int) (LogcatStream, error) {
	trimmedADB, err := validateADBPath(adbPath)
	if err != nil {
		return nil, err
	}
	validSerial, err := ValidateADBSerial(serial)
	if err != nil {
		return nil, err
	}
	if pid <= 0 {
		return nil, fmt.Errorf("invalid PID %d: must be positive", pid)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("adb logcat canceled before start: %w", err)
	}

	stderr := core.NewRingBuffer(mobileBuildTailBufferBytes)
	proc, err := core.StartCommandInJob(ctx, core.JobProcessSpec{
		Binary: trimmedADB,
		Args: []string{
			"-s", validSerial,
			"logcat",
			"-v", "threadtime",
			"-T", strconv.Itoa(LogcatTailLines),
			fmt.Sprintf("--pid=%d", pid),
		},
		StdoutPipe: true,
		Stderr:     stderr,
	})
	if err != nil {
		return nil, fmt.Errorf("start adb logcat: %w", err)
	}

	return &adbLogcatStream{
		proc:   proc,
		stdout: proc.StdoutPipe(),
		stderr: stderr,
	}, nil
}
