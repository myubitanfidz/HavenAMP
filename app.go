//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"havenamp/internal/appearance"
	"havenamp/internal/config"
	"havenamp/internal/core"
	"havenamp/internal/db"
	"havenamp/internal/dbbackup"
	"havenamp/internal/diagnostics"
	"havenamp/internal/drivers"
	"havenamp/internal/installer"
	"havenamp/internal/runtimecontrol"
	"havenamp/internal/setup"
	"havenamp/internal/share"
	"havenamp/internal/ssl"
	"havenamp/internal/sys"
	"havenamp/internal/updater"
	"havenamp/internal/vhost"
)

const (
	serviceStopTimeout         = 6 * time.Second
	defaultUpdaterCleanupDelay = 5 * time.Second
	uiTrimCooldown             = 30 * time.Second
	binaryVersionCacheTTL      = 4 * time.Second
	hostsHelperNegativeTTL     = 20 * time.Second
	phpDiscoveryNegativeTTL    = 20 * time.Second
	diagnosticsCacheTTL        = 8 * time.Second
)

// DashboardState merangkum seluruh status inti untuk ditampilkan di menu Beranda.
type DashboardState struct {
	RuntimeRoot     string                  `json:"runtimeRoot"`
	AppVersion      string                  `json:"appVersion"`
	Config          config.AppConfig        `json:"config"`
	Services        []drivers.ServiceStatus `json:"services"`
	ProjectCount    int                     `json:"projectCount"`
	MissingBinaries []string                `json:"missingBinaries"`
	HelperAvailable bool                    `json:"helperAvailable"`
	Ready           bool                    `json:"ready"`
}

// ActionResult menyimpan ringkasan hasil operasi gabungan seperti Start All / Stop All.
type ActionResult struct {
	Success  bool     `json:"success"`
	Message  string   `json:"message"`
	Warnings []string `json:"warnings,omitempty"`
	Data     string   `json:"data,omitempty"`
}

// App adalah objek utama yang metode publiknya diekspos oleh Wails ke frontend React.
type App struct {
    ctx             context.Context
    shutdownCtx     context.Context
    shutdownCancel  context.CancelFunc
    stateMu         sync.RWMutex // melindungi baca/tulis singkat state in-memory (cfg, ctx, tray, pointer driver/manager, initErr)
    opMu                sync.Mutex   // menserialisasi operasi mutasi berat (lifecycle layanan, konfigurasi, ZIP, PHP switch, vhost/hosts)
    mailpitInstallMu    sync.Mutex   // menserialisasi unduh/staging instalasi Mailpit tanpa memblokir opMu
    dbOpMu              sync.Mutex   // menserialisasi operasi kloning database tanpa memblokir layanan non-MySQL
    mobileOpMu          sync.Mutex   // menserialisasi aksi perangkat Android/ADB tanpa memblokir opMu layanan inti
    updateMu            sync.Mutex   // mencegah dua proses unduh/staging pembaruan berjalan bersamaan tanpa memblokir opMu
    diagHealMu          sync.Mutex   // menolak klik ganda atau perbaikan diagnostik serentak
    phpExtMu            sync.Mutex   // menolak mutasi ekstensi php.ini serentak
    logCleanMu          sync.Mutex   // menserialisasi pembersihan log tanpa memblokir opMu
    appearanceMu        sync.Mutex   // menserialisasi mutasi berkas latar dan settings tampilan
    bgDialogOpen        atomic.Bool
    mailpitDialogOpen   atomic.Bool
    dbRestoreDialogOpen atomic.Bool
    apkDialogOpen       atomic.Bool
    sqlDialogOpen       atomic.Bool
    lanFirewallBusy     atomic.Bool
    phpExtBusy          atomic.Bool
    dbCloneActive       atomic.Int32
    runtimeRoot     string
    trayIconData    []byte
    paths           drivers.RuntimePaths
    cfg             config.AppConfig
    pm              *core.ProcessManager
    nginx           *drivers.NginxDriver
    php             *drivers.PHPDriver
    phpPools        *drivers.PHPPoolManager
    mysql           *drivers.MySQLDriver
    mailpit         drivers.ServiceDriver
    dbMgr           *db.MySQLManager
    dbBackupMgr         *dbbackup.Manager
    registry            *vhost.Registry
    vhostGen        *vhost.NginxGenerator
    sslMgr          *ssl.Manager
    shareMgr        *share.Manager
    androidMgr      *drivers.AndroidManager
    appearanceMgr   *appearance.Manager
    tray                *sys.Tray
    windowHidden         bool
    sessionLocked        bool
    lastVisibilityHidden bool
    lastUITrimAt         time.Time
    quitting             atomic.Bool
    initErr              error
    emitEventFn          func(ctx context.Context, eventName string, data ...any)
    windowHideFn         func(ctx context.Context)
    windowShowFn         func(ctx context.Context)
    openURLFn            func(ctx context.Context, url string) error
    trimUIWorkingSetFn   func(rootPID int) int
    versionCache          *drivers.BinaryVersionCache
    versionWarmMu         sync.Mutex
    globalPHPVersion      string
    globalPHPPort         int
    phpDiscoveryCheckedAt time.Time
    hostsHelperPath       string
    hostsHelperCheckedAt  time.Time
    hostsFilePath         string
    lanFWCacheMu      sync.Mutex
    lanFWCacheValid   bool
    lanFWCacheKey     lanFirewallCacheKey
    lanFWCacheStatus  core.LANFirewallStatus
    lanFWCacheAt      time.Time
    diagCacheMu           sync.Mutex
    diagCacheValid        bool
    diagCacheReport       diagnostics.Report
    diagCacheAt           time.Time
    diagCacheGen          uint64
    diagInFlight          *diagFlightCall
    runHostsHelper  func(ctx context.Context, helperExePath string, tmpDir string, domains []string) error
    updateClientFn  func() *updater.Client
    diagEngineFn    func(s appSnapshot) *diagnostics.Engine
    nginxValidateFn func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error)
    phpExtMgrFn         func(s appSnapshot) *runtimecontrol.PHPExtensionManager
    phpExtRunner        runtimecontrol.CommandRunner
    restartPHPVersionFn func(versionID string) (bool, error)
    pickBgMediaFn       func(ctx context.Context) (string, error)
    pickDBRestoreFileFn func(ctx context.Context, targetDB string) (string, error)
    pickAPKFileFn       func(ctx context.Context, defaultDir string) (string, error)
    pickSQLFileFn       func(ctx context.Context) (string, error)
    dbBackupRunningFn   func() bool
    dbImportMu          sync.Mutex
    dbImportActive      *dbImportSession
    dbImportLast        DatabaseImportStatus
    dbImportRunner      drivers.SQLImportRunner
    logCleanerRootsFn   func(drivers.RuntimePaths) []core.LogCategoryRoot
    installMailpitFn    func(ctx context.Context, destBinaryPath string, opts installer.MailpitInstallOptions) (installer.MailpitInstallResult, error)
    stageMailpitFn      func(ctx context.Context, stagingParentDir string, opts installer.MailpitInstallOptions) (installer.StagedMailpitBinary, error)
    selectMailpitFileFn func(title string) (string, error)
    mailpitHTTPClient   *http.Client
    terminateProcessFn  func(ctx context.Context, pid int) error
    inspectPortsFn      func(ports []int) ([]core.PortStatus, error)
    lookupProcessExeFn  func(pid int) (string, error)
    ownServicePIDsFn    func(s appSnapshot) map[int]bool
    launchTerminalFn    func(projectDir string, prependedPaths []string) error
    mysqlRunningFn      func(s appSnapshot) bool
    createProjectDBFn   func(ctx context.Context, s appSnapshot, dbName string) error
    queueMgr            *queueWorkerManager
    startQueueWorkerFn  func(spec queueWorkerSpec) (queueWorkerProcess, error)
    devServerMgr        *devServerManager
    startDevServerFn     func(spec devServerSpec) (devServerProcess, error)
    lookPathDevServerFn  func(string) (string, error)
    detectLANIPFn        func() (string, []core.LANIPCandidate, error)
    inspectLANFirewallFn func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) (core.LANFirewallStatus, error)
    enableLANFirewallFn  func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error
    disableLANFirewallFn func(ctx context.Context) error
    createMu             sync.Mutex
    createCancel        context.CancelFunc
    mobileBuildMu       sync.Mutex
    mobileBuildCancels  map[string]context.CancelFunc
    mobileBuildStatus   map[string]drivers.MobileBuildStatus
    logcatMu            sync.Mutex
    logcatSession       *appLogcatSession
    logcatStartGen      uint64
    logcatStartCancel   context.CancelFunc
    startLogcatStreamFn func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error)
}

