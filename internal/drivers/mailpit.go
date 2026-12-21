//go:build windows

package drivers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"havenamp/internal/core"
)

const (
	mailpitProcessID        = "mailpit"
	defaultMailpitSMTPPort  = 1025
	defaultMailpitHTTPPort  = 8025
	defaultMailpitMaxMsg    = 500
	mailpitStoragePersist   = "persistent"
	mailpitStorageEphemeral = "ephemeral"
	defaultMailpitStartWait = 8 * time.Second
	defaultMailpitStopWait  = 5 * time.Second
	ephemeralCleanupRetries = 8
	ephemeralCleanupDelay   = 50 * time.Millisecond
)

// MailpitConfig menyimpan konfigurasi runtime portabel dan mode penyimpanan Mailpit.
type MailpitConfig struct {
	Paths        RuntimePaths
	SMTPPort     int
	HTTPPort     int
	StorageMode  string
	MaxMessages  int
	StartTimeout time.Duration
	StopTimeout  time.Duration
}

// MailpitDriver mengelola siklus hidup on-demand proses Mailpit lokal di Windows.
type MailpitDriver struct {
	pm        *core.ProcessManager
	cfg       MailpitConfig
	buildSpec func() core.ProcessSpec
}

// NewMailpitDriver membuat driver Mailpit dengan nilai bawaan aman bila field kosong.
func NewMailpitDriver(pm *core.ProcessManager, cfg MailpitConfig) *MailpitDriver {
	if cfg.SMTPPort <= 0 {
		cfg.SMTPPort = defaultMailpitSMTPPort
	}
	if cfg.HTTPPort <= 0 {
		cfg.HTTPPort = defaultMailpitHTTPPort
	}
	cfg.StorageMode = normalizeMailpitStorageMode(cfg.StorageMode)
	if cfg.MaxMessages <= 0 {
		cfg.MaxMessages = defaultMailpitMaxMsg
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = defaultMailpitStartWait
	}
	if cfg.StopTimeout <= 0 {
		cfg.StopTimeout = defaultMailpitStopWait
	}

	drv := &MailpitDriver{
		pm:  pm,
		cfg: cfg,
	}
	drv.buildSpec = drv.defaultProcessSpec
	return drv
}

func (d *MailpitDriver) ID() string          { return mailpitProcessID }
func (d *MailpitDriver) DisplayName() string { return "Mailpit" }
func (d *MailpitDriver) Name() string        { return d.DisplayName() }
func (d *MailpitDriver) BinaryPath() string  { return d.cfg.Paths.MailpitBinary() }
func (d *MailpitDriver) IsInstalled() bool   { return cachedFileExists(d.BinaryPath()) }
func (d *MailpitDriver) Ports() []int        { return []int{d.cfg.SMTPPort, d.cfg.HTTPPort} }

func (d *MailpitDriver) LogFiles() []string {
	return []string{
		filepath.Join(d.cfg.Paths.LogsDir, "mailpit.log"),
	}
}

// ValidateBinary memastikan binary mailpit.exe tersedia dan merespons perintah version.
func (d *MailpitDriver) ValidateBinary() error {
	if !d.IsInstalled() {
		return fmt.Errorf("binary Mailpit tidak ditemukan di %s", d.BinaryPath())
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultCmdTimeout)
	defer cancel()

	out, err := runHiddenCommand(ctx, d.cfg.Paths.MailpitDir(), d.BinaryPath(), "version")
	if err != nil {
		return fmt.Errorf("validasi binary Mailpit gagal (%s): %w", out, err)
	}
	return nil
}

// InitIfNeeded menyiapkan direktori data dan log Mailpit jika belum ada.
func (d *MailpitDriver) InitIfNeeded() error {
	return ensureDirs(d.cfg.Paths.MailpitDataDir(), d.cfg.Paths.LogsDir)
}

