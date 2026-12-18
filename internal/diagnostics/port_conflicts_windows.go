//go:build windows

package diagnostics

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"havenamp/internal/core"
)

const createNoWindowFlag uint32 = 0x08000000

// ProbePortConflictsWindows gathers Hyper-V/WSL excluded port ranges and active TCP listeners read-only.
func ProbePortConflictsWindows(
	ctx context.Context,
	ports ServicePorts,
	ownedPIDs map[int]bool,
	runtimeRoot string,
) PortCheckInput {
	normalized := normalizeServicePorts(ports)

	selfPID := os.Getpid()
	expandedOwn := core.ExpandOwnPIDsWithChildren(ownedPIDs)
	if selfPID > 0 {
		expandedOwn[selfPID] = true
	}

	in := PortCheckInput{
		Ports:       normalized,
		Listeners:   make(map[int]TCPListenerInfo),
		OwnedPIDs:   expandedOwn,
		SelfPID:     selfPID,
		RuntimeRoot: runtimeRoot,
	}

	netshOut, netshErr := readNetshExcludedPortRanges(ctx)
	if netshErr != nil {
		in.NetshErr = netshErr.Error()
	} else {
		in.ExcludedRanges = ParseNetshExcludedPortRanges(netshOut)
	}

	inspectList := collectPortsToInspect(normalized)
	statuses, err := core.InspectPorts(inspectList)
	if err != nil {
		in.ListenerErr = err.Error()
		return in
	}

	exeByPID := make(map[int]string)
	for _, st := range statuses {
		if !st.InUse {
			continue
		}
		var exePath string
		if st.PID > 0 && !expandedOwn[st.PID] {
			if cached, ok := exeByPID[st.PID]; ok {
				exePath = cached
			} else {
				exePath, _ = core.LookupProcessExecutablePath(st.PID)
				exeByPID[st.PID] = exePath
			}
		}
		in.Listeners[st.Port] = TCPListenerInfo{
			Port:        st.Port,
			PID:         st.PID,
			ProcessName: st.ProcessName,
			ExePath:     exePath,
		}
	}

	return in
}

// CanBindLoopbackTCP verifies whether 127.0.0.1:<port> can currently accept a TCP listener.
func CanBindLoopbackTCP(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func readNetshExcludedPortRanges(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(
		ctx,
		system32ExePath("netsh.exe"),
		"interface",
		"ipv4",
		"show",
		"excludedportrange",
		"protocol=tcp",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindowFlag,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("netsh excludedportrange gagal: %w", err)
	}
	return string(out), nil
}

func collectPortsToInspect(ports ServicePorts) []int {
	raw := make([]int, 0, 16)
	raw = append(raw, ports.HTTP, ports.HTTPS, ports.MySQL)
	raw = append(raw, httpPortCandidates...)
	raw = append(raw, httpsPortCandidates...)
	raw = append(raw, mysqlPortCandidates...)

	seen := make(map[int]struct{}, len(raw))
	out := make([]int, 0, len(raw))
	for _, p := range raw {
		if p < 1 || p > 65535 {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func system32ExePath(name string) string {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", name)
}