// NewApp membuat instance App dengan deteksi otomatis direktori runtime portabel.
func NewApp() *App {
	return newAppWithRuntimeRoot(resolveRuntimeRoot())
}

type appSnapshot struct {
    ctx          context.Context
    paths        drivers.RuntimePaths
    cfg          config.AppConfig
    pm           *core.ProcessManager
    nginx        *drivers.NginxDriver
    php          *drivers.PHPDriver
    phpPools     *drivers.PHPPoolManager
    mysql        *drivers.MySQLDriver
    mailpit      drivers.ServiceDriver
    dbMgr        *db.MySQLManager
    dbBackupMgr  *dbbackup.Manager
    registry     *vhost.Registry
    vhostGen     *vhost.NginxGenerator
    sslMgr       *ssl.Manager
    shareMgr         *share.Manager
    androidMgr       *drivers.AndroidManager
    versionCache          *drivers.BinaryVersionCache
    globalPHPVersion      string
    globalPHPPort         int
    phpDiscoveryCheckedAt time.Time
    hostsFilePath         string
    runHosts          func(ctx context.Context, helperExePath string, tmpDir string, domains []string) error
    installMailpitFn    func(ctx context.Context, destBinaryPath string, opts installer.MailpitInstallOptions) (installer.MailpitInstallResult, error)
    stageMailpitFn      func(ctx context.Context, stagingParentDir string, opts installer.MailpitInstallOptions) (installer.StagedMailpitBinary, error)
    selectMailpitFileFn func(title string) (string, error)
    mailpitHTTPClient   *http.Client
    terminateProcessFn  func(ctx context.Context, pid int) error
    inspectPortsFn      func(ports []int) ([]core.PortStatus, error)
    lookupProcessExeFn  func(pid int) (string, error)
    ownServicePIDsFn    func(s appSnapshot) map[int]bool
    launchTerminalFn    func(projectDir string, prependedPaths []string) error
    mysqlRunningFn      func(s appSnapshot) bool
    createProjectDBFn   func(ctx context.Context, s appSnapshot, dbName string) error
    startQueueWorkerFn  func(spec queueWorkerSpec) (queueWorkerProcess, error)
    startDevServerFn     func(spec devServerSpec) (devServerProcess, error)
    lookPathDevServerFn  func(string) (string, error)
    detectLANIPFn        func() (string, []core.LANIPCandidate, error)
    inspectLANFirewallFn func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) (core.LANFirewallStatus, error)
    enableLANFirewallFn  func(ctx context.Context, nginxExePath string, httpPort, httpsPort int) error
    disableLANFirewallFn func(ctx context.Context) error
    startLogcatStreamFn  func(ctx context.Context, adbPath, serial string, pid int) (drivers.LogcatStream, error)
}

func (a *App) snapshot() (appSnapshot, error) {
    a.stateMu.RLock()
    defer a.stateMu.RUnlock()
    if a.initErr != nil {
        return appSnapshot{}, a.initErr
    }
    return appSnapshot{
        ctx:              a.ctx,
        paths:            a.paths,
        cfg:              a.cfg.Clone(),
        pm:               a.pm,
        nginx:            a.nginx,
        php:              a.php,
        phpPools:         a.phpPools,
        mysql:            a.mysql,
        mailpit:          a.mailpit,
        dbMgr:            a.dbMgr,
        dbBackupMgr:      a.dbBackupMgr,
        registry:         a.registry,
        vhostGen:         a.vhostGen,
        sslMgr:           a.sslMgr,
        shareMgr:         a.shareMgr,
        androidMgr:       a.androidMgr,
        versionCache:          a.versionCache,
        globalPHPVersion:      a.globalPHPVersion,
        globalPHPPort:         a.globalPHPPort,
        phpDiscoveryCheckedAt: a.phpDiscoveryCheckedAt,
        hostsFilePath:         a.hostsFilePath,
        runHosts:          a.runHostsHelper,
        installMailpitFn:    a.installMailpitFn,
        stageMailpitFn:      a.stageMailpitFn,
        selectMailpitFileFn: a.selectMailpitFileFn,
        mailpitHTTPClient:   a.mailpitHTTPClient,
        terminateProcessFn:  a.terminateProcessFn,
        inspectPortsFn:      a.inspectPortsFn,
        lookupProcessExeFn:  a.lookupProcessExeFn,
        ownServicePIDsFn:    a.ownServicePIDsFn,
        launchTerminalFn:    a.launchTerminalFn,
        mysqlRunningFn:      a.mysqlRunningFn,
        createProjectDBFn:   a.createProjectDBFn,
        startQueueWorkerFn:  a.startQueueWorkerFn,
        startDevServerFn:     a.startDevServerFn,
        lookPathDevServerFn:  a.lookPathDevServerFn,
        detectLANIPFn:        a.detectLANIPFn,
        inspectLANFirewallFn: a.inspectLANFirewallFn,
        enableLANFirewallFn:  a.enableLANFirewallFn,
        disableLANFirewallFn: a.disableLANFirewallFn,
        startLogcatStreamFn:  a.startLogcatStreamFn,
    }, nil
}

