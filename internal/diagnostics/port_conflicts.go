package diagnostics

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var protectedSystemProcessNames = map[string]bool{
	"system":                            true,
	"system idle process":               true,
	"idle":                              true,
	"registry":                          true,
	"memory compression":                true,
	"secure system":                     true,
	"ntoskrnl.exe":                      true,
	"smss.exe":                          true,
	"csrss.exe":                         true,
	"wininit.exe":                       true,
	"services.exe":                      true,
	"lsass.exe":                         true,
	"lsaiso.exe":                        true,
	"winlogon.exe":                      true,
	"fontdrvhost.exe":                   true,
	"dwm.exe":                           true,
	"svchost.exe":                       true,
	"explorer.exe":                      true,
	"taskmgr.exe":                       true,
	"havenamp.exe":                      true,
	"reservasi sistem atau hyper-v/wsl": true,
}

var (
	httpPortCandidates  = []int{8080, 8081, 8888, 8000}
	httpsPortCandidates = []int{8443, 8444, 9443}
	mysqlPortCandidates = []int{3307, 3308, 3309}
)

// PortRange represents an inclusive TCP port range reserved by Windows (e.g., Hyper-V / WSL / WinNAT).
type PortRange struct {
	Start int
	End   int
}

// Contains reports whether port falls inside [Start, End].
func (r PortRange) Contains(port int) bool {
	return port >= r.Start && port <= r.End
}

// TCPListenerInfo captures an active local TCP listener and its owning process metadata.
type TCPListenerInfo struct {
	Port        int
	PID         int
	ProcessName string
	ExePath     string
}

// ServicePorts holds the active HavenAMP port configuration under inspection.
type ServicePorts struct {
	HTTP           int
	HTTPS          int
	MySQL          int
	PHPWorkerPorts []int
}

// PortPlan carries the resolved non-conflicting service ports for atomic config updates.
type PortPlan struct {
	HTTP    int
	HTTPS   int
	MySQL   int
	Changed bool
}

// PortConflictProcess describes an external process or reservation holding a managed HavenAMP port.
type PortConflictProcess struct {
	ServiceID      string `json:"serviceId"`
	ServiceName    string `json:"serviceName"`
	Port           int    `json:"port"`
	PID            int    `json:"pid"`
	ProcessName    string `json:"processName"`
	ExecutablePath string `json:"executablePath,omitempty"`
	CanTerminate   bool   `json:"canTerminate"`
	BlockedReason  string `json:"blockedReason,omitempty"`
	SuggestedPort  int    `json:"suggestedPort,omitempty"`
}

// PortCheckInput aggregates OS probe data for pure port conflict evaluation.
type PortCheckInput struct {
	Ports          ServicePorts
	ExcludedRanges []PortRange
	Listeners      map[int]TCPListenerInfo
	OwnedPIDs      map[int]bool
	SelfPID        int
	RuntimeRoot    string
	NetshErr       string
	ListenerErr    string
}

// PortEvaluation pairs the diagnostic CheckItem with a deterministic PortPlan.
type PortEvaluation struct {
	Item CheckItem
	Plan PortPlan
}

// ParseNetshExcludedPortRanges extracts numeric [start, end] port ranges from
// `netsh interface ipv4 show excludedportrange protocol=tcp` output regardless of Windows locale.
func ParseNetshExcludedPortRanges(output string) []PortRange {
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	pastSeparator := false
	ranges := make([]PortRange, 0)
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if !pastSeparator {
			if isDashSeparatorLine(trimmed) {
				pastSeparator = true
			}
			continue
		}
		if trimmed == "" {
			continue
		}

		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		startPort, errStart := strconv.Atoi(fields[0])
		endPort, errEnd := strconv.Atoi(fields[1])
		if errStart != nil || errEnd != nil {
			continue
		}
		if startPort < 1 || endPort > 65535 || startPort > endPort {
			continue
		}
		ranges = append(ranges, PortRange{Start: startPort, End: endPort})
	}
	return ranges
}

func isDashSeparatorLine(trimmed string) bool {
	if len(trimmed) < 6 {
		return false
	}
	dashCount := 0
	for _, r := range trimmed {
		switch r {
		case '-':
			dashCount++
		case ' ', '\t':
		default:
			return false
		}
	}
	return dashCount >= 6
}

