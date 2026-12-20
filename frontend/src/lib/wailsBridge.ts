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
  PHPExtensionInfo,
  PHPExtensionToggleResult,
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
  LANIPCandidate,
  LANNetworkState,
  LogCategoryId,
  LogCategoryUsage,
  LogCleanResult,
  LogContent,
  LogDiskUsageReport,
  LogSource,
  LogcatEntry,
  LogcatFilter,
  LogcatLevel,
  MailpitStatus,
  MobileBuildStage,
  MobileDevicesState,
  MobileRunResult,
  MobileRunStatus,
  ModulesState,
  PHPExtensionItem,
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
import { normalizeLANPort } from "./lanAccessHelpers";
import { LOGCAT_FILTERS } from "./logcatHelpers";
import {
  DEFAULT_MAILPIT_HTTP_PORT,
  DEFAULT_MAILPIT_MAX_MESSAGES,
  DEFAULT_MAILPIT_RELEASE_URL,
  DEFAULT_MAILPIT_SMTP_PORT,
  normalizeMailpitStorageMode,
} from "./mailpitHelpers";

interface WailsAppBindings {
  GetAppVersion(): Promise<string>;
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
  ListPHPExtensions(): Promise<PHPExtensionInfo[]>;
  ListPHPExtensionsForVersion(versionId: string): Promise<PHPExtensionInfo[]>;
  SetPHPExtensionEnabled(name: string, enabled: boolean): Promise<PHPExtensionToggleResult>;
  SetPHPExtensionEnabledForVersion(
    versionId: string,
    name: string,
    enabled: boolean
  ): Promise<PHPExtensionToggleResult>;
  ResetPHPExtensionsToDefault(): Promise<PHPExtensionsResetResult>;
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
  PickSQLFileDialog(title: string): Promise<string>;
  PickZipFileDialog(title: string): Promise<string>;
  SaveSQLFileDialog(defaultFilename: string): Promise<string>;
  InspectBinaryZip(zipPath: string): Promise<ZipPackageInfo>;
  InstallBinaryZip(zipPath: string, activateAfterInstall: boolean): Promise<ZipInstallResult>;
  AddProject(rootPath: string, customDomain: string): Promise<ProjectSyncResult>;
  AddProxyProject(rootPath: string, customDomain: string, proxyPort: number): Promise<ProjectSyncResult>;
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
  FreeConflictingPort(port: number): Promise<void>;
  OpenProjectTerminal(projectId: string): Promise<ActionResult>;
  OpenProjectInVSCode(projectPath: string): Promise<void>;
  GetPHPQuickConfig(): Promise<PHPQuickConfig>;
  UpdatePHPQuickConfig(input: PHPQuickConfig): Promise<PHPQuickConfig>;
  GetPortConflicts(): Promise<PortConflictInfo[]>;
  StopExternalPortProcess(pid: number, port: number): Promise<ActionResult>;
  SwitchToSafePorts(): Promise<SettingsResult>;
  IsRootCATrusted(): Promise<boolean>;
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
  SyncProjectMailEnv(projectId: string): Promise<ActionResult>;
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
    throw new Error("Binding backend Wails tidak tersedia. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.");
  }
  return app;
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