func newAppWithRuntimeRoot(runtimeRoot string) *App {
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	app := &App{
		runtimeRoot:    runtimeRoot,
		shutdownCtx:    shutdownCtx,
		shutdownCancel: shutdownCancel,
		versionCache:   drivers.NewBinaryVersionCacheWithTTL(binaryVersionCacheTTL),
	}
	app.initErr = app.initializeLocked()
	return app
}

func (a *App) lifecycleContext() context.Context {
	a.stateMu.RLock()
	ctx := a.shutdownCtx
	a.stateMu.RUnlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (a *App) startup(ctx context.Context) {
	a.stateMu.Lock()
	a.ctx = ctx
	if a.shutdownCancel != nil {
		a.shutdownCancel()
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	a.shutdownCtx, a.shutdownCancel = context.WithCancel(baseCtx)
	lifeCtx := a.shutdownCtx
	pm := a.pm
	paths := a.paths
	shareMgr := a.shareMgr
	a.stateMu.Unlock()

	if shareMgr != nil {
		shareMgr.SetCallbacks(
			func(st share.Status) {
				wailsRuntime.EventsEmit(ctx, "share:updated", st)
			},
			func(p share.DownloadProgress) {
				wailsRuntime.EventsEmit(ctx, "share:download-progress", p)
			},
		)
	}

	a.startSystemTray()
	a.ensureVisibleIfTrayUnavailable()

	wailsRuntime.OnFileDrop(ctx, func(x, y int, droppedPaths []string) {
		if len(droppedPaths) == 0 {
			return
		}
		wailsRuntime.EventsEmit(ctx, "havenamp:file-drop", droppedPaths)
	})

	go a.runPostStartupTasks(lifeCtx, pm, paths)
	go a.runUpdaterTempCleanup(lifeCtx, paths.LogsDir, defaultUpdaterCleanupDelay)
	go a.runAppearanceOrphanSweep(lifeCtx)
}

func (a *App) runUpdaterTempCleanup(ctx context.Context, logsDir string, delay time.Duration) {
	if a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		if ctx != nil {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		} else {
			<-timer.C
		}
	}
	if a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	if !a.updateMu.TryLock() {
		return
	}
	defer a.updateMu.Unlock()

	removed, err := updater.CleanupStaleStagingDirs(os.TempDir())
	logPath := filepath.Join(logsDir, updater.UpdaterLogFileName)
	if err != nil {
		_ = updater.AppendTransactionLog(logPath, "error", "startup_cleanup", err.Error())
	}
	if len(removed) > 0 {
		_ = updater.AppendTransactionLog(
			logPath,
			"info",
			"startup_cleanup",
			fmt.Sprintf("cleaned %d stale updater directories", len(removed)),
		)
	}
}

func (a *App) runPostStartupTasks(ctx context.Context, pm *core.ProcessManager, paths drivers.RuntimePaths) {
	if a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	shouldContinue := func() bool {
		a.opMu.Lock()
		defer a.opMu.Unlock()
		if a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
			return false
		}
		if pm != nil {
			_, _ = pm.CleanupOrphans()
		}
		_, _ = vhost.EnsureAdminerAssets(adminerDirForPaths(paths))
		_ = sys.HardenSensitiveRuntimePaths(paths.Root)
		return true
	}()
	if !shouldContinue || a.quitting.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	// Jalankan AutoStartServices setelah opMu dilepas karena StartAllServices juga mengunci opMu.
	if a.currentConfig().AutoStartServices {
		_, _ = a.StartAllServices()
		a.refreshTrayTooltip()
	}
}

func (a *App) beforeClose(ctx context.Context) bool {
	if a.quitting.Load() {
		return false
	}

	a.stateMu.Lock()
	shouldHide := a.cfg.MinimizeToTray && a.tray != nil
	hideFn := a.windowHideFn
	if shouldHide {
		if a.ctx == nil {
			a.ctx = ctx
		}
		a.windowHidden = true
	}
	a.stateMu.Unlock()

	if shouldHide {
		a.syncWindowVisibility()
		if hideFn != nil {
			hideFn(ctx)
		} else {
			wailsRuntime.WindowHide(ctx)
		}
		a.trimUIWorkingSetAsync()
		return true
	}
	return false
}

func (a *App) currentConfig() config.AppConfig {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.cfg.Clone()
}

func (a *App) trimUIWorkingSetAsync() bool {
	if a.quitting.Load() {
		return false
	}

	now := time.Now()
	a.stateMu.Lock()
	if !a.lastUITrimAt.IsZero() && now.Sub(a.lastUITrimAt) < uiTrimCooldown {
		a.stateMu.Unlock()
		return false
	}
	a.lastUITrimAt = now
	trimFn := a.trimUIWorkingSetFn
	a.stateMu.Unlock()

	if trimFn == nil {
		trimFn = core.TrimUIProcessTreeWorkingSet
	}
	rootPID := os.Getpid()
	go func() {
		if a.quitting.Load() {
			return
		}
		_ = trimFn(rootPID)
	}()
	return true
}

func (a *App) shutdown(ctx context.Context) {
	a.quitting.Store(true)

	a.stateMu.Lock()
	cancel := a.shutdownCancel
	tray := a.tray
	a.tray = nil
	a.stateMu.Unlock()

	if cancel != nil {
		cancel()
	}

	a.CancelProjectCreate()
	a.cancelDatabaseImport()
	a.cancelAllMobileBuilds()

	if tray != nil {
		tray.Close()
	}

	// Set closed=true dan hentikan worker aktif terlebih dahulu agar tidak deadlock
	// bila ToggleProjectQueueWorker/ToggleProjectDevServer sedang menahan opMu,
	// lalu sapu ulang di bawah opMu setelah StopAllServices.
	a.stopAllProjectQueueWorkers()
	a.stopAllProjectDevServers()
	a.stopAppLogcatSession()
	_, _ = a.StopAllServices()

	a.opMu.Lock()
	a.stopAllProjectQueueWorkers()
	a.stopAllProjectDevServers()
	a.opMu.Unlock()
}

// ShowWindow memunculkan kembali jendela utama HavenAMP dari System Tray atau kondisi minimize.
func (a *App) ShowWindow() {
	a.stateMu.Lock()
	ctx := a.ctx
	showFn := a.windowShowFn
	a.windowHidden = false
	a.stateMu.Unlock()

	if ctx == nil {
		return
	}
	if showFn != nil {
		showFn(ctx)
	} else {
		wailsRuntime.WindowUnminimise(ctx)
		wailsRuntime.WindowShow(ctx)
	}
	a.syncWindowVisibility()
}

func (a *App) initialStartHidden() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.initErr != nil || !a.cfg.StartMinimized {
		return false
	}
	a.windowHidden = true
	a.lastVisibilityHidden = true
	return true
}

