//go:build windows

package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	winCreateNoWindow        uint32 = 0x08000000
	winCreateNewProcessGroup uint32 = 0x00000200
)

type updateHelperManifest struct {
	AppDir       string   `json:"appDir"`
	ExePath      string   `json:"exePath"`
	CoreStageDir string   `json:"coreStageDir"`
	TempWorkDir  string   `json:"tempWorkDir"`
	TargetPID    int      `json:"targetPid"`
	AllowedFiles []string `json:"allowedFiles"`
}

const staticUpdateHelperScript = `param(
    [Parameter(Mandatory = $true)]
    [int]$TargetPid,
    [Parameter(Mandatory = $true)]
    [string]$ManifestPath
)

$ErrorActionPreference = "Stop"

function Invoke-WithRetry {
    param(
        [Parameter(Mandatory = $true)]
        [scriptblock]$Action,
        [int]$Attempts = 10,
        [int]$DelayMs = 300
    )
    for ($i = 1; $i -le $Attempts; $i++) {
        try {
            & $Action
            return
        } catch {
            if ($i -ge $Attempts) {
                throw
            }
            Start-Sleep -Milliseconds $DelayMs
        }
    }
}

$manifest = $null
try {
    $manifest = Get-Content -LiteralPath $ManifestPath -Raw -Encoding UTF8 | ConvertFrom-Json

    $deadline = (Get-Date).AddSeconds(30)
    while ((Get-Date) -lt $deadline) {
        $proc = Get-Process -Id $TargetPid -ErrorAction SilentlyContinue
        if (-not $proc) {
            break
        }
        Start-Sleep -Milliseconds 250
    }

    if (Get-Process -Id $TargetPid -ErrorAction SilentlyContinue) {
        throw "Target process $TargetPid did not exit within timeout"
    }

    Start-Sleep -Milliseconds 500

    $allowedSet = @("HavenAMP.exe", "havenamp-hosts.exe")
    $backups = @()
    $created = @()

    try {
        foreach ($relName in $manifest.allowedFiles) {
            if ($allowedSet -notcontains $relName) {
                throw "Disallowed target file in manifest: $relName"
            }

            $src = Join-Path -Path $manifest.coreStageDir -ChildPath $relName
            if (-not (Test-Path -LiteralPath $src -PathType Leaf)) {
                continue
            }

            $dst = Join-Path -Path $manifest.appDir -ChildPath $relName
            $bak = "$dst.bak"

            if (Test-Path -LiteralPath $dst -PathType Leaf) {
                Invoke-WithRetry -Action {
                    if (Test-Path -LiteralPath $bak -PathType Leaf) {
                        Remove-Item -LiteralPath $bak -Force
                    }
                    Move-Item -LiteralPath $dst -Destination $bak -Force
                }
                $backups += [PSCustomObject]@{ Dst = $dst; Bak = $bak }
            } else {
                $created += $dst
            }

            Invoke-WithRetry -Action {
                Copy-Item -LiteralPath $src -Destination $dst -Force
            }
        }

        foreach ($b in $backups) {
            Remove-Item -LiteralPath $b.Bak -Force -ErrorAction SilentlyContinue
        }
    } catch {
        foreach ($c in $created) {
            Remove-Item -LiteralPath $c -Force -ErrorAction SilentlyContinue
        }
        foreach ($b in $backups) {
            if (Test-Path -LiteralPath $b.Bak -PathType Leaf) {
                try {
                    Invoke-WithRetry -Action {
                        if (Test-Path -LiteralPath $b.Dst -PathType Leaf) {
                            Remove-Item -LiteralPath $b.Dst -Force
                        }
                        Move-Item -LiteralPath $b.Bak -Destination $b.Dst -Force
                    }
                } catch {
                }
            }
        }
        throw
    }

    Start-Process -FilePath $manifest.exePath -WorkingDirectory $manifest.appDir
} finally {
    if ($null -ne $manifest -and -not [string]::IsNullOrWhiteSpace($manifest.tempWorkDir)) {
        Remove-Item -LiteralPath $manifest.tempWorkDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
`

// WriteUpdateHelper writes the JSON update manifest and static PowerShell helper script into workDir.
func WriteUpdateHelper(workDir, appDir, exePath, coreStageDir string, targetPID int) (scriptPath string, manifestPath string, err error) {
	if strings.TrimSpace(workDir) == "" ||
		strings.TrimSpace(appDir) == "" ||
		strings.TrimSpace(exePath) == "" ||
		strings.TrimSpace(coreStageDir) == "" {
		return "", "", errors.New("workDir, appDir, exePath, and coreStageDir must not be empty")
	}
	if targetPID <= 0 {
		return "", "", fmt.Errorf("invalid targetPID: %d", targetPID)
	}

	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create helper work directory: %w", err)
	}

	manifest := updateHelperManifest{
		AppDir:       appDir,
		ExePath:      exePath,
		CoreStageDir: coreStageDir,
		TempWorkDir:  workDir,
		TargetPID:    targetPID,
		AllowedFiles: []string{"HavenAMP.exe", "havenamp-hosts.exe"},
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("marshal update manifest: %w", err)
	}

	manifestPath = filepath.Join(workDir, "update-manifest.json")
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return "", "", fmt.Errorf("write update manifest: %w", err)
	}

	scriptPath = filepath.Join(workDir, "update-helper.ps1")
	if err := os.WriteFile(scriptPath, []byte(staticUpdateHelperScript), 0o644); err != nil {
		return "", "", fmt.Errorf("write update helper script: %w", err)
	}

	return scriptPath, manifestPath, nil
}

// LaunchUpdateHelper starts the detached PowerShell update helper process hidden in the background.
func LaunchUpdateHelper(scriptPath, manifestPath string, targetPID int) error {
	if targetPID <= 0 {
		return fmt.Errorf("invalid targetPID: %d", targetPID)
	}

	scriptInfo, err := os.Stat(scriptPath)
	if err != nil || scriptInfo.IsDir() {
		return fmt.Errorf("update helper script not found: %s", scriptPath)
	}
	manifestInfo, err := os.Stat(manifestPath)
	if err != nil || manifestInfo.IsDir() {
		return fmt.Errorf("update manifest not found: %s", manifestPath)
	}

	cmd := exec.Command(
		"powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", scriptPath,
		"-TargetPid", strconv.Itoa(targetPID),
		"-ManifestPath", manifestPath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNoWindow | winCreateNewProcessGroup,
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch update helper: %w", err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}
