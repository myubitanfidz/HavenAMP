# HavenAMP v1.13.0 — Repo Map

Stack: Go 1.27.5 + Wails v2.17.1 + React 19.1 + TypeScript 5.6 + Vite 7 (Windows portable local web server).

## Directory Tree (max depth 3)
```text
.
├── main.go                          # Wails entrypoint
├── app.go                           # App struct, lifecycle, tray, dashboard hot-path
├── app_services.go                  # Service lifecycle (Start/Stop/Reload), SSL, tunnel share IPC
├── app_projects.go                  # VHost/proxy CRUD, hosts sync, terminal, Full .env sync IPC
├── app_appearance.go                # Custom background & panel opacity IPC
├── app_dbbackup.go                  # Atomic .sql.gz snapshots & safe pre-restore backup
├── app_db_import.go                 # Single-session streaming .sql/.sql.gz import IPC & cancel
├── app_db_ports.go                  # MySQL DB ops, Adminer, port conflicts & safe port switch IPC
├── app_devices.go                   # On-demand Android devices, AVD, Wi-Fi ADB, scrcpy, Run/Build APK, Port Bridge, Root CA IPC
├── app_devserver.go                 # On-demand proxy Dev Server lifecycle under Windows Job Object (0 MB idle)
├── app_diagnostics.go               # System diagnostics & targeted self-heal IPC
├── app_lan.go                       # On-demand Wi-Fi LAN (sslip.io) & Private Firewall IPC
├── app_logcat.go                    # Single-session on-demand App Logcat (adb logcat --pid) IPC
├── app_logs.go                      # On-demand log disk usage scan & safe clear IPC
├── app_mailpit.go                   # Local Mailpit lifecycle, status, multi-inbox + OTP extract, Open/Clear IPC
├── app_php_extensions.go            # Per-version php.ini extension inspection, atomic toggle/reset & pool restart IPC
├── app_phpversions.go               # Multi-PHP version discovery & global/per-domain switching
├── app_queue.go                     # On-demand Laravel Queue Worker under Windows Job Object (0 MB idle)
├── app_runtimecontrol.go            # Nginx config pre-validation (nginx -t) IPC
├── app_runtime_actions.go           # ZIP installer, PHP quick config/modules, explorer & log reader IPC
├── app_settings.go                  # AppConfig, php.ini quick config, PATH, tray
├── app_updater.go                   # GitHub Releases auto-updater with SHA-256 verification
├── build.ps1                        # Quality gates (vet/race/tsc/node --test), build, Core/Full ZIP packaging
├── wails.json                       # Wails v2 project config
├── cmd/havenamp-hosts/main.go       # UAC-elevated helper for Windows hosts & Root CA
├── internal/
│   ├── appearance/                  # Custom media storage & contrast presets
│   ├── composer/                    # Portable composer.phar management & execution
│   ├── config/                      # AppConfig JSON load/save, project type & port/proxy/Mailpit validation
│   ├── core/                        # Process supervisor, Job Object, RingBuffer, fs/DB-name/OS helpers, port/LAN/Firewall/UAC, logs
│   ├── db/                          # MySQL CLI wrapper (list/create/drop/export/streaming clone)
│   ├── dbbackup/                    # Gzipped database snapshot & safe restore engine
│   ├── diagnostics/                 # Diagnostic checks, system process guards & self-heal engine
│   ├── drivers/                     # Nginx, PHP-CGI, canonical php_extensions (+ ResetToDefault), MySQL, Mailpit, Dev Server, android_tools + android_adb
│   ├── installer/                   # Module ZIP extractor & SHA-256 Mailpit release installer
│   ├── project/                     # Project scaffolding & .env MAIL_*/Laravel patching
│   ├── runtimecontrol/              # Multi-PHP version discovery & nginx -t validation
│   ├── setup/                       # First-run setup & health report
│   ├── share/                       # Cloudflare Quick Tunnel & ngrok supervisor
│   ├── ssl/                         # Local Root CA & per-domain cert generator (incl. sslip.io SANs)
│   ├── sys/                         # System tray, php.ini quick config, devtools, junction, PATH, ACL
│   ├── updater/                     # Release check, streaming SHA-256 verify, atomic apply
│   └── vhost/                       # Registry (incl. lanAccess), Nginx PHP/proxy/LAN vhosts + default reject, hosts, Adminer
└── frontend/
    ├── package.json                 # React 19, Vite 7, TS 5.6 (version synced with build.ps1)
    ├── vite.config.ts               # ES2022 target, esbuild strip, react-vendor manualChunks
    ├── tests/*.test.mjs             # Node native unit tests for pure TS helpers
    ├── wailsjs/                     # Generated Wails Go bindings (130 *App methods)
    └── src/
        ├── main.tsx, App.tsx        # Root shell & lazy-loaded views
        ├── lib/                     # wailsBridge.ts, wailsNormalizers.ts, dialogHelpers.ts, useProjectMobileActions.ts + pure helpers
        ├── types/                   # TypeScript IPC contracts (havenamp.ts, runtimeControl.ts, etc.)
        ├── styles/                  # Modular global (tokens/layout/components) + per-view/modal CSS chunks
        ├── components/              # ProjectCard, ShareTunnelBar, ProjectOutputDrawer, Sidebar, DiagnosticsView, modals, ToastHost
        └── views/                   # HomeView, ProjectsView, DatabaseView, MailpitView, DevicesView, LogsPortsView, ModulesView, SettingsView
```

## Entry Points & Contracts
- Backend: `main.go` -> `NewApp()` in `app.go`; 130 exported `App` methods synced to `frontend/wailsjs/go/main/App.d.ts` and `frontend/src/lib/wailsBridge.ts`.
- UAC Helper: `cmd/havenamp-hosts/main.go` -> invoked elevated by `internal/vhost/uac_runner.go`.
- Frontend: `frontend/src/main.tsx` -> `frontend/src/App.tsx`.

## Verification Commands
- Go vet & race tests: `go vet ./...` ; `go test -race -count=1 -p 4 ./...`
- Dashboard benchmark: `go test -run '^$' -bench 'BenchmarkGetDashboardState' -benchmem .`
- Frontend checks & build: `cd frontend; npx tsc --noEmit; npm run build` ; `node --test "frontend/tests/*.test.mjs"`
- Release build: `.\build.ps1` (runs full Stage `[1/4]` quality gates when `-SkipTests` is off)