func (a *App) ensureVisibleIfTrayUnavailable() bool {
	a.stateMu.RLock()
	stuckHidden := a.windowHidden && a.tray == nil
	a.stateMu.RUnlock()
	if !stuckHidden {
		return false
	}
	a.ShowWindow()
	return true
}

func (a *App) onDomReady(ctx context.Context) {
	a.stateMu.Lock()
	if ctx != nil && a.ctx == nil {
		a.ctx = ctx
	}
	emitCtx := a.ctx
	if emitCtx == nil {
		emitCtx = ctx
	}
	windowHidden := a.windowHidden
	visible := !windowHidden && !a.sessionLocked
	a.lastVisibilityHidden = !visible
	emitFn := a.emitEventFn
	a.stateMu.Unlock()

	if emitCtx != nil {
		if emitFn != nil {
			emitFn(emitCtx, "havenamp:window-visibility", map[string]bool{"visible": visible})
		} else {
			wailsRuntime.EventsEmit(emitCtx, "havenamp:window-visibility", map[string]bool{"visible": visible})
		}
	}
	if windowHidden {
		a.trimUIWorkingSetAsync()
	}
}

func (a *App) syncWindowVisibility() {
	a.stateMu.Lock()
	visible := !a.windowHidden && !a.sessionLocked
	hidden := !visible
	ctx := a.ctx
	emitFn := a.emitEventFn
	if ctx == nil || hidden == a.lastVisibilityHidden {
		a.stateMu.Unlock()
		return
	}
	a.lastVisibilityHidden = hidden
	a.stateMu.Unlock()

	if emitFn != nil {
		emitFn(ctx, "havenamp:window-visibility", map[string]bool{"visible": visible})
		return
	}
	wailsRuntime.EventsEmit(ctx, "havenamp:window-visibility", map[string]bool{"visible": visible})
}

func (a *App) setSessionLocked(locked bool) {
	a.stateMu.Lock()
	a.sessionLocked = locked
	a.stateMu.Unlock()
	a.syncWindowVisibility()
}

// QuitApp mengakhiri aplikasi sepenuhnya (melewati MinimizeToTray) dan memicu shutdown layanan.
func (a *App) QuitApp() {
	a.quitting.Store(true)

	a.stateMu.RLock()
	ctx := a.ctx
	a.stateMu.RUnlock()

	if ctx != nil {
		wailsRuntime.Quit(ctx)
	}
}

// SetMinimizeToTray mengubah dan menyimpan preferensi sembunyikan ke System Tray saat jendela ditutup.
func (a *App) SetMinimizeToTray(enabled bool) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	nextCfg := s.cfg
	nextCfg.MinimizeToTray = enabled
	cfgPath := filepath.Join(s.paths.Root, "config", "app.json")

	if err := config.Save(cfgPath, nextCfg); err != nil {
		return err
	}

	a.stateMu.Lock()
	a.cfg.MinimizeToTray = enabled
	a.stateMu.Unlock()
	return nil
}

func (a *App) initializeLocked() error {
	a.paths = drivers.NewRuntimePaths(a.runtimeRoot)
	a.appearanceMgr = appearance.NewManager(a.paths.DataDir)

	cfgPath := filepath.Join(a.paths.Root, "config", "app.json")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	a.cfg = cfg

	if a.pm == nil {
		pm, err := core.NewProcessManager(filepath.Join(a.paths.TmpDir, "pids.json"))
		if err != nil {
			return err
		}
		a.pm = pm
	}

	reg, err := vhost.NewRegistry(filepath.Join(a.paths.Root, "config", "projects.json"))
	if err != nil {
		return err
	}
	a.registry = reg

	sslDir := filepath.Join(a.paths.EtcDir, "ssl")
	sslMgr, err := ssl.NewManager(sslDir)
	if err != nil {
		return err
	}
	a.sslMgr = sslMgr

	a.shareMgr = share.NewManager(a.paths.BinDir, a.paths.LogsDir)
	a.shareMgr.SetEtcDir(a.paths.EtcDir)
	_ = a.shareMgr.SetProvider(a.cfg.ShareProvider)
	if a.cfg.HasNgrokAuthToken() {
		_ = a.shareMgr.SeedNgrokAuthToken(a.cfg.NgrokAuthToken())
	}

	if a.phpPools == nil {
		a.phpPools = drivers.NewPHPPoolManager(a.pm, a.paths)
	}
	a.mailpit = newMailpitDriver(a.pm, a.paths, a.cfg)
	if a.mailpitHTTPClient == nil {
		a.mailpitHTTPClient = newMailpitHTTPClient()
	}
	if a.queueMgr == nil {
		a.queueMgr = newQueueWorkerManager()
	}
	if a.devServerMgr == nil {
		a.devServerMgr = newDevServerManager()
	}

	prepared, err := a.preparePHPState(a.cfg, nil)
	if err != nil {
		return err
	}
	a.applyPreparedPHPStateLocked(prepared)
	return nil
}

func newMailpitDriver(pm *core.ProcessManager, paths drivers.RuntimePaths, cfg config.AppConfig) *drivers.MailpitDriver {
	return drivers.NewMailpitDriver(pm, drivers.MailpitConfig{
		Paths:       paths,
		SMTPPort:    cfg.MailpitSMTPPort,
		HTTPPort:    cfg.MailpitHTTPPort,
		StorageMode: cfg.MailpitStorageMode,
		MaxMessages: cfg.MailpitMaxMessages,
	})
}

func buildVHostGeneratorWithPorts(
	paths drivers.RuntimePaths,
	cfg config.AppConfig,
	mailpit drivers.ServiceDriver,
	sslMgr *ssl.Manager,
	globalPort int,
	versionPorts map[string]int,
) (*vhost.NginxGenerator, error) {
	return vhost.NewNginxGenerator(vhost.NginxGeneratorConfig{
		SitesEnabledDir:     paths.NginxSitesEnabledDir(),
		NginxConfDir:        paths.NginxConfDir(),
		SSLDir:              filepath.Join(paths.EtcDir, "ssl"),
		AdminerDir:          adminerDirForPaths(paths),
		AdminerDomain:       vhost.DefaultAdminerDomain,
		MailpitBinaryPath:   paths.MailpitBinary(),
		MailpitDomain:       vhost.DefaultMailpitDomain,
		MailpitHTTPPort:     cfg.MailpitHTTPPort,
		MailpitSSLEnabled:   isMailpitSSLActive(mailpit, sslMgr),
		HTTPPort:            cfg.Ports.HTTP,
		HTTPSPort:           cfg.Ports.HTTPS,
		GlobalFastCGIPort:   globalPort,
		VersionFastCGIPorts: versionPorts,
	})
}

func (a *App) rebuildVHostGeneratorWithPortsLocked(globalPort int, versionPorts map[string]int) error {
	gen, err := buildVHostGeneratorWithPorts(a.paths, a.cfg, a.mailpit, a.sslMgr, globalPort, versionPorts)
	if err != nil {
		return err
	}
	a.vhostGen = gen
	return nil
}

