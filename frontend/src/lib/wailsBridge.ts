import type {
  AppearanceSettings,
  AppearanceSettingsInput,
} from "../types/appearance";
import type {
  DatabaseRestoreResult,
  DatabaseSnapshotInfo,
} from "../types/dbbackup";
import type {
  DiagnosticCheckID,
  DiagnosticHealResult,
  DiagnosticReport,
} from "../types/diagnostics";
import type {
  DomainPHPVersionResult,
  NginxValidationResult,
  PHPExtensionsResetResult,
  PHPVersionSwitchResult,
  PHPVersionsOverview,
} from "../types/runtimeControl";
import type {
  ActionResult,
  AppConfig,
  AppLogcatSnapshot,
  CreateProjectRequest,
  CreateProjectResult,
  DashboardState,
  DatabaseImportStatus,
  DatabaseInfo,
  DatabaseOverview,
  HealthReport,
  LANNetworkState,
  LogCategoryId,
  LogCleanResult,
  LogContent,
  LogDiskUsageReport,
  LogSource,
  LogcatFilter,
  MailpitStatus,
  MobileDevicesState,
  MobileRunResult,
  ModulesState,
  PHPExtensionsReport,
  PHPQuickConfig,
  PortConflictInfo,
  PortStatus,
  Project,
  ProjectDevServerStatus,
  ProjectMobileInfo,
  ProjectQueueStatus,
  ProjectSyncResult,
  SSLStatus,
  SettingsPayload,
  SettingsResult,
  SetupReport,
  ShareProvider,
  ShareStatus,
  TunnelInfo,
  UpdateApplyResult,
  UpdateCheckResult,
  ZipInstallResult,
  ZipPackageInfo,
} from "../types/havenamp";
import { DEFAULT_MAILPIT_RELEASE_URL } from "./mailpitHelpers";
import {
  normalizeActionResult,
  normalizeAppLogcatSnapshot,
  normalizeDatabaseImportStatus,
  normalizeLANNetworkState,
  normalizeLogCleanResult,
  normalizeLogDiskUsageReport,
  normalizeLogcatFilter,
  normalizeMailpitStatus,
  normalizeMobileDevicesState,
  normalizeMobileRunResult,
  normalizePHPExtensionsReport,
  normalizePHPVersionsOverview,
  normalizeProjectDevServerStatuses,
  normalizeProjectMobileInfos,
  normalizeProjectQueueStatuses,
} from "./wailsNormalizers";

