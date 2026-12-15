import type {
  DiagnosticCheckID,
  DiagnosticHealResult,
  DiagnosticReport,
} from "../types/diagnostics";
import type {
  ActionResult,
  AppConfig,
  CreateProjectRequest,
  CreateProjectResult,
  DashboardState,
  DatabaseInfo,
  DatabaseOverview,
  HealthReport,
  LogContent,
  LogSource,
  ModulesState,
  PHPQuickConfig,
  PortConflictInfo,
  PortStatus,
  Project,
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

interface WailsAppBindings {
  GetAppVersion(): Promise<string>;
  GetDashboardState(): Promise<DashboardState>;
  CheckForUpdates(): Promise<UpdateCheckResult>;
  ApplyUpdateAsset(assetName: string, downloadUrl: string): Promise<UpdateApplyResult>;
  RunFirstTimeSetup(): Promise<SetupReport>;
  RunDiagnostics(): Promise<DiagnosticReport>;
  RunDiagnosticSelfHeal(checkId: DiagnosticCheckID): Promise<DiagnosticHealResult>;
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
  RelocateProject(id: string, newRootPath: string): Promise<ProjectSyncResult>;
  RemoveProject(id: string): Promise<ProjectSyncResult>;
  SyncAllVHostsAndHosts(): Promise<ProjectSyncResult>;
  OpenProjectInBrowser(domain: string): Promise<void>;
  OpenAdminer(): Promise<ActionResult>;
  ListDatabases(): Promise<DatabaseInfo[]>;
  CreateDatabase(name: string): Promise<void>;
  DropDatabase(name: string): Promise<void>;
  ImportDatabaseSQL(dbName: string, sqlFilePath: string): Promise<void>;
  ExportDatabaseSQL(dbName: string, outFilePath: string): Promise<void>;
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
  OpenProjectTerminal(projectPath: string): Promise<void>;
  OpenProjectInVSCode(projectPath: string): Promise<void>;
  GetPHPQuickConfig(): Promise<PHPQuickConfig>;
  UpdatePHPQuickConfig(input: PHPQuickConfig): Promise<PHPQuickConfig>;
  GetPortConflicts(): Promise<PortConflictInfo[]>;
  SwitchToSafePorts(): Promise<SettingsResult>;
  IsRootCATrusted(): Promise<boolean>;
  GetDefaultProjectsDir(): Promise<string>;
  CreateProject(req: CreateProjectRequest): Promise<CreateProjectResult>;
  CancelProjectCreate(): Promise<void>;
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