func phpDriverMatchesConfig(drv *drivers.PHPDriver, cfg config.AppConfig) bool {
	if drv == nil {
		return false
	}
	ports := drv.WorkerPorts()
	if len(ports) != config.EffectivePHPWorkers(cfg) {
		return false
	}
	if len(ports) > 0 && ports[0] != cfg.Ports.PHPCGIBase {
		return false
	}
	return true
}

func buildDriversForPHPState(
	pm *core.ProcessManager,
	paths drivers.RuntimePaths,
	cfg config.AppConfig,
	prevPHP *drivers.PHPDriver,
	phpPools *drivers.PHPPoolManager,
	versions []runtimecontrol.PHPVersionInfo,
	globalID string,
) (*drivers.PHPDriver, *drivers.NginxDriver, *drivers.MySQLDriver, *db.MySQLManager, *dbbackup.Manager) {
    effectiveWorkers := config.EffectivePHPWorkers(cfg)
    phpDrv := prevPHP
    if len(versions) > 0 && phpPools != nil {
        globalPort := 0
        if globalVer, err := runtimecontrol.ResolvePHPVersion(versions, globalID); err == nil {
            globalPort = globalVer.Port
        }
        phpPools.SyncDefinitions(
            versions,
            globalID,
            globalPort,
            effectiveWorkers,
            reservedCorePortsMap(cfg),
        )
        if drv := phpPools.GlobalDriver(globalID); drv != nil {
            phpDrv = drv
        }
    } else if !phpDriverMatchesConfig(phpDrv, cfg) {
        phpDrv = drivers.NewPHPDriver(pm, drivers.PHPConfig{
            Paths:       paths,
            BasePort:    cfg.Ports.PHPCGIBase,
            WorkerCount: effectiveWorkers,
        })
    }
    if phpDrv == nil {
        phpDrv = drivers.NewPHPDriver(pm, drivers.PHPConfig{
            Paths:       paths,
            BasePort:    cfg.Ports.PHPCGIBase,
            WorkerCount: effectiveWorkers,
        })
    }
    nginxDrv := drivers.NewNginxDriver(pm, drivers.NginxConfig{
        Paths:          paths,
        HTTPPort:       cfg.Ports.HTTP,
        HTTPSPort:      cfg.Ports.HTTPS,
        PHPWorkerPorts: phpDrv.WorkerPorts(),
    })
    mysqlDrv := drivers.NewMySQLDriver(pm, drivers.MySQLConfig{
        Paths:         paths,
        Port:          cfg.Ports.MySQL,
        MemoryProfile: cfg.MemoryProfile,
    })
    dbMgr := db.NewMySQLManager(db.MySQLManagerConfig{
        MySQLBinDir: resolveMySQLClientBinDir(paths),
        TempDir:     paths.TmpDir,
        Host:        "127.0.0.1",
        Port:        cfg.Ports.MySQL,
        User:        "root",
    })
    dbBackupMgr := dbbackup.NewManager(dbbackup.Config{
        BinDirs:      drivers.ResolveMySQLClientBinDirs(paths),
        SnapshotsDir: filepath.Join(paths.DataDir, "snapshots"),
        TempDir:      filepath.Join(paths.TmpDir, "dbbackup"),
        Host:         "127.0.0.1",
        Port:         cfg.Ports.MySQL,
        User:         "root",
    })
    return phpDrv, nginxDrv, mysqlDrv, dbMgr, dbBackupMgr
}

func resolveMySQLClientBinDir(paths drivers.RuntimePaths) string {
    return drivers.ResolveMySQLClientBinDir(paths)
}

func resolveMySQLClientCredentials(s appSnapshot) (host string, port int, user string, password string) {
    host = "127.0.0.1"
    port = s.cfg.Ports.MySQL
    user = "root"
    if s.dbMgr != nil {
        h, p, u, pw := s.dbMgr.ClientConfig()
        if strings.TrimSpace(h) != "" {
            host = h
        }
        if p > 0 {
            port = p
        }
        if strings.TrimSpace(u) != "" {
            user = u
        }
        password = pw
    }
    return host, port, user, password
}

// setTrayIcon menyematkan byte icon.ico ke App agar System Tray tetap memakai logo HavenAMP
// meski binary dijalankan secara portabel tanpa file icon.ico eksternal di sebelah executable.
func (a *App) setTrayIcon(data []byte) {
	a.stateMu.Lock()
	a.trayIconData = data
	a.stateMu.Unlock()
}

func (a *App) startSystemTray() {
	a.stateMu.RLock()
	rootDir := a.paths.Root
	iconData := a.trayIconData
	initErr := a.initErr
	nginx := a.nginx
	php := a.php
	mysql := a.mysql
	a.stateMu.RUnlock()

	iconPath := ""
	if len(iconData) == 0 {
		iconPath = findTrayIconPath(rootDir)
	}
	tooltip := "HavenAMP - Lingkungan Pengembangan Lokal"
	if initErr == nil {
		tooltip = formatTrayTooltip(nginx, php, mysql)
	}

	tray, err := sys.StartTray(sys.TrayConfig{
		Tooltip:      tooltip,
		IconData:     iconData,
		IconPath:     iconPath,
		OnShowWindow: a.ShowWindow,
		OnStartAll: func() {
			res, err := a.StartAllServices()
			if err != nil {
				a.emitStateNotice("err", err.Error())
				return
			}
			tone := "ok"
			if !res.Success {
				tone = "warn"
			}
			a.emitStateNotice(tone, res.Message)
		},
		OnStopAll: func() {
			res, err := a.StopAllServices()
			if err != nil {
				a.emitStateNotice("err", err.Error())
				return
			}
			a.emitStateNotice("ok", res.Message)
		},
		OnOpenTerminal: func() {
			_ = a.OpenTerminal()
		},
		OnOpenRuntime: func() {
			_ = a.OpenRuntimeFolder()
		},
		OnQuit:              a.QuitApp,
		OnSessionLockChange: a.setSessionLocked,
	})
	if err != nil {
		return
	}

	a.stateMu.Lock()
	a.tray = tray
	a.stateMu.Unlock()
}

func (a *App) emitStateNotice(tone string, message string) {
	a.stateMu.RLock()
	ctx := a.ctx
	a.stateMu.RUnlock()

	if ctx == nil {
		return
	}
	wailsRuntime.EventsEmit(ctx, "havenamp:state-changed", map[string]string{
		"tone":    tone,
		"message": message,
	})
}

func formatTrayTooltip(nginx *drivers.NginxDriver, php *drivers.PHPDriver, mysql *drivers.MySQLDriver) string {
	running := 0
	for _, drv := range []drivers.ServiceDriver{nginx, php, mysql} {
		if drv != nil && drv.Status().Running {
			running++
		}
	}
	if running > 0 {
		return fmt.Sprintf("HavenAMP - %d dari 3 layanan aktif", running)
	}
	return "HavenAMP - Semua layanan berhenti"
}

