//go:build windows

package runtimecontrol

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"havenamp/internal/core"
)

// DefaultCommandTimeout caps validation and module-probe subprocesses so UI calls never hang.
const DefaultCommandTimeout = 5 * time.Second

// CommandRunner executes a subprocess in workDir and returns trimmed combined output.
type CommandRunner func(ctx context.Context, workDir, binary string, args ...string) (string, error)

func setHiddenProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: core.CreateNoWindowFlag,
	}
}

func runCommandHidden(ctx context.Context, workDir, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	setHiddenProcAttr(cmd)
	if workDir != "" {
		cmd.Dir = workDir
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