/** Runs all system diagnostic checks via Wails IPC with a safe runtime fallback. */
export async function runDiagnostics(): Promise<DiagnosticReport> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.RunDiagnostics : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menjalankan diagnostik. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Runs targeted self-heal for one diagnostic check via Wails IPC with a safe runtime fallback. */
export async function runDiagnosticSelfHeal(
  checkId: DiagnosticCheckID
): Promise<DiagnosticHealResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.RunDiagnosticSelfHeal : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menjalankan perbaikan otomatis. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(checkId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Runs `nginx -t` pre-validation via Wails IPC without interrupting active Nginx. */
export async function validateNginxConfig(): Promise<NginxValidationResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.ValidateNginxConfig : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk memvalidasi konfigurasi Nginx. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Lists installed PHP versions, isolated FastCGI ports, and active global selection. */
export async function getPHPVersions(): Promise<PHPVersionsOverview> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.GetPHPVersions : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca daftar versi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res = await fn();
    return {
      globalVersionId: res?.globalVersionId ?? "",
      globalPort: res?.globalPort ?? 0,
      phpRunning: Boolean(res?.phpRunning),
      versions: Array.isArray(res?.versions) ? res.versions : [],
    };
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Switches HavenAMP's global PHP version with nginx -t pre-validation and automatic rollback. */
export async function setGlobalPHPVersion(versionId: string): Promise<PHPVersionSwitchResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.SetGlobalPHPVersion : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengganti versi PHP global. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(versionId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Sets a .test domain's PHP version ("global" or specific version ID) with nginx -t rollback safety. */
export async function setDomainPHPVersion(
  projectId: string,
  versionId: string
): Promise<DomainPHPVersionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.SetDomainPHPVersion : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengubah versi PHP domain. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(projectId, versionId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Lists PHP extensions discovered in ext/ for a target PHP version ("global" or specific ID). */
export async function listPHPExtensionsForVersion(
  versionId = ""
): Promise<PHPExtensionInfo[]> {
  const app = typeof window !== "undefined" ? window.go?.main?.App : undefined;
  const fn = versionId
    ? app?.ListPHPExtensionsForVersion
    : app?.ListPHPExtensionsForVersion ?? app?.ListPHPExtensions;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca daftar ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res =
      versionId || fn === app?.ListPHPExtensionsForVersion
        ? await (fn as (v: string) => Promise<PHPExtensionInfo[]>)(versionId)
        : await (fn as () => Promise<PHPExtensionInfo[]>)();
    return Array.isArray(res) ? res : [];
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Enables or disables one PHP extension in a target PHP version's php.ini with auto-rollback. */
export async function setPHPExtensionEnabledForVersion(
  versionId: string,
  name: string,
  enabled: boolean
): Promise<PHPExtensionToggleResult> {
  const app = typeof window !== "undefined" ? window.go?.main?.App : undefined;
  const fn = versionId
    ? app?.SetPHPExtensionEnabledForVersion
    : app?.SetPHPExtensionEnabledForVersion ?? app?.SetPHPExtensionEnabled;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengubah ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    if (versionId || fn === app?.SetPHPExtensionEnabledForVersion) {
      return await (
        fn as (v: string, n: string, e: boolean) => Promise<PHPExtensionToggleResult>
      )(versionId, name, enabled);
    }
    return await (fn as (n: string, e: boolean) => Promise<PHPExtensionToggleResult>)(
      name,
      enabled
    );
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Resets php.ini extension directives for a target PHP version to HavenAMP defaults. */
export async function resetPHPExtensionsToDefaultForVersion(
  versionId = ""
): Promise<PHPExtensionsResetResult> {
  const app = typeof window !== "undefined" ? window.go?.main?.App : undefined;
  const fn = versionId
    ? app?.ResetPHPExtensionsToDefaultForVersion
    : app?.ResetPHPExtensionsToDefaultForVersion ?? app?.ResetPHPExtensionsToDefault;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mereset ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    if (versionId || fn === app?.ResetPHPExtensionsToDefaultForVersion) {
      return await (fn as (v: string) => Promise<PHPExtensionsResetResult>)(versionId);
    }
    return await (fn as () => Promise<PHPExtensionsResetResult>)();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Lists PHP extensions discovered in ext/ along with php.ini and `php -m` status. */
export async function listPHPExtensions(): Promise<PHPExtensionInfo[]> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.ListPHPExtensions : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca daftar ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res = await fn();
    return Array.isArray(res) ? res : [];
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Enables or disables one PHP extension in php.ini with `php -m` verification and auto-rollback. */
export async function setPHPExtensionEnabled(
  name: string,
  enabled: boolean
): Promise<PHPExtensionToggleResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.SetPHPExtensionEnabled : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengubah ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(name, enabled);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Resets php.ini extension directives to HavenAMP defaults with `php -m` verification and auto-rollback. */
export async function resetPHPExtensionsToDefault(): Promise<PHPExtensionsResetResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.ResetPHPExtensionsToDefault : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mereset ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Loads persisted appearance and custom background settings via Wails IPC. */
export async function getAppearanceSettings(): Promise<AppearanceSettings> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.GetAppearanceSettings : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca pengaturan tampilan. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Opens the native media picker dialog to set a custom background photo or video. */
export async function selectBackgroundMedia(): Promise<AppearanceSettings> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.SelectBackgroundMedia : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk memilih media latar. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Updates appearance sliders, fit mode, or switches back to default solid background. */
export async function updateAppearanceSettings(
  input: AppearanceSettingsInput
): Promise<AppearanceSettings> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.UpdateAppearanceSettings : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menyimpan pengaturan tampilan. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(input);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Resets appearance settings to solid defaults and clears local background media files. */
export async function resetAppearanceSettings(): Promise<AppearanceSettings> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.ResetAppearanceSettings : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mereset pengaturan tampilan. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Lists active non-system user databases via Wails IPC. */
export async function listUserDatabases(): Promise<string[]> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.ListUserDatabases : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca daftar database aktif. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res = await fn();
    return Array.isArray(res) ? res : [];
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Lists stored .sql.gz database snapshots under runtime/data/snapshots. */
export async function listDatabaseSnapshots(): Promise<DatabaseSnapshotInfo[]> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.ListDatabaseSnapshots : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca riwayat snapshot database. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res = await fn();
    return Array.isArray(res) ? res : [];
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Creates an atomic .sql.gz snapshot for the selected database. */
export async function createDatabaseSnapshot(dbName: string): Promise<DatabaseSnapshotInfo> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.CreateDatabaseSnapshot : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membuat snapshot database. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(dbName);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Restores a stored snapshot into targetDB with mandatory pre-restore backup protection. */
export async function restoreDatabaseFromSnapshot(
  snapshotFileName: string,
  targetDB: string
): Promise<DatabaseRestoreResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.RestoreDatabaseFromSnapshot : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk merestore snapshot database. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(snapshotFileName, targetDB);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Opens native file picker (.sql / .sql.gz) and restores safely into targetDB. */
export async function selectAndRestoreDatabaseFile(
  targetDB: string
): Promise<DatabaseRestoreResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.SelectAndRestoreDatabaseFile : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk memilih file restore database. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(targetDB);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Deletes a stored .sql.gz snapshot file. */
export async function deleteDatabaseSnapshot(snapshotFileName: string): Promise<void> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.DeleteDatabaseSnapshot : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menghapus snapshot database. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    await fn(snapshotFileName);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Fetches Local Mailpit runtime status and virtual multi-inbox summary via Wails IPC. */
export async function getMailpitStatus(): Promise<MailpitStatus> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.GetMailpitStatus : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membaca status Local Mailpit. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res = await fn();
    return {
      installed: Boolean(res?.installed),
      running: Boolean(res?.running),
      binaryPath: res?.binaryPath ?? "",
      webmailUrl: res?.webmailUrl ?? "",
      directWebUrl: res?.directWebUrl ?? "",
      smtpPort: res?.smtpPort || DEFAULT_MAILPIT_SMTP_PORT,
      httpPort: res?.httpPort || DEFAULT_MAILPIT_HTTP_PORT,
      storageMode: normalizeMailpitStorageMode(res?.storageMode),
      maxMessages: res?.maxMessages || DEFAULT_MAILPIT_MAX_MESSAGES,
      totalMessages: res?.totalMessages ?? 0,
      unreadMessages: res?.unreadMessages ?? 0,
      recipients: Array.isArray(res?.recipients) ? res.recipients : [],
      ...(res?.statusError ? { statusError: res.statusError } : {}),
    };
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Installs the latest Mailpit release on demand with SHA-256 verification. */
export async function installMailpit(): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.InstallMailpit : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk memasang Mailpit. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Imports a local Mailpit .zip archive or mailpit.exe binary via native file picker. */
export async function importMailpitBinary(): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.ImportMailpitBinary : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengimpor biner Mailpit lokal. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Returns the official Mailpit GitHub Releases URL with a safe fallback. */
export async function getMailpitReleaseUrl(): Promise<string> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.GetMailpitReleaseURL : undefined;
  if (typeof fn !== "function") {
    return DEFAULT_MAILPIT_RELEASE_URL;
  }
  try {
    const url = (await fn())?.trim();
    return url || DEFAULT_MAILPIT_RELEASE_URL;
  } catch {
    return DEFAULT_MAILPIT_RELEASE_URL;
  }
}

/** Starts Mailpit on demand if needed and opens webmail (optionally filtered by recipient). */
export async function openMailpit(recipientFilter = ""): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.OpenMailpit : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membuka Local Mailpit. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(recipientFilter);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Clears all captured messages from the running Local Mailpit inbox. */
export async function clearMailpitInbox(): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.ClearMailpitInbox : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengosongkan inbox Mailpit. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn();
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Syncs a project's .env MAIL_* keys to the local Mailpit SMTP port. */
export async function syncProjectMailEnv(projectId: string): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.SyncProjectMailEnv : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menyinkronkan konfigurasi .env Mail. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(projectId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Syncs a project's .env APP_URL, DB_* (auto-creating DB if MySQL runs), and MAIL_* keys. */
export async function syncProjectFullEnv(projectId: string): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.SyncProjectFullEnv : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menyinkronkan Full .env proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(projectId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Opens an isolated PowerShell terminal at the project root with its PHP version prepended to session PATH. */
export async function openProjectTerminal(projectId: string): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.OpenProjectTerminal : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membuka Terminal proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(projectId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Fetches on-demand Laravel queue worker runtime statuses keyed by project ID. */
export async function getProjectQueueStatuses(): Promise<Record<string, ProjectQueueStatus>> {
  if (
    typeof window === "undefined" ||
    typeof window.go?.main?.App?.GetProjectQueueStatuses !== "function"
  ) {
    return {};
  }
  const raw = await invokeAppBinding(
    "GetProjectQueueStatuses",
    "Runtime Wails belum siap untuk membaca status Queue Worker proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return {};
  }
  const normalized: Record<string, ProjectQueueStatus> = {};
  for (const [id, entry] of Object.entries(raw)) {
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
      continue;
    }
    const item = entry as Partial<Record<keyof ProjectQueueStatus, unknown>>;
    normalized[id] = {
      running: Boolean(item.running),
      ...(typeof item.pid === "number" && Number.isInteger(item.pid) && item.pid > 0
        ? { pid: item.pid }
        : {}),
      ...(typeof item.phpVersion === "string" && item.phpVersion
        ? { phpVersion: item.phpVersion }
        : {}),
      ...(typeof item.startedAt === "string" && item.startedAt
        ? { startedAt: item.startedAt }
        : {}),
      ...(typeof item.lastError === "string" && item.lastError
        ? { lastError: item.lastError }
        : {}),
      ...(typeof item.lastOutput === "string" && item.lastOutput
        ? { lastOutput: item.lastOutput }
        : {}),
    };
  }
  return normalized;
}

/** Starts or stops an isolated Laravel queue:work worker under a Windows Job Object. */
export async function toggleProjectQueueWorker(
  projectId: string,
  enabled: boolean
): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.ToggleProjectQueueWorker : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk mengatur Queue Worker proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(projectId, enabled);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Stops a verified external process holding a managed HavenAMP port via Wails IPC. */
export async function stopExternalPortProcess(pid: number, port: number): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.StopExternalPortProcess : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menghentikan proses eksternal pemegang port. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(pid, port);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Clones a local MySQL database via in-memory mysqldump -> mysql streaming pipe. */
export async function duplicateDatabase(
  sourceName: string,
  targetName: string
): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.DuplicateDatabase : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menggandakan database MySQL. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(sourceName, targetName);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Scans connected Android devices, AVDs, and mobile CLI tools on demand via Wails IPC. */
export async function getMobileDevicesState(): Promise<MobileDevicesState> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.GetMobileDevicesState : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk memindai perangkat Android. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    const res = await fn();
    const rawTools = res?.tools;
    return {
      tools: {
        adbFound: Boolean(rawTools?.adbFound),
        adbPath: typeof rawTools?.adbPath === "string" ? rawTools.adbPath : "",
        emulatorFound: Boolean(rawTools?.emulatorFound),
        emulatorPath: typeof rawTools?.emulatorPath === "string" ? rawTools.emulatorPath : "",
        scrcpyFound: Boolean(rawTools?.scrcpyFound),
        scrcpyPath: typeof rawTools?.scrcpyPath === "string" ? rawTools.scrcpyPath : "",
        sdkPath: typeof rawTools?.sdkPath === "string" ? rawTools.sdkPath : "",
        ...(typeof rawTools?.customSdkPath === "string"
          ? { customSdkPath: rawTools.customSdkPath }
          : {}),
        ...(typeof rawTools?.customScrcpyPath === "string"
          ? { customScrcpyPath: rawTools.customScrcpyPath }
          : {}),
      },
      activeTargetId: typeof res?.activeTargetId === "string" ? res.activeTargetId : "",
      devices: Array.isArray(res?.devices) ? res.devices : [],
      scannedAt: typeof res?.scannedAt === "string" ? res.scannedAt : "",
      ...(typeof res?.scanError === "string" && res.scanError ? { scanError: res.scanError } : {}),
    };
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Persists the active mobile target ID (or clears it when targetId is empty). */
export async function setActiveMobileTarget(targetId: string): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.SetActiveMobileTarget : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menetapkan target perangkat aktif. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(targetId);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Launches a detached Android Virtual Device window (optionally with cold boot). */
export async function startAndroidAvd(avdName: string, coldBoot: boolean): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.StartAndroidAVD : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menjalankan emulator Android. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(avdName, coldBoot);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Opens a detached scrcpy mirror window for a connected Android device. */
export async function mirrorAndroidDevice(
  serial: string,
  screenOff: boolean
): Promise<ActionResult> {
  const fn = typeof window !== "undefined" ? window.go?.main?.App?.MirrorAndroidDevice : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk membuka mirroring layar perangkat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(serial, screenOff);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Switches a USB-connected Android device to wireless TCP/IP ADB mode. */
export async function switchAndroidDeviceToWifi(serial: string): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.SwitchAndroidDeviceToWiFi : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk beralih ke Wi-Fi ADB. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(serial);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Connects to a wireless Android device via ADB TCP/IP address (IP:Port). */
export async function connectWirelessAndroidDevice(address: string): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.ConnectWirelessAndroidDevice : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menyambungkan perangkat Wi-Fi ADB. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(address);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Pairs an Android 11+ device over Wireless Debugging using IP:Port and a 6-digit code. */
export async function pairWirelessAndroidDevice(
  address: string,
  code: string
): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.PairWirelessAndroidDevice : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk melakukan pairing Wi-Fi ADB. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(address, code);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Disconnects a wireless ADB device by serial/address. */
export async function disconnectWirelessAndroidDevice(address: string): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined"
      ? window.go?.main?.App?.DisconnectWirelessAndroidDevice
      : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk memutuskan perangkat Wi-Fi ADB. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(address);
  } catch (err) {
    throw new Error(formatError(err));
  }
}

/** Saves custom Android SDK and scrcpy path overrides (empty string resets to auto-detect). */
export async function updateMobileToolPaths(
  sdkPath: string,
  scrcpyPath: string
): Promise<ActionResult> {
  const fn =
    typeof window !== "undefined" ? window.go?.main?.App?.UpdateMobileToolPaths : undefined;
  if (typeof fn !== "function") {
    throw new Error(
      "Runtime Wails belum siap untuk menyimpan path Android SDK / scrcpy. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
    );
  }
  try {
    return await fn(sdkPath, scrcpyPath);
  } catch (err) {
    throw new Error(formatError(err));
  }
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

const VALID_MOBILE_RUN_STATUSES: ReadonlySet<MobileRunStatus> = new Set<MobileRunStatus>([
  "launched",
  "apk_missing",
  "device_offline",
  "error",
]);

const VALID_MOBILE_BUILD_STAGES: ReadonlySet<MobileBuildStage> = new Set<MobileBuildStage>([
  "idle",
  "building",
  "installing",
  "launching",
  "failed",
  "canceled",
]);

/** Fetches on-demand mobile project metadata keyed by project ID. */
export async function getProjectMobileInfos(): Promise<Record<string, ProjectMobileInfo>> {
  if (
    typeof window === "undefined" ||
    typeof window.go?.main?.App?.GetProjectMobileInfos !== "function"
  ) {
    return {};
  }
  const res = await invokeAppBinding(
    "GetProjectMobileInfos",
    "Runtime Wails belum siap untuk membaca info proyek mobile. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  if (!res || typeof res !== "object") {
    return {};
  }
  const normalized: Record<string, ProjectMobileInfo> = {};
  for (const [id, info] of Object.entries(res)) {
    if (!info || typeof info !== "object") {
      continue;
    }
    normalized[id] = {
      isMobile: Boolean(info.isMobile),
      ...(info.projectType === "android-gradle" || info.projectType === "flutter"
        ? { projectType: info.projectType }
        : {}),
      ...(typeof info.applicationId === "string" && info.applicationId
        ? { applicationId: info.applicationId }
        : {}),
      ...(typeof info.detectedApkPath === "string" && info.detectedApkPath
        ? { detectedApkPath: info.detectedApkPath }
        : {}),
      canBuild: Boolean(info.canBuild),
      buildStatus: {
        running: Boolean(info.buildStatus?.running),
        ...(info.buildStatus?.stage && VALID_MOBILE_BUILD_STAGES.has(info.buildStatus.stage)
          ? { stage: info.buildStatus.stage }
          : {}),
        ...(typeof info.buildStatus?.lastError === "string" && info.buildStatus.lastError
          ? { lastError: info.buildStatus.lastError }
          : {}),
        ...(typeof info.buildStatus?.apkPath === "string" && info.buildStatus.apkPath
          ? { apkPath: info.buildStatus.apkPath }
          : {}),
      },
    };
  }
  return normalized;
}

/** Launches a mobile project on the target Android device via Wails IPC. */
export async function runProjectOnDevice(
  projectId: string,
  serial: string
): Promise<MobileRunResult> {
  const res = await invokeAppBinding(
    "RunProjectOnDevice",
    "Runtime Wails belum siap untuk menjalankan proyek mobile di perangkat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId,
    serial
  );
  const status: MobileRunStatus =
    res && VALID_MOBILE_RUN_STATUSES.has(res.status) ? res.status : "error";
  return {
    status,
    message: typeof res?.message === "string" ? res.message : "",
    ...(typeof res?.projectId === "string" && res.projectId ? { projectId: res.projectId } : {}),
    ...(typeof res?.serial === "string" && res.serial ? { serial: res.serial } : {}),
    ...(typeof res?.deviceName === "string" && res.deviceName
      ? { deviceName: res.deviceName }
      : {}),
    ...(typeof res?.applicationId === "string" && res.applicationId
      ? { applicationId: res.applicationId }
      : {}),
    ...(res?.projectType === "android-gradle" || res?.projectType === "flutter"
      ? { projectType: res.projectType }
      : {}),
    ...(typeof res?.detectedApkPath === "string" && res.detectedApkPath
      ? { detectedApkPath: res.detectedApkPath }
      : {}),
  };
}

/** Opens native file picker to select an existing APK file for a mobile project. */
export async function pickApkFile(projectId: string): Promise<ActionResult> {
  return invokeAppBinding(
    "PickAPKFile",
    "Runtime Wails belum siap untuk memilih file APK. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId
  );
}

/** Installs an APK file onto the target Android device and launches the project app. */
export async function installProjectApk(
  projectId: string,
  serial: string,
  apkPath: string
): Promise<ActionResult> {
  return invokeAppBinding(
    "InstallProjectAPK",
    "Runtime Wails belum siap untuk memasang APK ke perangkat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId,
    serial,
    apkPath
  );
}

/** Builds a debug APK and installs/launches it on the target Android device. */
export async function buildAndInstallProjectApk(
  projectId: string,
  serial: string
): Promise<ActionResult> {
  return invokeAppBinding(
    "BuildAndInstallProjectAPK",
    "Runtime Wails belum siap untuk membangun dan memasang APK. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId,
    serial
  );
}

/** Requests cancellation for an active mobile project APK build. */
export async function cancelProjectMobileBuild(projectId: string): Promise<ActionResult> {
  return invokeAppBinding(
    "CancelProjectMobileBuild",
    "Runtime Wails belum siap untuk membatalkan build APK. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId
  );
}

/** Sets up ADB reverse port forwarding bridges from the Android device to localhost. */
export async function setupDevicePortBridge(
  serial: string,
  ports: number[]
): Promise<ActionResult> {
  return invokeAppBinding(
    "SetupDevicePortBridge",
    "Runtime Wails belum siap untuk mengatur port bridge perangkat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    serial,
    ports
  );
}

/** Clears ADB reverse port forwarding rules on the specified Android device. */
export async function clearDevicePortBridge(serial: string): Promise<ActionResult> {
  return invokeAppBinding(
    "ClearDevicePortBridge",
    "Runtime Wails belum siap untuk membersihkan port bridge perangkat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    serial
  );
}

/** Pushes the local HavenAMP Root CA certificate to the Android device. */
export async function pushRootCaToDevice(serial: string): Promise<ActionResult> {
  return invokeAppBinding(
    "PushRootCAToDevice",
    "Runtime Wails belum siap untuk mengirim Root CA ke perangkat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    serial
  );
}

/** Registers a local reverse-proxy project forwarding *.test traffic to 127.0.0.1:<proxyPort>. */
export async function addProxyProject(
  rootPath: string,
  customDomain: string,
  proxyPort: number
): Promise<ProjectSyncResult> {
  return invokeAppBinding(
    "AddProxyProject",
    "Runtime Wails belum siap untuk menambahkan proyek reverse proxy. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    rootPath,
    customDomain,
    proxyPort
  );
}

/** Updates a reverse-proxy project's local target port (127.0.0.1:<proxyPort>) via Wails IPC. */
export async function updateProjectProxyPort(
  projectId: string,
  proxyPort: number
): Promise<ActionResult> {
  return invokeAppBinding(
    "UpdateProjectProxyPort",
    "Runtime Wails belum siap untuk memperbarui port target reverse proxy. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId,
    proxyPort
  );
}

/** Fetches on-demand Dev Server runtime statuses keyed by project ID. */
export async function getProjectDevServerStatuses(): Promise<
  Record<string, ProjectDevServerStatus>
> {
  if (
    typeof window === "undefined" ||
    typeof window.go?.main?.App?.GetProjectDevServerStatuses !== "function"
  ) {
    return {};
  }
  const raw = await invokeAppBinding(
    "GetProjectDevServerStatuses",
    "Runtime Wails belum siap untuk membaca status Dev Server proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return {};
  }
  const normalized: Record<string, ProjectDevServerStatus> = {};
  for (const [id, entry] of Object.entries(raw)) {
    if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
      continue;
    }
    const item = entry as Partial<ProjectDevServerStatus>;
    normalized[id] = {
      supported: Boolean(item.supported),
      running: Boolean(item.running),
      ...(typeof item.runtime === "string" && item.runtime ? { runtime: item.runtime } : {}),
      ...(typeof item.commandLabel === "string" && item.commandLabel
        ? { commandLabel: item.commandLabel }
        : {}),
      ...(typeof item.reason === "string" && item.reason ? { reason: item.reason } : {}),
      ...(typeof item.pid === "number" && Number.isInteger(item.pid) && item.pid > 0
        ? { pid: item.pid }
        : {}),
      ...(typeof item.startedAt === "string" && item.startedAt
        ? { startedAt: item.startedAt }
        : {}),
      ...(typeof item.lastError === "string" && item.lastError
        ? { lastError: item.lastError }
        : {}),
      ...(typeof item.lastOutput === "string" && item.lastOutput
        ? { lastOutput: item.lastOutput }
        : {}),
    };
  }
  return normalized;
}

/** Starts or stops an on-demand proxy project Dev Server under a Windows Job Object. */
export async function toggleProjectDevServer(
  projectId: string,
  enabled: boolean
): Promise<ActionResult> {
  return invokeAppBinding(
    "ToggleProjectDevServer",
    "Runtime Wails belum siap untuk mengatur Dev Server proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId,
    enabled
  );
}

function isLANIPCandidate(entry: unknown): entry is LANIPCandidate {
  if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
    return false;
  }
  const item = entry as Partial<Record<keyof LANIPCandidate, unknown>>;
  return (
    typeof item.ip === "string" &&
    typeof item.interfaceName === "string" &&
    typeof item.privateRfc1918 === "boolean" &&
    typeof item.virtual === "boolean" &&
    typeof item.score === "number" &&
    Number.isFinite(item.score)
  );
}

function normalizeNonNegativeInt(value: unknown): number {
  return typeof value === "number" && Number.isInteger(value) && value >= 0 ? value : 0;
}

/** Fetches active LAN IP candidates, Windows Private Firewall status, and stale LAN project counts. */
export async function getLANNetworkState(): Promise<LANNetworkState> {
  const res = await invokeAppBinding(
    "GetLANNetworkState",
    "Runtime Wails belum siap untuk membaca status jaringan LAN. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  const candidates = Array.isArray(res?.candidates)
    ? res.candidates.filter(isLANIPCandidate).map((c) => ({
        ip: c.ip,
        interfaceName: c.interfaceName,
        privateRfc1918: c.privateRfc1918,
        virtual: c.virtual,
        score: c.score,
      }))
    : [];
  return {
    currentIp: typeof res?.currentIp === "string" ? res.currentIp : "",
    candidates,
    firewallEnabled: Boolean(res?.firewallEnabled),
    firewallMessage: typeof res?.firewallMessage === "string" ? res.firewallMessage : "",
    httpPort: normalizeLANPort(res?.httpPort, 80),
    httpsPort: normalizeLANPort(res?.httpsPort, 443),
    needsIpSync: Boolean(res?.needsIpSync),
    staleLanProjectCount: normalizeNonNegativeInt(res?.staleLanProjectCount),
    activeLanCount: normalizeNonNegativeInt(res?.activeLanCount),
  };
}

/** Enables or disables Wi-Fi LAN access (sslip.io) for a project via Wails IPC. */
export async function toggleProjectLANAccess(
  projectId: string,
  enabled: boolean
): Promise<ActionResult> {
  return invokeAppBinding(
    "ToggleProjectLANAccess",
    "Runtime Wails belum siap untuk mengatur akses Wi-Fi LAN proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    projectId,
    enabled
  );
}

/** Updates all LAN-enabled projects to use the laptop's current active Wi-Fi LAN IP. */
export async function syncAllLANProjectIPs(): Promise<ActionResult> {
  return invokeAppBinding(
    "SyncAllLANProjectIPs",
    "Runtime Wails belum siap untuk menyinkronkan IP LAN proyek. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
}

/** Opens or closes the Windows Firewall rule for the Private network profile. */
export async function setLANFirewallAccess(enabled: boolean): Promise<ActionResult> {
  return invokeAppBinding(
    "SetLANFirewallAccess",
    "Runtime Wails belum siap untuk mengatur aturan Windows Firewall (Private). Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    enabled
  );
}

const VALID_LOGCAT_FILTERS = new Set<string>(LOGCAT_FILTERS.map((opt) => opt.value));
const VALID_LOGCAT_LEVELS = new Set<string>(["V", "D", "I", "W", "E", "F", "?"]);

function isLogcatFilter(raw: unknown): raw is LogcatFilter {
  return typeof raw === "string" && VALID_LOGCAT_FILTERS.has(raw);
}

function isLogcatLevel(raw: unknown): raw is LogcatLevel {
  return typeof raw === "string" && VALID_LOGCAT_LEVELS.has(raw);
}

function normalizeLogcatFilter(raw: unknown, fallback: LogcatFilter = "all"): LogcatFilter {
  return isLogcatFilter(raw) ? raw : fallback;
}

function normalizeLogcatLevel(raw: unknown): LogcatLevel {
  return isLogcatLevel(raw) ? raw : "?";
}

function normalizeLogcatEntry(raw: unknown): LogcatEntry | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return null;
  }
  const item = raw as Partial<Record<keyof LogcatEntry, unknown>>;
  if (
    typeof item.seq !== "number" ||
    !Number.isInteger(item.seq) ||
    item.seq < 0 ||
    typeof item.message !== "string"
  ) {
    return null;
  }
  return {
    seq: item.seq,
    level: normalizeLogcatLevel(item.level),
    message: item.message,
    ...(typeof item.timestamp === "string" && item.timestamp ? { timestamp: item.timestamp } : {}),
    ...(typeof item.tag === "string" && item.tag ? { tag: item.tag } : {}),
  };
}

function normalizeAppLogcatSnapshot(
  raw: unknown,
  fallbackFilter: LogcatFilter = "all"
): AppLogcatSnapshot {
  const item =
    raw && typeof raw === "object" && !Array.isArray(raw)
      ? (raw as Partial<Record<keyof AppLogcatSnapshot, unknown>>)
      : {};
  const entries: LogcatEntry[] = [];
  if (Array.isArray(item.entries)) {
    for (const candidate of item.entries) {
      const normalized = normalizeLogcatEntry(candidate);
      if (normalized) {
        entries.push(normalized);
      }
    }
  }
  return {
    running: Boolean(item.running),
    levelFilter: normalizeLogcatFilter(item.levelFilter, fallbackFilter),
    entries,
    totalBuffered: normalizeNonNegativeInt(item.totalBuffered),
    droppedCount: normalizeNonNegativeInt(item.droppedCount),
    ...(typeof item.serial === "string" && item.serial ? { serial: item.serial } : {}),
    ...(typeof item.applicationId === "string" && item.applicationId
      ? { applicationId: item.applicationId }
      : {}),
    ...(typeof item.pid === "number" && Number.isInteger(item.pid) && item.pid > 0
      ? { pid: item.pid }
      : {}),
    ...(item.appNotRunning ? { appNotRunning: true } : {}),
    ...(typeof item.error === "string" && item.error ? { error: item.error } : {}),
    ...(typeof item.startedAt === "string" && item.startedAt ? { startedAt: item.startedAt } : {}),
  };
}

/** Starts an on-demand adb logcat stream filtered to the target app PID. */
export async function startAppLogcat(serial: string, appId: string): Promise<AppLogcatSnapshot> {
  const res = await invokeAppBinding(
    "StartAppLogcat",
    "Runtime Wails belum siap untuk memulai App Logcat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    serial,
    appId
  );
  return normalizeAppLogcatSnapshot(res);
}

/** Stops the active on-demand adb logcat stream if running. */
export async function stopAppLogcat(): Promise<ActionResult> {
  return invokeAppBinding(
    "StopAppLogcat",
    "Runtime Wails belum siap untuk menghentikan App Logcat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
}

/** Fetches the latest buffered App Logcat snapshot for the requested severity filter. */
export async function getAppLogcatSnapshot(
  levelFilter: LogcatFilter
): Promise<AppLogcatSnapshot> {
  const res = await invokeAppBinding(
    "GetAppLogcatSnapshot",
    "Runtime Wails belum siap untuk membaca buffer App Logcat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    levelFilter
  );
  return normalizeAppLogcatSnapshot(res, normalizeLogcatFilter(levelFilter));
}

/** Clears buffered App Logcat lines in the backend ring buffer. */
export async function clearAppLogcat(): Promise<ActionResult> {
  return invokeAppBinding(
    "ClearAppLogcat",
    "Runtime Wails belum siap untuk membersihkan buffer App Logcat. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
}

const VALID_LOG_CATEGORIES: ReadonlySet<string> = new Set([
  "nginx",
  "php",
  "mysql",
  "app",
]);

const LOG_CATEGORY_DEFAULT_LABELS: Record<LogCategoryId, string> = {
  nginx: "Nginx",
  php: "PHP",
  mysql: "MySQL / MariaDB",
  app: "HavenAMP & Tunnel",
};

function normalizeNonNegativeNumber(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : 0;
}

function normalizeStringArray(raw: unknown): string[] | undefined {
  if (!Array.isArray(raw)) {
    return undefined;
  }
  const list = raw.filter((item): item is string => typeof item === "string");
  return list.length > 0 ? list : undefined;
}

function isLogCategoryId(raw: unknown): raw is LogCategoryId {
  return typeof raw === "string" && VALID_LOG_CATEGORIES.has(raw);
}

function normalizeActionResult(raw: unknown): ActionResult {
  const item =
    raw && typeof raw === "object" && !Array.isArray(raw)
      ? (raw as Partial<Record<keyof ActionResult, unknown>>)
      : {};
  const warnings = normalizeStringArray(item.warnings);
  return {
    success: Boolean(item.success),
    message: typeof item.message === "string" ? item.message : "",
    ...(typeof item.data === "string" ? { data: item.data } : {}),
    ...(warnings ? { warnings } : {}),
  };
}

function normalizeDatabaseImportStatus(raw: unknown): DatabaseImportStatus {
  const item =
    raw && typeof raw === "object" && !Array.isArray(raw)
      ? (raw as Partial<Record<keyof DatabaseImportStatus, unknown>>)
      : {};
  return {
    running: Boolean(item.running),
    bytesRead: normalizeNonNegativeNumber(item.bytesRead),
    totalBytes: normalizeNonNegativeNumber(item.totalBytes),
    ...(typeof item.database === "string" && item.database ? { database: item.database } : {}),
    ...(typeof item.fileName === "string" && item.fileName ? { fileName: item.fileName } : {}),
    ...(typeof item.filePath === "string" && item.filePath ? { filePath: item.filePath } : {}),
    ...(typeof item.isGzip === "boolean" ? { isGzip: item.isGzip } : {}),
    ...(typeof item.startedAt === "string" && item.startedAt ? { startedAt: item.startedAt } : {}),
    ...(typeof item.finishedAt === "string" && item.finishedAt
      ? { finishedAt: item.finishedAt }
      : {}),
    ...(typeof item.durationMs === "number" && Number.isFinite(item.durationMs) && item.durationMs >= 0
      ? { durationMs: item.durationMs }
      : {}),
    ...(typeof item.cancelled === "boolean" ? { cancelled: item.cancelled } : {}),
    ...(typeof item.completed === "boolean" ? { completed: item.completed } : {}),
    ...(typeof item.error === "string" && item.error ? { error: item.error } : {}),
  };
}

function normalizeLogDiskUsageReport(raw: unknown): LogDiskUsageReport {
  const item =
    raw && typeof raw === "object" && !Array.isArray(raw)
      ? (raw as Partial<Record<keyof LogDiskUsageReport, unknown>>)
      : {};
  const categories: LogCategoryUsage[] = [];
  if (Array.isArray(item.categories)) {
    for (const entry of item.categories) {
      if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
        continue;
      }
      const cat = entry as Partial<Record<keyof LogCategoryUsage, unknown>>;
      if (!isLogCategoryId(cat.category)) {
        continue;
      }
      categories.push({
        category: cat.category,
        label:
          typeof cat.label === "string" && cat.label.trim()
            ? cat.label
            : LOG_CATEGORY_DEFAULT_LABELS[cat.category],
        fileCount: normalizeNonNegativeInt(cat.fileCount),
        sizeBytes: normalizeNonNegativeNumber(cat.sizeBytes),
      });
    }
  }
  return {
    totalBytes: normalizeNonNegativeNumber(item.totalBytes),
    totalFiles: normalizeNonNegativeInt(item.totalFiles),
    categories,
    scannedAt: typeof item.scannedAt === "string" ? item.scannedAt : "",
  };
}

function normalizeLogCleanResult(raw: unknown): LogCleanResult {
  const item =
    raw && typeof raw === "object" && !Array.isArray(raw)
      ? (raw as Partial<Record<keyof LogCleanResult, unknown>>)
      : {};
  const categories = Array.isArray(item.categories)
    ? item.categories.filter(isLogCategoryId)
    : [];
  const warnings = normalizeStringArray(item.warnings);
  return {
    success: Boolean(item.success),
    message: typeof item.message === "string" ? item.message : "",
    freedBytes: normalizeNonNegativeNumber(item.freedBytes),
    cleanedFiles: normalizeNonNegativeInt(item.cleanedFiles),
    skippedFiles: normalizeNonNegativeInt(item.skippedFiles),
    categories,
    ...(warnings ? { warnings } : {}),
  };
}

/** Opens native file picker for .sql and .sql.gz database dump files. */
export async function pickSQLDumpFile(): Promise<ActionResult> {
  const res = await invokeAppBinding(
    "PickSQLDumpFile",
    "Runtime Wails belum siap untuk memilih file dump SQL. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  return normalizeActionResult(res);
}

/** Streams a .sql or .sql.gz dump file into the target MySQL database. */
export async function importDatabaseSQL(dbName: string, filePath: string): Promise<ActionResult> {
  const res = await invokeAppBinding(
    "ImportDatabaseSQL",
    "Runtime Wails belum siap untuk mengimpor dump SQL. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    dbName,
    filePath
  );
  return normalizeActionResult(res);
}

/** Requests cancellation for an active streaming SQL database import. */
export async function cancelDatabaseImport(): Promise<ActionResult> {
  const res = await invokeAppBinding(
    "CancelDatabaseImport",
    "Runtime Wails belum siap untuk membatalkan impor SQL. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  return normalizeActionResult(res);
}

/** Fetches the current streaming SQL import status snapshot. */
export async function getDatabaseImportStatus(): Promise<DatabaseImportStatus> {
  const res = await invokeAppBinding(
    "GetDatabaseImportStatus",
    "Runtime Wails belum siap untuk membaca status impor SQL. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  return normalizeDatabaseImportStatus(res);
}

/** Scans disk usage across Nginx, PHP, MySQL, and HavenAMP log folders on demand. */
export async function getLogDiskUsage(): Promise<LogDiskUsageReport> {
  const res = await invokeAppBinding(
    "GetLogDiskUsage",
    "Runtime Wails belum siap untuk memindai ukuran file log. Jalankan aplikasi lewat wails dev atau HavenAMP.exe."
  );
  return normalizeLogDiskUsageReport(res);
}

/** Clears log files for the selected categories (empty array clears all categories). */
export async function clearHavenAMPLogs(categories: LogCategoryId[]): Promise<LogCleanResult> {
  const res = await invokeAppBinding(
    "ClearHavenAMPLogs",
    "Runtime Wails belum siap untuk membersihkan file log. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    categories
  );
  return normalizeLogCleanResult(res);
}

function normalizePHPExtensionItem(raw: unknown): PHPExtensionItem | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return null;
  }
  const item = raw as Partial<Record<keyof PHPExtensionItem, unknown>>;
  const name = typeof item.name === "string" ? item.name.trim() : "";
  if (!name) {
    return null;
  }
  return {
    name,
    description: typeof item.description === "string" ? item.description : "",
    dllName: typeof item.dllName === "string" ? item.dllName : "",
    dllFound: Boolean(item.dllFound),
    enabled: Boolean(item.enabled),
    zend: Boolean(item.zend),
    curated: Boolean(item.curated),
  };
}

function normalizePHPExtensionsReport(raw: unknown): PHPExtensionsReport {
  const item =
    raw && typeof raw === "object" && !Array.isArray(raw)
      ? (raw as Partial<Record<keyof PHPExtensionsReport, unknown>>)
      : {};
  const extensions: PHPExtensionItem[] = [];
  if (Array.isArray(item.extensions)) {
    for (const candidate of item.extensions) {
      const normalized = normalizePHPExtensionItem(candidate);
      if (normalized) {
        extensions.push(normalized);
      }
    }
  }
  return {
    phpVersion: typeof item.phpVersion === "string" ? item.phpVersion : "",
    phpDir: typeof item.phpDir === "string" ? item.phpDir : "",
    iniPath: typeof item.iniPath === "string" ? item.iniPath : "",
    availableVersions: normalizeStringArray(item.availableVersions) ?? [],
    extensions,
    ...(typeof item.error === "string" && item.error ? { error: item.error } : {}),
  };
}

/** Reads PHP extension entries and php.ini metadata for the requested PHP version on demand. */
export async function getPHPExtensions(phpVersion: string): Promise<PHPExtensionsReport> {
  const res = await invokeAppBinding(
    "GetPHPExtensions",
    "Runtime Wails belum siap untuk membaca daftar ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    phpVersion
  );
  return normalizePHPExtensionsReport(res);
}

/** Atomically toggles one PHP extension in the target PHP version's php.ini via Wails IPC. */
export async function togglePHPExtension(
  phpVersion: string,
  name: string,
  enabled: boolean
): Promise<ActionResult> {
  const res = await invokeAppBinding(
    "TogglePHPVersionExtension",
    "Runtime Wails belum siap untuk mengubah ekstensi PHP. Jalankan aplikasi lewat wails dev atau HavenAMP.exe.",
    phpVersion,
    name,
    enabled
  );
  return normalizeActionResult(res);
}