func (a *App) refreshTrayTooltip() {
	a.stateMu.RLock()
	tray := a.tray
	initErr := a.initErr
	nginx := a.nginx
	php := a.php
	mysql := a.mysql
	a.stateMu.RUnlock()

	if tray == nil || initErr != nil {
		return
	}
	_ = tray.UpdateTooltip(formatTrayTooltip(nginx, php, mysql))
}

// GetDashboardState mengembalikan kondisi terbaru seluruh layanan dan kesiapan runtime.
func (a *App) GetDashboardState() (DashboardState, error) {
	s, err := a.snapshot()
	if err != nil {
		return DashboardState{}, err
	}
	paths, cfg, nginx, php, mysql, registry, verCache := s.paths, s.cfg, s.nginx, s.php, s.mysql, s.registry, s.versionCache

	nginxSt := nginx.Status()
	var phpSt drivers.ServiceStatus
	if s.phpPools != nil {
		phpSt = s.phpPools.CombinedStatus(php)
	} else {
		phpSt = php.Status()
	}
	mysqlSt := mysql.Status()

	var needNginxVer, needMySQLVer bool
	if nginxSt.Installed && verCache != nil {
		if v, ok := verCache.Lookup(paths.NginxBinary()); ok {
			nginxSt.Version = v
		} else {
			needNginxVer = true
		}
	}
	if phpSt.Installed {
		if s.globalPHPVersion != "" || s.globalPHPPort > 0 {
			if s.globalPHPVersion != "" {
				phpSt.Version = s.globalPHPVersion
			} else {
				phpSt.Version = strings.TrimPrefix(cfg.ActivePHPVersion, "php-")
			}
			if s.globalPHPPort > 0 {
				phpSt.Port = s.globalPHPPort
			}
		} else {
			phpSt.Version = strings.TrimPrefix(cfg.ActivePHPVersion, "php-")
			if s.phpDiscoveryCheckedAt.IsZero() || time.Since(s.phpDiscoveryCheckedAt) >= phpDiscoveryNegativeTTL {
				if versions, _ := discoverPHPVersionsForSnapshot(s); len(versions) > 0 {
					if globalVer, verErr := runtimecontrol.ResolvePHPVersion(versions, ""); verErr == nil {
						if globalVer.Version != "" {
							phpSt.Version = globalVer.Version
						}
						if globalVer.Port > 0 {
							phpSt.Port = globalVer.Port
						}
						a.stateMu.Lock()
						a.globalPHPVersion = globalVer.Version
						a.globalPHPPort = globalVer.Port
						a.phpDiscoveryCheckedAt = time.Time{}
						a.stateMu.Unlock()
					}
				} else {
					a.stateMu.Lock()
					a.phpDiscoveryCheckedAt = time.Now()
					a.stateMu.Unlock()
				}
			}
		}
	}
	if mysqlSt.Installed && verCache != nil {
		if v, ok := verCache.Lookup(paths.MySQLBinary()); ok {
			mysqlSt.Version = v
		} else {
			needMySQLVer = true
		}
	}
	if needNginxVer || needMySQLVer {
		a.warmBinaryVersionsAsync(paths, needNginxVer, needMySQLVer)
	}

	if nginxSt.Running && len(nginxSt.PIDs) > 0 {
		nginxPIDs := core.ExpandProcessTreePIDsByName(nginxSt.PIDs, []string{"nginx.exe"})
		nginxSt.MemoryMB = sumProcessWorkingSetMB(true, nginxPIDs)
	}
	phpSt.MemoryMB = sumProcessWorkingSetMB(phpSt.Running, phpSt.PIDs)
	mysqlSt.MemoryMB = sumProcessWorkingSetMB(mysqlSt.Running, mysqlSt.PIDs)

	services := []drivers.ServiceStatus{
		nginxSt,
		phpSt,
		mysqlSt,
	}

	missing := make([]string, 0, 3)
	for _, st := range services {
		if !st.Installed {
			missing = append(missing, st.ID)
		}
	}

	return DashboardState{
		RuntimeRoot:     paths.Root,
		AppVersion:      config.AppVersion,
		Config:          cfg,
		Services:        services,
		ProjectCount:    registry.Count(),
		MissingBinaries: missing,
		HelperAvailable: a.cachedHostsHelperPath(paths.BinDir) != "",
		Ready:           len(missing) == 0,
	}, nil
}

// RunFirstTimeSetup mengeksekusi inisialisasi otomatis (struktur folder, PHP junction,
// ekstensi php.ini standar, Nginx, MySQL, vhost Adminer, dan sinkronisasi User PATH).
func (a *App) RunFirstTimeSetup() (setup.Report, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return setup.Report{}, err
	}
	runtimeRoot, registry, prevPHP := s.paths.Root, s.registry, s.php

	report, err := setup.Run(setup.Options{
		RuntimeRoot: runtimeRoot,
	})
	if err != nil {
		return report, err
	}

	if prevPHP != nil && !phpDriverMatchesConfig(prevPHP, report.Config) {
		_ = prevPHP.Stop()
	}

	prepared, prepErr := a.preparePHPState(report.Config, nil)

	a.stateMu.Lock()
	if prepErr == nil {
		a.applyPreparedPHPStateLocked(prepared)
	} else {
		a.cfg = report.Config.Clone()
	}
	vhostGen := a.vhostGen
	a.stateMu.Unlock()
	if a.versionCache != nil {
		a.versionCache.Reset()
	}
    a.invalidateDiscoveryCaches()
    a.invalidateDiagnosticsCache()

	setup.InvalidateRuntimeSizeCache()

	if vhostGen != nil && registry != nil {
		_, _ = vhostGen.SyncAll(registry.List())
	}
	return report, nil
}

