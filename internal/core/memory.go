//go:build windows

package core

import (
	"errors"
	"math"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32MemDLL               = windows.NewLazySystemDLL("kernel32.dll")
	procK32GetProcessMemoryInfo  = kernel32MemDLL.NewProc("K32GetProcessMemoryInfo")
	procK32EmptyWorkingSet       = kernel32MemDLL.NewProc("K32EmptyWorkingSet")
)

// ProcessSnapshotEntry menyimpan identitas ringkas proses dari snapshot Win32.
type ProcessSnapshotEntry struct {
	PID       int
	ParentPID int
	ExeName   string
}

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// GetProcessWorkingSetMB membaca WorkingSetSize proses via Win32 K32GetProcessMemoryInfo
// tanpa spawning subprocess. Mengembalikan 0 jika PID tidak valid atau proses sudah berhenti.
func GetProcessWorkingSetMB(pid int) float64 {
	if pid <= 0 {
		return 0
	}

	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer func() {
		_ = windows.CloseHandle(h)
	}()

	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	ret, _, _ := procK32GetProcessMemoryInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&pmc)),
		uintptr(pmc.CB),
	)
	if ret == 0 || pmc.WorkingSetSize == 0 {
		return 0
	}

	mb := float64(pmc.WorkingSetSize) / (1024 * 1024)
	return math.Round(mb*10) / 10
}

// SelectDescendantPIDsByName memilih rootPID beserta seluruh proses keturunan
// langsung maupun tidak langsung yang nama executable-nya cocok dengan allowedChildNames.
func SelectDescendantPIDsByName(entries []ProcessSnapshotEntry, rootPID int, allowedChildNames []string) []int {
	if rootPID <= 0 {
		return nil
	}

	allowed := make(map[string]struct{}, len(allowedChildNames))
	for _, name := range allowedChildNames {
		norm := strings.ToLower(strings.TrimSpace(name))
		if norm != "" {
			allowed[norm] = struct{}{}
		}
	}

	childrenByParent := make(map[int][]ProcessSnapshotEntry, len(entries))
	for _, entry := range entries {
		if entry.PID <= 0 {
			continue
		}
		childrenByParent[entry.ParentPID] = append(childrenByParent[entry.ParentPID], entry)
	}

	selected := make([]int, 0, 8)
	visited := make(map[int]struct{}, 8)
	queue := []int{rootPID}
	visited[rootPID] = struct{}{}

	for len(queue) > 0 {
		parentPID := queue[0]
		queue = queue[1:]
		selected = append(selected, parentPID)

		for _, child := range childrenByParent[parentPID] {
			if _, seen := visited[child.PID]; seen {
				continue
			}
			exe := strings.ToLower(strings.TrimSpace(child.ExeName))
			if _, ok := allowed[exe]; !ok {
				continue
			}
			visited[child.PID] = struct{}{}
			queue = append(queue, child.PID)
		}
	}

	return selected
}

// ExpandProcessTreePIDsByName mengembalikan daftar PID unik yang mencakup rootPIDs
// beserta seluruh proses keturunan yang nama executable-nya cocok dengan allowedChildNames
// (misalnya worker anak nginx.exe di Windows). Bila snapshot proses gagal dibaca,
// fungsi mengembalikan rootPIDs apa adanya agar telemetri tidak hilang.
func ExpandProcessTreePIDsByName(rootPIDs []int, allowedChildNames []string) []int {
	if len(rootPIDs) == 0 {
		return nil
	}
	entries, err := snapshotProcessTree()
	if err != nil || len(entries) == 0 {
		return rootPIDs
	}

	seen := make(map[int]struct{}, len(rootPIDs)+2)
	expanded := make([]int, 0, len(rootPIDs)+2)
	for _, rootPID := range rootPIDs {
		if rootPID <= 0 {
			continue
		}
		for _, pid := range SelectDescendantPIDsByName(entries, rootPID, allowedChildNames) {
			if pid <= 0 {
				continue
			}
			if _, dup := seen[pid]; dup {
				continue
			}
			seen[pid] = struct{}{}
			expanded = append(expanded, pid)
		}
	}
	if len(expanded) == 0 {
		return rootPIDs
	}
	return expanded
}

// TrimUIProcessTreeWorkingSet memangkas working set proses rootPID beserta seluruh
// keturunan WebView2 (msedgewebview2.exe) tanpa menyentuh proses server.
func TrimUIProcessTreeWorkingSet(rootPID int) int {
	if rootPID <= 0 {
		return 0
	}

	entries, err := snapshotProcessTree()
	if err != nil {
		return 0
	}

	targetPIDs := SelectDescendantPIDsByName(entries, rootPID, []string{"msedgewebview2.exe"})
	trimmed := 0
	for _, pid := range targetPIDs {
		if trimSingleProcessWorkingSet(pid) {
			trimmed++
		}
	}
	return trimmed
}

func snapshotProcessTree() ([]ProcessSnapshotEntry, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = windows.CloseHandle(snap)
	}()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return nil, nil
		}
		return nil, err
	}

	entries := make([]ProcessSnapshotEntry, 0, 128)
	for {
		entries = append(entries, ProcessSnapshotEntry{
			PID:       int(entry.ProcessID),
			ParentPID: int(entry.ParentProcessID),
			ExeName:   windows.UTF16ToString(entry.ExeFile[:]),
		})
		if err := windows.Process32Next(snap, &entry); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, err
		}
	}
	return entries, nil
}

func trimSingleProcessWorkingSet(pid int) bool {
	if pid <= 0 {
		return false
	}

	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() {
		_ = windows.CloseHandle(h)
	}()

	return emptyProcessWorkingSet(h)
}

func emptyProcessWorkingSet(h windows.Handle) bool {
	if procK32EmptyWorkingSet.Find() == nil {
		ret, _, _ := procK32EmptyWorkingSet.Call(uintptr(h))
		return ret != 0
	}
	return windows.SetProcessWorkingSetSizeEx(h, ^uintptr(0), ^uintptr(0), 0) == nil
}