// EvaluatePortConflicts checks HavenAMP service ports against Windows excluded ranges and active listeners,
// ignoring processes owned by HavenAMP itself, and deterministically picks safe replacement ports.
func EvaluatePortConflicts(in PortCheckInput, canBind func(port int) bool) PortEvaluation {
	ports := normalizeServicePorts(in.Ports)
	plan := PortPlan{
		HTTP:  ports.HTTP,
		HTTPS: ports.HTTPS,
		MySQL: ports.MySQL,
	}

	item := CheckItem{
		ID:            CheckIDPortConflicts,
		Title:         "Konflik Port & Hyper-V/WSL",
		Details:       []string{},
		RequiresAdmin: false,
	}

	reserved := make(map[int]bool, 4+len(ports.PHPWorkerPorts))
	for _, phpPort := range ports.PHPWorkerPorts {
		if phpPort >= 1 && phpPort <= 65535 {
			reserved[phpPort] = true
		}
	}

	type serviceSpec struct {
		id         string
		name       string
		current    int
		candidates []int
		fallback   int
		applyPlan  func(p int)
	}

	specs := []serviceSpec{
		{
			id:         "nginx",
			name:       "HTTP",
			current:    ports.HTTP,
			candidates: httpPortCandidates,
			fallback:   8090,
			applyPlan:  func(p int) { plan.HTTP = p },
		},
		{
			id:         "nginx-https",
			name:       "HTTPS",
			current:    ports.HTTPS,
			candidates: httpsPortCandidates,
			fallback:   8450,
			applyPlan:  func(p int) { plan.HTTPS = p },
		},
		{
			id:         "mysql",
			name:       "MySQL",
			current:    ports.MySQL,
			candidates: mysqlPortCandidates,
			fallback:   3311,
			applyPlan:  func(p int) { plan.MySQL = p },
		},
	}

	isExcluded := func(port int) bool {
		for _, r := range in.ExcludedRanges {
			if r.Contains(port) {
				return true
			}
		}
		return false
	}

	externalListener := func(port int) (TCPListenerInfo, bool) {
		if in.Listeners == nil {
			return TCPListenerInfo{}, false
		}
		l, ok := in.Listeners[port]
		if !ok {
			return TCPListenerInfo{}, false
		}
		if isOwnedListener(l, in.OwnedPIDs, in.RuntimeRoot) {
			return TCPListenerInfo{}, false
		}
		return l, true
	}

	isCandidateFree := func(port int) bool {
		if port < 1 || port > 65535 || reserved[port] || isExcluded(port) {
			return false
		}
		if _, busy := externalListener(port); busy {
			return false
		}
		if canBind != nil && !canBind(port) {
			return false
		}
		return true
	}

	hasConflict := false
	allResolved := true
	firstSuggested := 0

	for _, spec := range specs {
		excluded := isExcluded(spec.current)
		listener, occupied := externalListener(spec.current)
		duplicateInternal := reserved[spec.current]

		if !excluded && !occupied && !duplicateInternal {
			reserved[spec.current] = true
			item.Details = append(item.Details, fmt.Sprintf("Port %s %d tersedia", spec.name, spec.current))
			continue
		}

		hasConflict = true
		replacement := pickSafeCandidate(spec.candidates, spec.fallback, isCandidateFree)
		if replacement > 0 {
			reserved[replacement] = true
			spec.applyPlan(replacement)
			plan.Changed = true
			if firstSuggested == 0 {
				firstSuggested = replacement
			}
		} else {
			allResolved = false
		}

		switch {
		case occupied:
			proc := strings.TrimSpace(listener.ProcessName)
			if proc == "" {
				proc = "proses lain"
			}
			canTerm, blockedReason := EvaluateConflictTermination(listener.PID, proc, listener.ExePath, in.SelfPID)
			item.Conflicts = append(item.Conflicts, PortConflictProcess{
				ServiceID:      spec.id,
				ServiceName:    spec.name,
				Port:           spec.current,
				PID:            listener.PID,
				ProcessName:    proc,
				ExecutablePath: strings.TrimSpace(listener.ExePath),
				CanTerminate:   canTerm,
				BlockedReason:  blockedReason,
				SuggestedPort:  replacement,
			})
			msg := fmt.Sprintf("Port %s %d dipakai oleh %s (PID %d)", spec.name, spec.current, proc, listener.PID)
			if replacement > 0 {
				msg += fmt.Sprintf("; saran port aman: %d", replacement)
			}
			item.Details = append(item.Details, msg)
		case excluded:
			msg := fmt.Sprintf("Port %s %d masuk rentang reservasi sistem/Hyper-V/WSL", spec.name, spec.current)
			if replacement > 0 {
				msg += fmt.Sprintf("; saran port aman: %d", replacement)
			}
			item.Details = append(item.Details, msg)
		default:
			msg := fmt.Sprintf("Port %s %d bentrok dengan alokasi port internal", spec.name, spec.current)
			if replacement > 0 {
				msg += fmt.Sprintf("; saran port aman: %d", replacement)
			}
			item.Details = append(item.Details, msg)
		}
	}

	if in.NetshErr != "" {
		item.Details = append(item.Details, fmt.Sprintf("Peringatan netsh excludedportrange: %s", in.NetshErr))
	}
	if in.ListenerErr != "" {
		item.Details = append(item.Details, fmt.Sprintf("Peringatan tabel TCP: %s", in.ListenerErr))
	}

	if hasConflict {
		item.Status = StatusCritical
		item.Summary = "Terdeteksi konflik port layanan atau reservasi Hyper-V/WSL"
		item.SuggestedPort = firstSuggested
		if allResolved && plan.Changed {
			item.CanSelfHeal = true
			item.SuggestedAction = fmt.Sprintf("Pindahkan konfigurasi port HavenAMP ke port aman (%d/%d/%d) tanpa menghentikan aplikasi lain", plan.HTTP, plan.HTTPS, plan.MySQL)
		} else {
			item.CanSelfHeal = false
			item.SuggestedAction = "Ubah port layanan secara manual di halaman Pengaturan"
		}
		return PortEvaluation{Item: item, Plan: plan}
	}

	if in.NetshErr != "" || in.ListenerErr != "" {
		item.Status = StatusWarning
		item.Summary = "Pemeriksaan port selesai dengan peringatan sistem"
		item.CanSelfHeal = false
		return PortEvaluation{Item: item, Plan: plan}
	}

	item.Status = StatusHealthy
	item.Summary = fmt.Sprintf("Port HTTP %d, HTTPS %d, dan MySQL %d bebas bentrok", ports.HTTP, ports.HTTPS, ports.MySQL)
	item.CanSelfHeal = false
	return PortEvaluation{Item: item, Plan: plan}
}