// StartAllServices menyalakan PHP pool, Nginx, dan MySQL secara paralel untuk layanan yang terpasang.
func (a *App) StartAllServices() (ActionResult, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return ActionResult{Success: false, Message: "Aplikasi sedang ditutup"}, errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}
	vhostGen, registry := s.vhostGen, s.registry
	skipMySQL := s.cfg.SkipMySQLOnStartAll
	ordered := []drivers.ServiceDriver{s.php, s.nginx, s.mysql}
	if skipMySQL {
		ordered = []drivers.ServiceDriver{s.php, s.nginx}
	}

	if vhostGen != nil && registry != nil {
		_, _ = vhostGen.SyncAll(registry.List())
	}

	startedFlags := make([]bool, len(ordered))
	slotWarnings := make([]string, len(ordered))
	slotErrs := make([]error, len(ordered))

	var wg sync.WaitGroup
	wg.Add(len(ordered))
	for i, drv := range ordered {
		go func(idx int, d drivers.ServiceDriver) {
			defer wg.Done()
			if drv.ID() == "php" {
				if !d.IsInstalled() {
					slotWarnings[idx] = fmt.Sprintf("%s dilewati karena binary belum terpasang", d.DisplayName())
					return
				}
				if err := startPHPPoolsForSnapshot(s); err != nil {
					slotErrs[idx] = err
					slotWarnings[idx] = fmt.Sprintf("%s gagal menyala: %v", d.DisplayName(), err)
					return
				}
				startedFlags[idx] = true
				return
			}
			if !d.IsInstalled() {
				slotWarnings[idx] = fmt.Sprintf("%s dilewati karena binary belum terpasang", d.DisplayName())
				return
			}
			if err := d.Start(); err != nil {
				slotErrs[idx] = err
				slotWarnings[idx] = fmt.Sprintf("%s gagal menyala: %v", d.DisplayName(), err)
				return
			}
			startedFlags[idx] = true
		}(i, drv)
	}
	wg.Wait()
	a.emitPortConflicts(slotErrs...)

	warnings := make([]string, 0, len(ordered))
	startedCount := 0
	for i := range ordered {
		if startedFlags[i] {
			startedCount++
		}
		if slotWarnings[i] != "" {
			warnings = append(warnings, slotWarnings[i])
		}
	}

	a.refreshTrayTooltip()
	return formatStartAllResult(startedCount, warnings, skipMySQL), nil
}

func formatStartAllResult(startedCount int, warnings []string, skipMySQL bool) ActionResult {
	if startedCount == 0 && len(warnings) > 0 {
		return ActionResult{
			Success:  false,
			Message:  "Belum ada layanan yang berhasil menyala",
			Warnings: warnings,
		}
	}

	if len(warnings) > 0 {
		msg := fmt.Sprintf("%d layanan aktif dengan beberapa peringatan", startedCount)
		if skipMySQL {
			msg = fmt.Sprintf("%d layanan aktif dengan beberapa peringatan (MySQL mode on-demand)", startedCount)
		}
		return ActionResult{
			Success:  false,
			Message:  msg,
			Warnings: warnings,
		}
	}

	msg := fmt.Sprintf("%d layanan aktif dan siap digunakan", startedCount)
	if skipMySQL {
		msg = fmt.Sprintf("%d layanan aktif (MySQL dilewati — mode on-demand)", startedCount)
	}
	return ActionResult{
		Success:  true,
		Message:  msg,
		Warnings: warnings,
	}
}

// StopAllServices mematikan tunnel aktif, Nginx, PHP pool, dan MySQL secara paralel lalu menyapu proses tersisa.
func (a *App) StopAllServices() (ActionResult, error) {
	a.cancelDatabaseImport()
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return ActionResult{}, err
	}
	shareMgr := s.shareMgr
	ordered := make([]drivers.ServiceDriver, 0, 4)
	ordered = append(ordered, s.nginx, s.php, s.mysql)
	if s.mailpit != nil {
		ordered = append(ordered, s.mailpit)
	}
	pm := s.pm

	slotWarnings := make([]string, 1+len(ordered))
	var wg sync.WaitGroup
	wg.Add(len(ordered))
	if shareMgr != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := shareMgr.StopAll(); err != nil {
				slotWarnings[0] = fmt.Sprintf("Public Share Tunnel: %v", err)
			}
		}()
	}
	for i, drv := range ordered {
		go func(idx int, d drivers.ServiceDriver) {
			defer wg.Done()
			if d == nil {
				return
			}
			if d.ID() == "php" {
				if err := stopPHPPoolsForSnapshot(s); err != nil {
					slotWarnings[1+idx] = fmt.Sprintf("%s: %v", d.DisplayName(), err)
				}
				return
			}
			if err := d.Stop(); err != nil {
				slotWarnings[1+idx] = fmt.Sprintf("%s: %v", d.DisplayName(), err)
			}
		}(i, drv)
	}
	wg.Wait()

	warnings := make([]string, 0, len(slotWarnings)+1)
	for _, w := range slotWarnings {
		if w != "" {
			warnings = append(warnings, w)
		}
	}

	if pm != nil {
		if err := pm.StopAll(serviceStopTimeout); err != nil {
			warnings = append(warnings, err.Error())
		}
	}

	a.refreshTrayTooltip()

	return ActionResult{
		Success:  len(warnings) == 0,
		Message:  "Seluruh layanan telah dihentikan",
		Warnings: warnings,
	}, nil
}

// StartService menyalakan satu layanan spesifik (nginx, php, mysql, atau mailpit).
func (a *App) StartService(serviceID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	a.stateMu.RLock()
	drv, err := a.getDriverLocked(serviceID)
	a.stateMu.RUnlock()
	if err != nil {
		return err
	}

	if serviceID == "nginx" && s.vhostGen != nil && s.registry != nil {
		_, _ = s.vhostGen.SyncAll(s.registry.List())
	}
	if serviceID == "php" {
		err = startPHPPoolsForSnapshot(s)
	} else {
		err = drv.Start()
	}
	if err != nil {
		a.emitPortConflictIfAny(err)
	}

	a.refreshTrayTooltip()
	return err
}

// StopService menghentikan satu layanan spesifik.
func (a *App) StopService(serviceID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	a.stateMu.RLock()
	drv, err := a.getDriverLocked(serviceID)
	a.stateMu.RUnlock()
	if err != nil {
		return err
	}

	if serviceID == "mysql" {
		if a.dbCloneActive.Load() > 0 && !a.quitting.Load() {
			return errors.New("tidak dapat menghentikan MySQL saat duplikasi database sedang berlangsung")
		}
		a.cancelDatabaseImport()
	}
	if serviceID == "php" {
		err = stopPHPPoolsForSnapshot(s)
	} else {
		err = drv.Stop()
	}

	a.refreshTrayTooltip()
	return err
}

// ReloadService memuat ulang satu layanan spesifik tanpa mengganggu layanan lain.
func (a *App) ReloadService(serviceID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	if a.quitting.Load() {
		return errors.New("aplikasi sedang ditutup")
	}

	s, err := a.snapshot()
	if err != nil {
		return err
	}
	a.stateMu.RLock()
	drv, err := a.getDriverLocked(serviceID)
	a.stateMu.RUnlock()
	if err != nil {
		return err
	}
	if serviceID == "nginx" && s.vhostGen != nil && s.registry != nil {
		_, _ = s.vhostGen.SyncAll(s.registry.List())
	}
	if serviceID == "php" {
		return reloadPHPPoolsForSnapshot(s)
	}
	return drv.Reload()
}