// Start menyalakan mailpit.exe secara on-demand, membersihkan sisa ephemeral.db pasca-crash
// pada mode ephemeral, dan menunggu kesiapan port TCP SMTP serta HTTP.
func (d *MailpitDriver) Start() error {
	if !d.IsInstalled() {
		return fmt.Errorf("Mailpit belum terpasang di %s", d.BinaryPath())
	}
	if d.pm.Status(mailpitProcessID).Running {
		return nil
	}
	if d.cfg.SMTPPort == d.cfg.HTTPPort {
		return fmt.Errorf("port Mailpit SMTP dan HTTP tidak boleh sama (%d)", d.cfg.SMTPPort)
	}
	if err := d.InitIfNeeded(); err != nil {
		return err
	}

	runtimeBinDirs := core.DefaultRuntimeBinDirs(d.cfg.Paths.BinDir)
	if err := d.checkPortBeforeStart("mailpit-smtp", "Mailpit SMTP", d.cfg.SMTPPort, map[int]bool{d.cfg.HTTPPort: true}, runtimeBinDirs); err != nil {
		return err
	}
	if err := d.checkPortBeforeStart("mailpit-http", "Mailpit HTTP", d.cfg.HTTPPort, map[int]bool{d.cfg.SMTPPort: true}, runtimeBinDirs); err != nil {
		return err
	}

	if d.isEphemeral() {
		if err := cleanupEphemeralDBFiles(d.cfg.Paths.MailpitDataDir()); err != nil {
			return err
		}
	}

	spec := d.buildSpec()
	if _, err := d.pm.Start(spec); err != nil {
		return err
	}

	aliveFn := func() bool {
		return d.pm.Status(mailpitProcessID).Running
	}
	if err := waitForPortState(d.cfg.SMTPPort, true, d.cfg.StartTimeout, aliveFn); err != nil {
		_ = d.pm.Stop(mailpitProcessID, d.cfg.StopTimeout)
		if d.isEphemeral() {
			_ = cleanupEphemeralDBFiles(d.cfg.Paths.MailpitDataDir())
		}
		return fmt.Errorf("Mailpit gagal siap pada port SMTP %d: %w", d.cfg.SMTPPort, err)
	}
	if err := waitForPortState(d.cfg.HTTPPort, true, d.cfg.StartTimeout, aliveFn); err != nil {
		_ = d.pm.Stop(mailpitProcessID, d.cfg.StopTimeout)
		if d.isEphemeral() {
			_ = cleanupEphemeralDBFiles(d.cfg.Paths.MailpitDataDir())
		}
		return fmt.Errorf("Mailpit gagal siap pada port HTTP %d: %w", d.cfg.HTTPPort, err)
	}

	return nil
}

// Stop menghentikan mailpit.exe hingga keluar penuh dan membersihkan file SQLite
// sementara jika berjalan pada mode penyimpanan ephemeral.
func (d *MailpitDriver) Stop() error {
	if err := d.pm.Stop(mailpitProcessID, d.cfg.StopTimeout); err != nil {
		return err
	}
	if d.isEphemeral() {
		if err := cleanupEphemeralDBFiles(d.cfg.Paths.MailpitDataDir()); err != nil {
			return err
		}
	}
	return nil
}

// Restart menghentikan lalu menyalakan ulang Mailpit.
func (d *MailpitDriver) Restart() error {
	if err := d.Stop(); err != nil {
		return err
	}
	return d.Start()
}

// Reload memuat ulang Mailpit melalui restart terkelola.
func (d *MailpitDriver) Reload() error {
	return d.Restart()
}

func (d *MailpitDriver) Status() ServiceStatus {
	info := d.pm.Status(mailpitProcessID)
	pids := make([]int, 0, 1)
	if info.Running && info.PID > 0 {
		pids = append(pids, info.PID)
	}

	return ServiceStatus{
		ID:        d.ID(),
		Name:      d.DisplayName(),
		Installed: d.IsInstalled(),
		Running:   info.Running,
		Port:      d.cfg.HTTPPort,
		PIDs:      pids,
		LastError: info.LastError,
	}
}

func (d *MailpitDriver) defaultProcessSpec() core.ProcessSpec {
	return core.ProcessSpec{
		ID:         mailpitProcessID,
		BinaryPath: d.BinaryPath(),
		Args: []string{
			"--smtp", fmt.Sprintf("127.0.0.1:%d", d.cfg.SMTPPort),
			"--listen", fmt.Sprintf("127.0.0.1:%d", d.cfg.HTTPPort),
			"--database", d.cfg.Paths.MailpitDBPath(d.cfg.StorageMode),
			"--max", strconv.Itoa(d.cfg.MaxMessages),
			"--disable-version-check",
		},
		WorkDir: d.cfg.Paths.MailpitDir(),
		LogPath: filepath.Join(d.cfg.Paths.LogsDir, "mailpit.log"),
	}
}

func (d *MailpitDriver) checkPortBeforeStart(
	serviceID string,
	serviceName string,
	port int,
	reserved map[int]bool,
	runtimeBinDirs []string,
) error {
	portStatus, err := core.InspectPort(port)
	if err != nil {
		return fmt.Errorf("gagal memeriksa port %s %d: %w", serviceName, port, err)
	}
	return ensurePortAvailableOrConflict(serviceID, serviceName, portStatus, reserved, runtimeBinDirs)
}

func (d *MailpitDriver) isEphemeral() bool {
	return strings.EqualFold(d.cfg.StorageMode, mailpitStorageEphemeral)
}

func normalizeMailpitStorageMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), mailpitStorageEphemeral) {
		return mailpitStorageEphemeral
	}
	return mailpitStoragePersist
}

func cleanupEphemeralDBFiles(dataDir string) error {
	targets := []string{
		filepath.Join(dataDir, "ephemeral.db"),
		filepath.Join(dataDir, "ephemeral.db-wal"),
		filepath.Join(dataDir, "ephemeral.db-shm"),
	}
	var errs []error
	for _, target := range targets {
		if err := removeFileWithRetry(target, ephemeralCleanupRetries, ephemeralCleanupDelay); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func removeFileWithRetry(path string, attempts int, delay time.Duration) error {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		lastErr = err
		if i < attempts-1 && delay > 0 {
			time.Sleep(delay)
		}
	}
	return fmt.Errorf("gagal menghapus file ephemeral Mailpit %s: %w", path, lastErr)
}