func normalizeServicePorts(in ServicePorts) ServicePorts {
	out := in
	if out.HTTP <= 0 {
		out.HTTP = 80
	}
	if out.HTTPS <= 0 {
		out.HTTPS = 443
	}
	if out.MySQL <= 0 {
		out.MySQL = 3306
	}
	return out
}

func pickSafeCandidate(candidates []int, fallbackStart int, isFree func(int) bool) int {
	for _, port := range candidates {
		if isFree(port) {
			return port
		}
	}
	for port := fallbackStart; port <= 65535; port++ {
		if isFree(port) {
			return port
		}
	}
	return 0
}

func isOwnedListener(l TCPListenerInfo, ownedPIDs map[int]bool, runtimeRoot string) bool {
	if l.PID > 0 && ownedPIDs[l.PID] {
		return true
	}
	return isPathWithinDir(l.ExePath, runtimeRoot)
}

func isPathWithinDir(targetPath, baseDir string) bool {
	trimmedTarget := strings.TrimSpace(targetPath)
	trimmedBase := strings.TrimSpace(baseDir)
	if trimmedTarget == "" || trimmedBase == "" {
		return false
	}

	cleanTarget := normalizeDiagPath(trimmedTarget)
	cleanBase := normalizeDiagPath(trimmedBase)
	if cleanTarget == "" || cleanBase == "" {
		return false
	}

	lowerTarget := strings.ToLower(cleanTarget)
	lowerBase := strings.ToLower(strings.TrimRight(cleanBase, `\/`))
	if lowerTarget == lowerBase {
		return false
	}
	return strings.HasPrefix(lowerTarget, lowerBase+string(filepath.Separator)) ||
		strings.HasPrefix(lowerTarget, lowerBase+`/`) ||
		strings.HasPrefix(lowerTarget, lowerBase+`\`)
}

func normalizeDiagPath(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if strings.HasPrefix(cleaned, `\\?\`) {
		rest := cleaned[len(`\\?\`):]
		if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
			cleaned = `\\` + rest[4:]
		} else {
			cleaned = rest
		}
	}
	return filepath.Clean(cleaned)
}

// IsProtectedSystemProcess reports whether pid or processName identifies a critical Windows
// system process or HavenAMP itself, blocking forced termination.
func IsProtectedSystemProcess(pid int, processName string, selfPID int) bool {
	if pid <= 4 {
		return true
	}
	if selfPID > 0 && pid == selfPID {
		return true
	}

	name := strings.ToLower(strings.TrimSpace(processName))
	if name == "" {
		return false
	}
	if protectedSystemProcessNames[name] {
		return true
	}
	if strings.ContainsAny(name, `/\`) {
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(name, `\`, `/`)))
		if protectedSystemProcessNames[base] {
			return true
		}
	}
	return false
}

// EvaluateConflictTermination determines whether an external port holder can be safely stopped from the UI.
func EvaluateConflictTermination(pid int, processName string, exePath string, selfPID int) (bool, string) {
	if pid <= 0 {
		return false, "Reservasi sistem atau PID tidak diketahui"
	}
	if selfPID > 0 && pid == selfPID {
		return false, "Proses HavenAMP sendiri"
	}
	if IsProtectedSystemProcess(pid, processName, selfPID) || isWindowsSystemExePath(exePath) {
		return false, "Proses sistem terlindungi"
	}
	return true, ""
}

func isWindowsSystemExePath(exePath string) bool {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return false
	}
	cleanExe := normalizeDiagPath(trimmed)
	if protectedSystemProcessNames[strings.ToLower(filepath.Base(cleanExe))] {
		return true
	}
	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	cleanSysRoot := strings.ToLower(strings.TrimRight(filepath.Clean(sysRoot), `\/`)) + `\`
	return strings.HasPrefix(strings.ToLower(cleanExe), cleanSysRoot)
}