func (a *App) getDriverLocked(serviceID string) (drivers.ServiceDriver, error) {
	if a.initErr != nil {
		return nil, a.initErr
	}

	switch serviceID {
	case "nginx":
		return a.nginx, nil
	case "php":
		return a.php, nil
	case "mysql":
		return a.mysql, nil
	case "mailpit":
		if a.mailpit == nil {
			return nil, fmt.Errorf("layanan %q belum diinisialisasi", serviceID)
		}
		return a.mailpit, nil
	default:
		return nil, fmt.Errorf("layanan %q tidak dikenali", serviceID)
	}
}

func resolveRuntimeRoot() string {
	exePath, _ := os.Executable()
	cwd, _ := os.Getwd()
	return resolveRuntimeRootFrom(exePath, cwd)
}

func resolveRuntimeRootFrom(exePath, cwd string) string {
	if strings.TrimSpace(exePath) != "" {
		exeRuntime := filepath.Join(filepath.Dir(exePath), "runtime")
		if info, statErr := os.Stat(exeRuntime); statErr == nil && info.IsDir() {
			return exeRuntime
		}
	}

	if strings.TrimSpace(cwd) != "" {
		devRuntime := filepath.Join(cwd, "runtime")
		if info, statErr := os.Stat(devRuntime); statErr == nil && info.IsDir() {
			return devRuntime
		}
	}

	if strings.TrimSpace(exePath) != "" {
		return filepath.Join(filepath.Dir(exePath), "runtime")
	}

	return "runtime"
}

func (a *App) invalidateDiscoveryCaches() {
	drivers.InvalidateInstalledCache()
	a.stateMu.Lock()
	a.hostsHelperPath = ""
	a.hostsHelperCheckedAt = time.Time{}
	a.phpDiscoveryCheckedAt = time.Time{}
	a.stateMu.Unlock()
}

func (a *App) cachedHostsHelperPath(binDir string) string {
	now := time.Now()
	a.stateMu.RLock()
	cached := a.hostsHelperPath
	checkedAt := a.hostsHelperCheckedAt
	a.stateMu.RUnlock()
	if cached != "" {
		return cached
	}
	if !checkedAt.IsZero() && now.Sub(checkedAt) < hostsHelperNegativeTTL {
		return ""
	}

	found := findHostsHelperPath(binDir)
	a.stateMu.Lock()
	if found != "" {
		a.hostsHelperPath = found
		a.hostsHelperCheckedAt = time.Time{}
	} else {
		a.hostsHelperCheckedAt = now
	}
	a.stateMu.Unlock()
	return found
}

func findHostsHelperPath(binDir string) string {
	candidates := make([]string, 0, 3)
	if exePath, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exePath), "havenamp-hosts.exe"))
	}
	candidates = append(candidates, filepath.Join(binDir, "havenamp-hosts.exe"))
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "build", "bin", "havenamp-hosts.exe"))
	}

	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func findTrayIconPath(rootDir string) string {
	candidates := make([]string, 0, 3)
	if exePath, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exePath), "icon.ico"))
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "build", "windows", "icon.ico"))
	}
	candidates = append(candidates, filepath.Join(rootDir, "icon.ico"))

	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func (a *App) wailsContext() (context.Context, error) {
	a.stateMu.RLock()
	ctx := a.ctx
	a.stateMu.RUnlock()
	if ctx == nil {
		return nil, errors.New("konteks jendela Wails belum siap")
	}
	return ctx, nil
}

func sumProcessWorkingSetMB(running bool, pids []int) float64 {
	if !running || len(pids) == 0 {
		return 0
	}
	var total float64
	for _, pid := range pids {
		total += core.GetProcessWorkingSetMB(pid)
	}
	return math.Round(total*10) / 10
}

func (a *App) ownServicePIDs(nginx *drivers.NginxDriver, php *drivers.PHPDriver, mysql *drivers.MySQLDriver) map[int]bool {
	pids := make(map[int]bool)
	if nginx != nil {
		for _, pid := range nginx.Status().PIDs {
			if pid > 0 {
				pids[pid] = true
			}
		}
	}
	if php != nil {
		for _, pid := range php.Status().PIDs {
			if pid > 0 {
				pids[pid] = true
			}
		}
	}
	a.stateMu.RLock()
	phpPools := a.phpPools
	mailpit := a.mailpit
	a.stateMu.RUnlock()
	if phpPools != nil {
		for _, pid := range phpPools.AllPIDs() {
			if pid > 0 {
				pids[pid] = true
			}
		}
	}
	if mysql != nil {
		for _, pid := range mysql.Status().PIDs {
			if pid > 0 {
				pids[pid] = true
			}
		}
	}
	if mailpit != nil {
		for _, pid := range mailpit.Status().PIDs {
			if pid > 0 {
				pids[pid] = true
			}
		}
	}
	return pids
}

func (a *App) emitPortConflictIfAny(err error) {
	a.emitPortConflicts(err)
}

func (a *App) emitPortConflicts(errs ...error) {
	var infos []core.PortConflictInfo
	needSuggest := false
	for _, err := range errs {
		if err == nil {
			continue
		}
		var pce *core.PortConflictError
		if errors.As(err, &pce) {
			infos = append(infos, pce.Info)
			if pce.Info.SuggestedPort == 0 {
				needSuggest = true
			}
		}
	}
	if len(infos) == 0 {
		return
	}
	a.stateMu.RLock()
	ctx := a.ctx
	cfg := a.cfg
	paths := a.paths
	php := a.php
	nginx := a.nginx
	mysql := a.mysql
	a.stateMu.RUnlock()
	if ctx == nil {
		return
	}

	if needSuggest {
		var phpPorts []int
		if php != nil {
			phpPorts = php.WorkerPorts()
		}
		if conflicts, detErr := core.DetectPortConflictsWithRuntime(
			cfg.Ports.HTTP,
			cfg.Ports.HTTPS,
			cfg.Ports.MySQL,
			false,
			phpPorts,
			a.ownServicePIDs(nginx, php, mysql),
			core.DefaultRuntimeBinDirs(paths.BinDir),
			nil,
		); detErr == nil {
			for i := range infos {
				if infos[i].SuggestedPort != 0 {
					continue
				}
				for _, c := range conflicts {
					if c.Port == infos[i].Port {
						infos[i].SuggestedPort = c.SuggestedPort
						break
					}
				}
			}
		}
	}
	wailsRuntime.EventsEmit(ctx, "havenamp:port-conflict", infos)
}

func (a *App) warmBinaryVersionsAsync(paths drivers.RuntimePaths, nginx, mysql bool) {
	verCache := a.versionCache
	if verCache == nil || a.quitting.Load() {
		return
	}
	if !a.versionWarmMu.TryLock() {
		return
	}
	go func() {
		defer a.versionWarmMu.Unlock()
		changed := false
		if nginx && verCache.Resolve(paths.NginxBinary(), "-v") != "" {
			changed = true
		}
		if mysql && verCache.Resolve(paths.MySQLBinary(), "--version") != "" {
			changed = true
		}
		if changed && !a.quitting.Load() {
			a.emitStateNotice("ok", "")
		}
	}()
}
