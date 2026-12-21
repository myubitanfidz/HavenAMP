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

	"havenamp/internal/core"
)

const (
	winCreateNoWindow        uint32 = 0x08000000
	winCreateNewProcessGroup uint32 = 0x00000200

	defaultWaitExitTimeoutSec = 30
	defaultStartupProbeMs     = 3000
)

type helperFileSpec struct {
	Name           string `json:"name"`
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
	OriginalSHA256 string `json:"originalSha256,omitempty"`
	ExistedBefore  bool   `json:"existedBefore"`
}

type updateHelperManifest struct {
	AppDir             string           `json:"appDir"`
	ExePath            string           `json:"exePath"`
	CoreStageDir       string           `json:"coreStageDir"`
	TempWorkDir        string           `json:"tempWorkDir"`
	BackupDir          string           `json:"backupDir,omitempty"`
	LogPath            string           `json:"logPath,omitempty"`
	TargetPID          int              `json:"targetPid"`
	WaitExitTimeoutSec int              `json:"waitExitTimeoutSec,omitempty"`
	StartupProbeMs     int              `json:"startupProbeMs,omitempty"`
	AllowedFiles       []string         `json:"allowedFiles"`
	Files              []helperFileSpec `json:"files,omitempty"`
}

const staticUpdateHelperScript = `param(
    [Parameter(Mandatory = $true)]
    [int]$TargetPid,
    [Parameter(Mandatory = $true)]
    [string]$ManifestPath
)

$ErrorActionPreference = "Stop"

function Write-UpdaterLog {
    param(
        [string]$LogPath,
        [string]$Level,
        [string]$Stage,
        [string]$Message
    )
    if ([string]::IsNullOrWhiteSpace($LogPath)) {
        return
    }
    try {
        $dir = Split-Path -Path $LogPath -Parent
        if (-not [string]::IsNullOrWhiteSpace($dir) -and -not (Test-Path -LiteralPath $dir)) {
            New-Item -ItemType Directory -Path $dir -Force | Out-Null
        }
        $entry = [ordered]@{
            time    = [DateTime]::UtcNow.ToString("o")
            level   = $Level
            stage   = $Stage
            message = $Message
        } | ConvertTo-Json -Compress
        Add-Content -LiteralPath $LogPath -Value $entry -Encoding UTF8
    } catch {
    }
}

function Get-Sha256Lower {
    param([Parameter(Mandatory = $true)][string]$Path)
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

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

function Restore-FromBackup {
    param(
        [array]$Backups = @(),
        [array]$Created = @(),
        [string]$LogPath = ""
    )
    $restoreErrors = @()
    foreach ($c in @($Created)) {
        if (Test-Path -LiteralPath $c -PathType Leaf) {
            try {
                Invoke-WithRetry -Action { Remove-Item -LiteralPath $c -Force }
            } catch {
                $restoreErrors += "remove $c : $($_.Exception.Message)"
            }
        }
    }
    $backupList = @($Backups)
    for ($i = $backupList.Count - 1; $i -ge 0; $i--) {
        $b = $backupList[$i]
        if (-not (Test-Path -LiteralPath $b.Bak -PathType Leaf)) {
            $restoreErrors += "missing backup $($b.Bak)"
            continue
        }
        try {
            Invoke-WithRetry -Action {
                Copy-Item -LiteralPath $b.Bak -Destination $b.Dst -Force
            }
            if (-not [string]::IsNullOrWhiteSpace($b.OriginalSha256)) {
                $restoredHash = Get-Sha256Lower -Path $b.Dst
                if ($restoredHash -ne $b.OriginalSha256.ToLowerInvariant()) {
                    throw "restored hash mismatch for $($b.Dst): got $restoredHash expected $($b.OriginalSha256)"
                }
            }
        } catch {
            $restoreErrors += "restore $($b.Dst): $($_.Exception.Message)"
        }
    }
    if ($restoreErrors.Count -gt 0) {
        $joined = $restoreErrors -join "; "
        Write-UpdaterLog -LogPath $LogPath -Level "error" -Stage "rollback" -Message $joined
        throw "Rollback verification failed: $joined"
    }
    Write-UpdaterLog -LogPath $LogPath -Level "info" -Stage "rollback" -Message "Verified backup restoration"
}

$manifest = $null
$logPath = ""
$updateSucceeded = $false

try {
    $manifest = Get-Content -LiteralPath $ManifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($null -ne $manifest.logPath) {
        $logPath = [string]$manifest.logPath
    }

    $allowedSet = @("HavenAMP.exe", "havenamp-hosts.exe")
    foreach ($relName in @($manifest.allowedFiles)) {
        if ($allowedSet -notcontains $relName) {
            throw "Disallowed target file in manifest: $relName"
        }
    }

    $waitSec = if ($manifest.waitExitTimeoutSec -gt 0) { [int]$manifest.waitExitTimeoutSec } else { 30 }
    $deadline = (Get-Date).AddSeconds($waitSec)
    while ((Get-Date) -lt $deadline) {
        $proc = Get-Process -Id $TargetPid -ErrorAction SilentlyContinue
        if (-not $proc) {
            break
        }
        Start-Sleep -Milliseconds 250
    }

    if (Get-Process -Id $TargetPid -ErrorAction SilentlyContinue) {
        Write-UpdaterLog -LogPath $logPath -Level "error" -Stage "wait_exit" -Message "Target process $TargetPid did not exit within ${waitSec}s"
        throw "Target process $TargetPid did not exit within timeout"
    }

    Start-Sleep -Milliseconds 500

    $fileSpecs = @()
    if ($null -ne $manifest.files -and @($manifest.files).Count -gt 0) {
        foreach ($item in @($manifest.files)) {
            if ($allowedSet -notcontains $item.name) {
                throw "Disallowed target file in manifest.files: $($item.name)"
            }
            $fileSpecs += $item
        }
    } else {
        foreach ($relName in @($manifest.allowedFiles)) {
            $fileSpecs += [PSCustomObject]@{
                name           = $relName
                expectedSha256 = ""
                originalSha256 = ""
                existedBefore  = $false
            }
        }
    }

    $useIsolatedBackupDir = -not [string]::IsNullOrWhiteSpace($manifest.backupDir)
    if ($useIsolatedBackupDir -and -not (Test-Path -LiteralPath $manifest.backupDir)) {
        New-Item -ItemType Directory -Path $manifest.backupDir -Force | Out-Null
    }

    $backups = @()
    $created = @()

    try {
        foreach ($spec in $fileSpecs) {
            $relName = [string]$spec.name
            $src = Join-Path -Path $manifest.coreStageDir -ChildPath $relName
            if (-not (Test-Path -LiteralPath $src -PathType Leaf)) {
                continue
            }

            $dst = Join-Path -Path $manifest.appDir -ChildPath $relName
            $bak = if ($useIsolatedBackupDir) {
                Join-Path -Path $manifest.backupDir -ChildPath $relName
            } else {
                "$dst.bak"
            }

            $expectedOrigHash = if ($spec.originalSha256) { [string]$spec.originalSha256 } else { "" }
            if (Test-Path -LiteralPath $dst -PathType Leaf) {
                if ([string]::IsNullOrWhiteSpace($expectedOrigHash)) {
                    $expectedOrigHash = Get-Sha256Lower -Path $dst
                }
                if ($useIsolatedBackupDir -and (Test-Path -LiteralPath $bak -PathType Leaf)) {
                    $existingBakHash = Get-Sha256Lower -Path $bak
                    if ($existingBakHash -ne $expectedOrigHash.ToLowerInvariant()) {
                        Invoke-WithRetry -Action { Copy-Item -LiteralPath $dst -Destination $bak -Force }
                    }
                } else {
                    Invoke-WithRetry -Action { Copy-Item -LiteralPath $dst -Destination $bak -Force }
                }
                $verifiedBakHash = Get-Sha256Lower -Path $bak
                if ($verifiedBakHash -ne $expectedOrigHash.ToLowerInvariant()) {
                    throw "Backup hash mismatch for $relName"
                }
                $backups += [PSCustomObject]@{
                    Dst            = $dst
                    Bak            = $bak
                    OriginalSha256 = $expectedOrigHash
                }
            } elseif (-not $spec.existedBefore) {
                $created += $dst
            }

            Invoke-WithRetry -Action {
                Copy-Item -LiteralPath $src -Destination $dst -Force
            }
            if (-not [string]::IsNullOrWhiteSpace($spec.expectedSha256)) {
                $actualDstHash = Get-Sha256Lower -Path $dst
                if ($actualDstHash -ne ([string]$spec.expectedSha256).ToLowerInvariant()) {
                    throw "Post-copy SHA-256 mismatch for $relName (got $actualDstHash, expected $($spec.expectedSha256))"
                }
            }
        }
    } catch {
        Write-UpdaterLog -LogPath $logPath -Level "error" -Stage "swap" -Message $_.Exception.Message
        Restore-FromBackup -Backups $backups -Created $created -LogPath $logPath
        if (Test-Path -LiteralPath $manifest.exePath -PathType Leaf) {
            try {
                Start-Process -FilePath $manifest.exePath -WorkingDirectory $manifest.appDir | Out-Null
            } catch {
            }
        }
        throw
    }

    $probeMs = if ($manifest.startupProbeMs -gt 0) { [int]$manifest.startupProbeMs } else { 3000 }
    try {
        $launched = Start-Process -FilePath $manifest.exePath -WorkingDirectory $manifest.appDir -PassThru
        if ($null -eq $launched) {
            throw "Start-Process returned null for $($manifest.exePath)"
        }
        $null = $launched.Handle
        $elapsed = 0
        while ($elapsed -lt $probeMs) {
            if ($launched.HasExited) {
                $exitCode = $launched.ExitCode
                if ($null -ne $exitCode -and $exitCode -ne 0) {
                    throw "Updated executable exited prematurely with code $exitCode"
                }
                break
            }
            Start-Sleep -Milliseconds 250
            $elapsed += 250
        }
        $updateSucceeded = $true
        Write-UpdaterLog -LogPath $logPath -Level "info" -Stage "complete" -Message "Updated binary launched and passed startup probe"
    } catch {
        Write-UpdaterLog -LogPath $logPath -Level "error" -Stage "startup" -Message $_.Exception.Message
        Start-Sleep -Milliseconds 500
        Restore-FromBackup -Backups $backups -Created $created -LogPath $logPath
        if (Test-Path -LiteralPath $manifest.exePath -PathType Leaf) {
            try {
                Start-Process -FilePath $manifest.exePath -WorkingDirectory $manifest.appDir | Out-Null
                Write-UpdaterLog -LogPath $logPath -Level "info" -Stage "relaunch_old" -Message "Relaunched previous binary after startup rollback"
            } catch {
                Write-UpdaterLog -LogPath $logPath -Level "error" -Stage "relaunch_old" -Message $_.Exception.Message
            }
        }
        throw
    }

    if (-not $useIsolatedBackupDir) {
        foreach ($b in $backups) {
            Remove-Item -LiteralPath $b.Bak -Force -ErrorAction SilentlyContinue
        }
    }
} finally {
    if ($null -ne $manifest) {
        if (-not [string]::IsNullOrWhiteSpace($manifest.tempWorkDir)) {
            Remove-Item -LiteralPath $manifest.tempWorkDir -Recurse -Force -ErrorAction SilentlyContinue
        }
        if ($updateSucceeded -and -not [string]::IsNullOrWhiteSpace($manifest.backupDir)) {
            Remove-Item -LiteralPath $manifest.backupDir -Recurse -Force -ErrorAction SilentlyContinue
        }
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

	manifest := updateHelperManifest{
		AppDir:             appDir,
		ExePath:            exePath,
		CoreStageDir:       coreStageDir,
		TempWorkDir:        workDir,
		TargetPID:          targetPID,
		WaitExitTimeoutSec: defaultWaitExitTimeoutSec,
		StartupProbeMs:     defaultStartupProbeMs,
		AllowedFiles:       DefaultCoreBinaries(),
	}
	return writeHelperFiles(workDir, manifest)
}

// WriteUpdateHelperWithPlan writes the JSON update manifest enriched with backup, expected SHA-256
// hashes, and log path alongside the static PowerShell helper script.
func WriteUpdateHelperWithPlan(workDir string, plan *SwapPlan, targetPID int) (scriptPath string, manifestPath string, err error) {
	if strings.TrimSpace(workDir) == "" {
		return "", "", errors.New("updater: workDir must not be empty")
	}
	if plan == nil || len(plan.Files) == 0 {
		return "", "", errors.New("updater: swap plan must not be empty")
	}
	if targetPID <= 0 {
		return "", "", fmt.Errorf("updater: invalid targetPID: %d", targetPID)
	}

	allowed := make([]string, 0, len(plan.Files))
	specs := make([]helperFileSpec, 0, len(plan.Files))
	for _, f := range plan.Files {
		allowed = append(allowed, f.Name)
		specs = append(specs, helperFileSpec{
			Name:           f.Name,
			ExpectedSHA256: f.ExpectedSHA256,
			OriginalSHA256: f.OriginalSHA256,
			ExistedBefore:  f.ExistedBefore,
		})
	}

	manifest := updateHelperManifest{
		AppDir:             plan.AppDir,
		ExePath:            plan.ExePath,
		CoreStageDir:       plan.StageDir,
		TempWorkDir:        workDir,
		BackupDir:          plan.BackupDir,
		LogPath:            plan.LogPath,
		TargetPID:          targetPID,
		WaitExitTimeoutSec: defaultWaitExitTimeoutSec,
		StartupProbeMs:     defaultStartupProbeMs,
		AllowedFiles:       allowed,
		Files:              specs,
	}
	return writeHelperFiles(workDir, manifest)
}

func writeHelperFiles(workDir string, manifest updateHelperManifest) (scriptPath string, manifestPath string, err error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create helper work directory: %w", err)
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
		core.WindowsPowerShellExe(),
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