interface WailsAppBindings {
  GetDashboardState(): Promise<DashboardState>;
  CheckForUpdates(): Promise<UpdateCheckResult>;
  ApplyUpdateAsset(assetName: string, downloadUrl: string): Promise<UpdateApplyResult>;
  RunFirstTimeSetup(): Promise<SetupReport>;
  RunDiagnostics(): Promise<DiagnosticReport>;
  RunDiagnosticSelfHeal(checkId: DiagnosticCheckID): Promise<DiagnosticHealResult>;
  ValidateNginxConfig(): Promise<NginxValidationResult>;
  GetPHPVersions(): Promise<PHPVersionsOverview>;
  SetGlobalPHPVersion(versionId: string): Promise<PHPVersionSwitchResult>;
  SetDomainPHPVersion(projectId: string, versionId: string): Promise<DomainPHPVersionResult>;
  ResetPHPExtensionsToDefaultForVersion(versionId: string): Promise<PHPExtensionsResetResult>;
  GetPHPExtensions(phpVersion: string): Promise<PHPExtensionsReport>;
  TogglePHPVersionExtension(
    phpVersion: string,
    name: string,
    enabled: boolean
  ): Promise<ActionResult>;
  StartAllServices(): Promise<ActionResult>;
  StopAllServices(): Promise<ActionResult>;
  StartService(serviceId: string): Promise<void>;
  StopService(serviceId: string): Promise<void>;
  ReloadService(serviceId: string): Promise<void>;
  SetMinimizeToTray(enabled: boolean): Promise<void>;
  QuitApp(): Promise<void>;
  GetSettings(): Promise<AppConfig>;
  UpdateSettings(payload: SettingsPayload): Promise<SettingsResult>;
  ResetDefaultSettings(): Promise<SettingsResult>;
  RunHealthCheck(): Promise<HealthReport>;
  GetShareStatus(): Promise<ShareStatus>;
  SetShareProvider(provider: ShareProvider): Promise<ShareStatus>;
  DownloadCloudflared(): Promise<ShareStatus>;
  DownloadNgrok(): Promise<ShareStatus>;
  SaveNgrokAuthToken(token: string): Promise<ShareStatus>;
  StartProjectShare(projectId: string): Promise<TunnelInfo>;
  StartProjectShareWithProvider(projectId: string, provider: ShareProvider): Promise<TunnelInfo>;
  StopProjectShare(projectId: string): Promise<void>;
  StopAllShares(): Promise<void>;
  OpenExternalURL(rawUrl: string): Promise<void>;
  GetSSLStatus(): Promise<SSLStatus>;
  TrustLocalRootCA(): Promise<SSLStatus>;
  ToggleProjectSSL(id: string, enabled: boolean): Promise<ProjectSyncResult>;
  ListProjects(): Promise<Project[]>;
  PickFolderDialog(title: string): Promise<string>;
  PickZipFileDialog(title: string): Promise<string>;
  SaveSQLFileDialog(defaultFilename: string): Promise<string>;
  InspectBinaryZip(zipPath: string): Promise<ZipPackageInfo>;
  InstallBinaryZip(zipPath: string, activateAfterInstall: boolean): Promise<ZipInstallResult>;
  AddProject(rootPath: string, customDomain: string): Promise<ProjectSyncResult>;
  AddProxyProject(
    rootPath: string,
    customDomain: string,
    proxyPort: number
  ): Promise<ProjectSyncResult>;
  UpdateProjectProxyPort(projectId: string, proxyPort: number): Promise<ActionResult>;
  RelocateProject(id: string, newRootPath: string): Promise<ProjectSyncResult>;
  RemoveProject(id: string): Promise<ProjectSyncResult>;
  SyncAllVHostsAndHosts(): Promise<ProjectSyncResult>;
  OpenProjectInBrowser(domain: string): Promise<void>;
  OpenAdminer(): Promise<ActionResult>;
  ListDatabases(): Promise<DatabaseInfo[]>;
  CreateDatabase(name: string): Promise<void>;
  DropDatabase(name: string): Promise<void>;
  ImportDatabaseSQL(dbName: string, filePath: string): Promise<ActionResult>;
  PickSQLDumpFile(): Promise<ActionResult>;
  CancelDatabaseImport(): Promise<ActionResult>;
  GetDatabaseImportStatus(): Promise<DatabaseImportStatus>;
  GetLogDiskUsage(): Promise<LogDiskUsageReport>;
  ClearHavenAMPLogs(categories: LogCategoryId[]): Promise<LogCleanResult>;
  ExportDatabaseSQL(dbName: string, outFilePath: string): Promise<void>;
  DuplicateDatabase(sourceName: string, targetName: string): Promise<ActionResult>;
  OpenFolderInExplorer(path: string): Promise<void>;
  OpenRuntimeFolder(): Promise<void>;
  OpenTerminal(): Promise<void>;
  GetDatabaseInfo(): Promise<DatabaseOverview>;
  GetModulesState(): Promise<ModulesState>;
  SwitchPHPVersion(versionName: string): Promise<void>;
  TogglePHPExtension(extName: string, enabled: boolean): Promise<void>;
  GetLogSources(): Promise<LogSource[]>;
  ReadLog(sourceId: string, maxLines: number): Promise<LogContent>;
  ClearLog(sourceId: string): Promise<void>;
  InspectCorePorts(): Promise<PortStatus[]>;
  OpenProjectTerminal(projectId: string): Promise<ActionResult>;
  OpenProjectInVSCode(projectPath: string): Promise<void>;
  GetPHPQuickConfig(): Promise<PHPQuickConfig>;
  UpdatePHPQuickConfig(input: PHPQuickConfig): Promise<PHPQuickConfig>;
  GetPortConflicts(): Promise<PortConflictInfo[]>;
  StopExternalPortProcess(pid: number, port: number): Promise<ActionResult>;
  SwitchToSafePorts(): Promise<SettingsResult>;
  GetDefaultProjectsDir(): Promise<string>;
  CreateProject(req: CreateProjectRequest): Promise<CreateProjectResult>;
  CancelProjectCreate(): Promise<void>;
  GetAppearanceSettings(): Promise<AppearanceSettings>;
  SelectBackgroundMedia(): Promise<AppearanceSettings>;
  UpdateAppearanceSettings(input: AppearanceSettingsInput): Promise<AppearanceSettings>;
  ResetAppearanceSettings(): Promise<AppearanceSettings>;
  ListUserDatabases(): Promise<string[]>;
  ListDatabaseSnapshots(): Promise<DatabaseSnapshotInfo[]>;
  CreateDatabaseSnapshot(dbName: string): Promise<DatabaseSnapshotInfo>;
  RestoreDatabaseFromSnapshot(
    snapshotFileName: string,
    targetDB: string
  ): Promise<DatabaseRestoreResult>;
  SelectAndRestoreDatabaseFile(targetDB: string): Promise<DatabaseRestoreResult>;
  DeleteDatabaseSnapshot(snapshotFileName: string): Promise<void>;
  GetMailpitStatus(): Promise<MailpitStatus>;
  InstallMailpit(): Promise<ActionResult>;
  ImportMailpitBinary(): Promise<ActionResult>;
  GetMailpitReleaseURL(): Promise<string>;
  OpenMailpit(recipientFilter: string): Promise<ActionResult>;
  ClearMailpitInbox(): Promise<ActionResult>;
  SyncProjectFullEnv(projectId: string): Promise<ActionResult>;
  GetProjectQueueStatuses(): Promise<Record<string, ProjectQueueStatus>>;
  ToggleProjectQueueWorker(projectId: string, enabled: boolean): Promise<ActionResult>;
  GetProjectDevServerStatuses(): Promise<Record<string, ProjectDevServerStatus>>;
  ToggleProjectDevServer(projectId: string, enabled: boolean): Promise<ActionResult>;
  GetMobileDevicesState(): Promise<MobileDevicesState>;
  SetActiveMobileTarget(targetId: string): Promise<ActionResult>;
  StartAndroidAVD(avdName: string, coldBoot: boolean): Promise<ActionResult>;
  MirrorAndroidDevice(serial: string, screenOff: boolean): Promise<ActionResult>;
  SwitchAndroidDeviceToWiFi(serial: string): Promise<ActionResult>;
  ConnectWirelessAndroidDevice(address: string): Promise<ActionResult>;
  PairWirelessAndroidDevice(address: string, code: string): Promise<ActionResult>;
  DisconnectWirelessAndroidDevice(address: string): Promise<ActionResult>;
  UpdateMobileToolPaths(sdkPath: string, scrcpyPath: string): Promise<ActionResult>;
  GetProjectMobileInfos(): Promise<Record<string, ProjectMobileInfo>>;
  RunProjectOnDevice(projectId: string, serial: string): Promise<MobileRunResult>;
  PickAPKFile(projectId: string): Promise<ActionResult>;
  InstallProjectAPK(projectId: string, serial: string, apkPath: string): Promise<ActionResult>;
  BuildAndInstallProjectAPK(projectId: string, serial: string): Promise<ActionResult>;
  CancelProjectMobileBuild(projectId: string): Promise<ActionResult>;
  SetupDevicePortBridge(serial: string, ports: number[]): Promise<ActionResult>;
  ClearDevicePortBridge(serial: string): Promise<ActionResult>;
  PushRootCAToDevice(serial: string): Promise<ActionResult>;
  GetLANNetworkState(): Promise<LANNetworkState>;
  ToggleProjectLANAccess(projectId: string, enabled: boolean): Promise<ActionResult>;
  SyncAllLANProjectIPs(): Promise<ActionResult>;
  SetLANFirewallAccess(enabled: boolean): Promise<ActionResult>;
  StartAppLogcat(serial: string, appId: string): Promise<AppLogcatSnapshot>;
  StopAppLogcat(): Promise<ActionResult>;
  GetAppLogcatSnapshot(levelFilter: LogcatFilter): Promise<AppLogcatSnapshot>;
  ClearAppLogcat(): Promise<ActionResult>;
}

interface WailsRuntime {
  EventsOnMultiple?: (
    eventName: string,
    callback: (...args: unknown[]) => void,
    maxCallbacks: number
  ) => () => void;
  EventsOn?: (eventName: string, callback: (...args: unknown[]) => void) => () => void;
}

declare global {
  interface Window {
    go?: {
      main?: {
        App?: WailsAppBindings;
      };
    };
    runtime?: WailsRuntime;
  }
}

function getApp(): WailsAppBindings {
  const app = typeof window !== "undefined" ? window.go?.main?.App : undefined;
  if (!app) {
    throw new Error(
      "Binding backend Wails tidak tersedia. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  return app;
}

function hasAppBinding<K extends keyof WailsAppBindings>(method: K): boolean {
  const app = typeof window !== "undefined" ? window.go?.main?.App : undefined;
  return typeof app?.[method] === "function";
}

function missingBindingError(action: string): string {
  return `Runtime Wails belum siap untuk ${action}. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.`;
}

async function invokeAppBinding<K extends keyof WailsAppBindings>(
  method: K,
  errorMsg: string,
  ...args: Parameters<WailsAppBindings[K]>
): Promise<Awaited<ReturnType<WailsAppBindings[K]>>> {
  const app = typeof window !== "undefined" ? window.go?.main?.App : undefined;
  const candidate = app ? app[method] : undefined;
  if (typeof candidate !== "function") {
    throw new Error(errorMsg);
  }
  const fn = candidate as (
    ...callArgs: Parameters<WailsAppBindings[K]>
  ) => ReturnType<WailsAppBindings[K]>;
  try {
    return await fn.apply(app, args);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

export const havenampApi: WailsAppBindings = new Proxy({} as WailsAppBindings, {
  get(_target, prop: string) {
    return (...args: unknown[]) => {
      const app = getApp() as unknown as Record<string, (...a: unknown[]) => unknown>;
      return app[prop](...args);
    };
  },
});

export function subscribeWailsEvent<T>(eventName: string, handler: (payload: T) => void): () => void {
  const rt = window.runtime;
  if (!rt) {
    return () => {};
  }

  const wrapped = (...args: unknown[]) => {
    handler(args[0] as T);
  };

  if (typeof rt.EventsOnMultiple === "function") {
    return rt.EventsOnMultiple(eventName, wrapped, -1);
  }
  if (typeof rt.EventsOn === "function") {
    return rt.EventsOn(eventName, wrapped);
  }
  return () => {};
}

export function formatError(err: unknown): string {
  if (err instanceof Error) {
    return err.message;
  }
  if (typeof err === "string") {
    return err;
  }
  return "Terjadi kesalahan yang tidak diketahui";
}

// Diagnostics & Runtime Control
export const runDiagnostics = (): Promise<DiagnosticReport> =>
  invokeAppBinding("RunDiagnostics", missingBindingError("menjalankan diagnostik"));

export const runDiagnosticSelfHeal = (
  checkId: DiagnosticCheckID
): Promise<DiagnosticHealResult> =>
  invokeAppBinding(
    "RunDiagnosticSelfHeal",
    missingBindingError("menjalankan perbaikan otomatis"),
    checkId
  );

export const validateNginxConfig = (): Promise<NginxValidationResult> =>
  invokeAppBinding("ValidateNginxConfig", missingBindingError("memvalidasi konfigurasi Nginx"));

export async function getPHPVersions(): Promise<PHPVersionsOverview> {
  return normalizePHPVersionsOverview(
    await invokeAppBinding("GetPHPVersions", missingBindingError("membaca daftar versi PHP"))
  );
}

export const setGlobalPHPVersion = (versionId: string): Promise<PHPVersionSwitchResult> =>
  invokeAppBinding(
    "SetGlobalPHPVersion",
    missingBindingError("mengganti versi PHP global"),
    versionId
  );

export const setDomainPHPVersion = (
  projectId: string,
  versionId: string
): Promise<DomainPHPVersionResult> =>
  invokeAppBinding(
    "SetDomainPHPVersion",
    missingBindingError("mengubah versi PHP domain"),
    projectId,
    versionId
  );

export const resetPHPExtensionsToDefaultForVersion = (
  versionId = ""
): Promise<PHPExtensionsResetResult> =>
  invokeAppBinding(
    "ResetPHPExtensionsToDefaultForVersion",
    missingBindingError("mereset ekstensi PHP"),
    versionId
  );

// Appearance
export const getAppearanceSettings = (): Promise<AppearanceSettings> =>
  invokeAppBinding(
    "GetAppearanceSettings",
    missingBindingError("membaca pengaturan tampilan")
  );

export const selectBackgroundMedia = (): Promise<AppearanceSettings> =>
  invokeAppBinding(
    "SelectBackgroundMedia",
    missingBindingError("memilih media latar")
  );

export const updateAppearanceSettings = (
  input: AppearanceSettingsInput
): Promise<AppearanceSettings> =>
  invokeAppBinding(
    "UpdateAppearanceSettings",
    missingBindingError("menyimpan pengaturan tampilan"),
    input
  );

export const resetAppearanceSettings = (): Promise<AppearanceSettings> =>
  invokeAppBinding(
    "ResetAppearanceSettings",
    missingBindingError("mereset pengaturan tampilan")
  );

// Database Snapshots, Restore, Clone & Streaming Import
export async function listUserDatabases(): Promise<string[]> {
  const res = await invokeAppBinding(
    "ListUserDatabases",
    missingBindingError("membaca daftar database aktif")
  );
  return Array.isArray(res) ? res : [];
}

export async function listDatabaseSnapshots(): Promise<DatabaseSnapshotInfo[]> {
  const res = await invokeAppBinding(
    "ListDatabaseSnapshots",
    missingBindingError("membaca riwayat snapshot database")
  );
  return Array.isArray(res) ? res : [];
}

export const createDatabaseSnapshot = (dbName: string): Promise<DatabaseSnapshotInfo> =>
  invokeAppBinding(
    "CreateDatabaseSnapshot",
    missingBindingError("membuat snapshot database"),
    dbName
  );

export const restoreDatabaseFromSnapshot = (
  snapshotFileName: string,
  targetDB: string
): Promise<DatabaseRestoreResult> =>
  invokeAppBinding(
    "RestoreDatabaseFromSnapshot",
    missingBindingError("merestore snapshot database"),
    snapshotFileName,
    targetDB
  );

export const selectAndRestoreDatabaseFile = (
  targetDB: string
): Promise<DatabaseRestoreResult> =>
  invokeAppBinding(
    "SelectAndRestoreDatabaseFile",
    missingBindingError("memilih file restore database"),
    targetDB
  );

export const deleteDatabaseSnapshot = (snapshotFileName: string): Promise<void> =>
  invokeAppBinding(
    "DeleteDatabaseSnapshot",
    missingBindingError("menghapus snapshot database"),
    snapshotFileName
  );

export const duplicateDatabase = (
  sourceName: string,
  targetName: string
): Promise<ActionResult> =>
  invokeAppBinding(
    "DuplicateDatabase",
    missingBindingError("menggandakan database MySQL"),
    sourceName,
    targetName
  );

// Local Mailpit
export async function getMailpitStatus(): Promise<MailpitStatus> {
  return normalizeMailpitStatus(
    await invokeAppBinding("GetMailpitStatus", missingBindingError("membaca status Local Mailpit"))
  );
}

export const installMailpit = (): Promise<ActionResult> =>
  invokeAppBinding("InstallMailpit", missingBindingError("memasang Mailpit"));

export const importMailpitBinary = (): Promise<ActionResult> =>
  invokeAppBinding(
    "ImportMailpitBinary",
    missingBindingError("mengimpor biner Mailpit lokal")
  );

export async function getMailpitReleaseUrl(): Promise<string> {
  if (!hasAppBinding("GetMailpitReleaseURL")) {
    return DEFAULT_MAILPIT_RELEASE_URL;
  }
  try {
    const url = (
      await invokeAppBinding(
        "GetMailpitReleaseURL",
        missingBindingError("membaca tautan rilis Mailpit")
      )
    )?.trim();
    return url || DEFAULT_MAILPIT_RELEASE_URL;
  } catch {
    return DEFAULT_MAILPIT_RELEASE_URL;
  }
}

export const openMailpit = (recipientFilter = ""): Promise<ActionResult> =>
  invokeAppBinding(
    "OpenMailpit",
    missingBindingError("membuka Local Mailpit"),
    recipientFilter
  );

export const clearMailpitInbox = (): Promise<ActionResult> =>
  invokeAppBinding(
    "ClearMailpitInbox",
    missingBindingError("mengosongkan inbox Mailpit")
  );

// Projects, Env, Terminal, Queue Worker, Ports & Proxy
export const syncProjectFullEnv = (projectId: string): Promise<ActionResult> =>
  invokeAppBinding(
    "SyncProjectFullEnv",
    missingBindingError("menyinkronkan Full .env proyek"),
    projectId
  );

export const openProjectTerminal = (projectId: string): Promise<ActionResult> =>
  invokeAppBinding(
    "OpenProjectTerminal",
    missingBindingError("membuka Terminal proyek"),
    projectId
  );

export const stopExternalPortProcess = (pid: number, port: number): Promise<ActionResult> =>
  invokeAppBinding(
    "StopExternalPortProcess",
    missingBindingError("menghentikan proses eksternal pemegang port"),
    pid,
    port
  );

export async function getProjectQueueStatuses(): Promise<Record<string, ProjectQueueStatus>> {
  if (!hasAppBinding("GetProjectQueueStatuses")) {
    return {};
  }
  return normalizeProjectQueueStatuses(
    await invokeAppBinding(
      "GetProjectQueueStatuses",
      missingBindingError("membaca status Queue Worker proyek")
    )
  );
}

export const toggleProjectQueueWorker = (
  projectId: string,
  enabled: boolean
): Promise<ActionResult> =>
  invokeAppBinding(
    "ToggleProjectQueueWorker",
    missingBindingError("mengatur Queue Worker proyek"),
    projectId,
    enabled
  );

export const addProxyProject = (
  rootPath: string,
  customDomain: string,
  proxyPort: number
): Promise<ProjectSyncResult> =>
  invokeAppBinding(
    "AddProxyProject",
    missingBindingError("menambahkan proyek reverse proxy"),
    rootPath,
    customDomain,
    proxyPort
  );

export const updateProjectProxyPort = (
  projectId: string,
  proxyPort: number
): Promise<ActionResult> =>
  invokeAppBinding(
    "UpdateProjectProxyPort",
    missingBindingError("memperbarui port target reverse proxy"),
    projectId,
    proxyPort
  );

export async function getProjectDevServerStatuses(): Promise<
  Record<string, ProjectDevServerStatus>
> {
  if (!hasAppBinding("GetProjectDevServerStatuses")) {
    return {};
  }
  return normalizeProjectDevServerStatuses(
    await invokeAppBinding(
      "GetProjectDevServerStatuses",
      missingBindingError("membaca status Dev Server proyek")
    )
  );
}

export const toggleProjectDevServer = (
  projectId: string,
  enabled: boolean
): Promise<ActionResult> =>
  invokeAppBinding(
    "ToggleProjectDevServer",
    missingBindingError("mengatur Dev Server proyek"),
    projectId,
    enabled
  );

// Mobile Devices, APK, Port Bridge & Root CA
export async function getMobileDevicesState(): Promise<MobileDevicesState> {
  return normalizeMobileDevicesState(
    await invokeAppBinding("GetMobileDevicesState", missingBindingError("memindai perangkat Android"))
  );
}

export const setActiveMobileTarget = (targetId: string): Promise<ActionResult> =>
  invokeAppBinding(
    "SetActiveMobileTarget",
    missingBindingError("menetapkan target perangkat aktif"),
    targetId
  );

export const startAndroidAvd = (avdName: string, coldBoot: boolean): Promise<ActionResult> =>
  invokeAppBinding(
    "StartAndroidAVD",
    missingBindingError("menjalankan emulator Android"),
    avdName,
    coldBoot
  );

export const mirrorAndroidDevice = (serial: string, screenOff: boolean): Promise<ActionResult> =>
  invokeAppBinding(
    "MirrorAndroidDevice",
    missingBindingError("membuka mirroring layar perangkat"),
    serial,
    screenOff
  );

export const switchAndroidDeviceToWifi = (serial: string): Promise<ActionResult> =>
  invokeAppBinding(
    "SwitchAndroidDeviceToWiFi",
    missingBindingError("beralih ke Wi-Fi ADB"),
    serial
  );

export const connectWirelessAndroidDevice = (address: string): Promise<ActionResult> =>
  invokeAppBinding(
    "ConnectWirelessAndroidDevice",
    missingBindingError("menyambungkan perangkat Wi-Fi ADB"),
    address
  );

export const pairWirelessAndroidDevice = (address: string, code: string): Promise<ActionResult> =>
  invokeAppBinding(
    "PairWirelessAndroidDevice",
    missingBindingError("melakukan pairing Wi-Fi ADB"),
    address,
    code
  );

export const disconnectWirelessAndroidDevice = (address: string): Promise<ActionResult> =>
  invokeAppBinding(
    "DisconnectWirelessAndroidDevice",
    missingBindingError("memutuskan perangkat Wi-Fi ADB"),
    address
  );

export const updateMobileToolPaths = (sdkPath: string, scrcpyPath: string): Promise<ActionResult> =>
  invokeAppBinding(
    "UpdateMobileToolPaths",
    missingBindingError("menyimpan path Android SDK / scrcpy"),
    sdkPath,
    scrcpyPath
  );

export async function getProjectMobileInfos(): Promise<Record<string, ProjectMobileInfo>> {
  if (!hasAppBinding("GetProjectMobileInfos")) {
    return {};
  }
  return normalizeProjectMobileInfos(
    await invokeAppBinding("GetProjectMobileInfos", missingBindingError("membaca info proyek mobile"))
  );
}

export async function runProjectOnDevice(
  projectId: string,
  serial: string
): Promise<MobileRunResult> {
  return normalizeMobileRunResult(
    await invokeAppBinding(
      "RunProjectOnDevice",
      missingBindingError("menjalankan proyek mobile di perangkat"),
      projectId,
      serial
    )
  );
}

export const pickApkFile = (projectId: string): Promise<ActionResult> =>
  invokeAppBinding("PickAPKFile", missingBindingError("memilih file APK"), projectId);

export const installProjectApk = (
  projectId: string,
  serial: string,
  apkPath: string
): Promise<ActionResult> =>
  invokeAppBinding(
    "InstallProjectAPK",
    missingBindingError("memasang APK ke perangkat"),
    projectId,
    serial,
    apkPath
  );

export const buildAndInstallProjectApk = (
  projectId: string,
  serial: string
): Promise<ActionResult> =>
  invokeAppBinding(
    "BuildAndInstallProjectAPK",
    missingBindingError("membangun dan memasang APK"),
    projectId,
    serial
  );

export const cancelProjectMobileBuild = (projectId: string): Promise<ActionResult> =>
  invokeAppBinding(
    "CancelProjectMobileBuild",
    missingBindingError("membatalkan build APK"),
    projectId
  );

export const setupDevicePortBridge = (serial: string, ports: number[]): Promise<ActionResult> =>
  invokeAppBinding(
    "SetupDevicePortBridge",
    missingBindingError("mengatur port bridge perangkat"),
    serial,
    ports
  );

export const clearDevicePortBridge = (serial: string): Promise<ActionResult> =>
  invokeAppBinding(
    "ClearDevicePortBridge",
    missingBindingError("membersihkan port bridge perangkat"),
    serial
  );

export const pushRootCaToDevice = (serial: string): Promise<ActionResult> =>
  invokeAppBinding(
    "PushRootCAToDevice",
    missingBindingError("mengirim Root CA ke perangkat"),
    serial
  );

// Wi-Fi LAN Access
export async function getLANNetworkState(): Promise<LANNetworkState> {
  return normalizeLANNetworkState(
    await invokeAppBinding("GetLANNetworkState", missingBindingError("membaca status jaringan LAN"))
  );
}

export const toggleProjectLANAccess = (
  projectId: string,
  enabled: boolean
): Promise<ActionResult> =>
  invokeAppBinding(
    "ToggleProjectLANAccess",
    missingBindingError("mengatur akses Wi-Fi LAN proyek"),
    projectId,
    enabled
  );

export const syncAllLANProjectIPs = (): Promise<ActionResult> =>
  invokeAppBinding(
    "SyncAllLANProjectIPs",
    missingBindingError("menyinkronkan IP LAN proyek")
  );

export const setLANFirewallAccess = (enabled: boolean): Promise<ActionResult> =>
  invokeAppBinding(
    "SetLANFirewallAccess",
    missingBindingError("mengatur aturan Windows Firewall (Private)"),
    enabled
  );

// App Logcat
export async function startAppLogcat(serial: string, appId: string): Promise<AppLogcatSnapshot> {
  return normalizeAppLogcatSnapshot(
    await invokeAppBinding("StartAppLogcat", missingBindingError("memulai App Logcat"), serial, appId)
  );
}

export const stopAppLogcat = (): Promise<ActionResult> =>
  invokeAppBinding("StopAppLogcat", missingBindingError("menghentikan App Logcat"));

export async function getAppLogcatSnapshot(
  levelFilter: LogcatFilter
): Promise<AppLogcatSnapshot> {
  return normalizeAppLogcatSnapshot(
    await invokeAppBinding(
      "GetAppLogcatSnapshot",
      missingBindingError("membaca buffer App Logcat"),
      levelFilter
    ),
    normalizeLogcatFilter(levelFilter)
  );
}

export const clearAppLogcat = (): Promise<ActionResult> =>
  invokeAppBinding("ClearAppLogcat", missingBindingError("membersihkan buffer App Logcat"));

// Streaming SQL Import, Log Cleaner & PHP Extensions
export async function pickSQLDumpFile(): Promise<ActionResult> {
  return normalizeActionResult(
    await invokeAppBinding("PickSQLDumpFile", missingBindingError("memilih file dump SQL"))
  );
}

export async function importDatabaseSQL(dbName: string, filePath: string): Promise<ActionResult> {
  return normalizeActionResult(
    await invokeAppBinding(
      "ImportDatabaseSQL",
      missingBindingError("mengimpor dump SQL"),
      dbName,
      filePath
    )
  );
}

export async function cancelDatabaseImport(): Promise<ActionResult> {
  return normalizeActionResult(
    await invokeAppBinding("CancelDatabaseImport", missingBindingError("membatalkan impor SQL"))
  );
}

export async function getDatabaseImportStatus(): Promise<DatabaseImportStatus> {
  return normalizeDatabaseImportStatus(
    await invokeAppBinding(
      "GetDatabaseImportStatus",
      missingBindingError("membaca status impor SQL")
    )
  );
}

export async function getLogDiskUsage(): Promise<LogDiskUsageReport> {
  return normalizeLogDiskUsageReport(
    await invokeAppBinding("GetLogDiskUsage", missingBindingError("memindai ukuran file log"))
  );
}

export async function clearHavenAMPLogs(categories: LogCategoryId[]): Promise<LogCleanResult> {
  return normalizeLogCleanResult(
    await invokeAppBinding(
      "ClearHavenAMPLogs",
      missingBindingError("membersihkan file log"),
      categories
    )
  );
}

export async function getPHPExtensions(phpVersion: string): Promise<PHPExtensionsReport> {
  return normalizePHPExtensionsReport(
    await invokeAppBinding(
      "GetPHPExtensions",
      missingBindingError("membaca daftar ekstensi PHP"),
      phpVersion
    )
  );
}

export async function togglePHPExtension(
  phpVersion: string,
  name: string,
  enabled: boolean
): Promise<ActionResult> {
  return normalizeActionResult(
    await invokeAppBinding(
      "TogglePHPVersionExtension",
      missingBindingError("mengubah ekstensi PHP"),
      phpVersion,
      name,
      enabled
    )
  );
}
