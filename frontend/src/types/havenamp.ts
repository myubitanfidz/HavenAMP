export type NavPage = "home" | "projects" | "database" | "mailpit" | "devices" | "logs" | "diagnostics" | "settings";

export type MailpitStorageMode = "persistent" | "ephemeral";

export interface PortsConfig {
  http: number;
  https: number;
  mysql: number;
  phpCgiBase: number;
}

export type ShareProvider = "cloudflare" | "ngrok";

export type MemoryProfile = "balanced" | "low";

export interface AppConfig {
  version: string;
  firstRunCompleted: boolean;
  activeWebServer: string;
  activePhpVersion: string;
  phpVersionPorts?: Record<string, number>;
  phpVersionDirs?: Record<string, string>;
  ports: PortsConfig;
  phpPoolWorkers: number;
  memoryProfile?: MemoryProfile;
  syncUserPath: boolean;
  minimizeToTray: boolean;
  startMinimized?: boolean;
  autoStartServices?: boolean;
  skipMysqlOnStartAll?: boolean;
  shareProvider?: ShareProvider;
  mailpitSmtpPort?: number;
  mailpitHttpPort?: number;
  mailpitStorageMode?: "persistent" | "ephemeral" | string;
  mailpitMaxMessages?: number;
  activeMobileTarget?: string;
  androidSdkPath?: string;
  scrcpyPath?: string;
}

export interface SettingsPayload {
  httpPort: number;
  httpsPort: number;
  mysqlPort: number;
  phpCgiBasePort: number;
  phpPoolWorkers: number;
  memoryProfile?: MemoryProfile;
  syncUserPath: boolean;
  minimizeToTray: boolean;
  startMinimized?: boolean;
  autoStartServices?: boolean;
  skipMysqlOnStartAll?: boolean;
  mailpitSmtpPort?: number;
  mailpitHttpPort?: number;
  mailpitStorageMode?: "persistent" | "ephemeral" | string;
  mailpitMaxMessages?: number;
}

export interface MailpitRecipientSummary {
  address: string;
  name: string;
  total: number;
  unread: number;
  latestOtp?: string;
}

export interface MailpitStatus {
  installed: boolean;
  running: boolean;
  binaryPath: string;
  webmailUrl: string;
  directWebUrl: string;
  smtpPort: number;
  httpPort: number;
  storageMode: string;
  maxMessages: number;
  totalMessages: number;
  unreadMessages: number;
  recipients: MailpitRecipientSummary[];
  statusError?: string;
}

export interface SettingsResult {
  config: AppConfig;
  restarted?: string[];
  warnings?: string[];
  pathSynced: boolean;
}

export interface HealthCheckItem {
  key: string;
  title: string;
  status: "ok" | "warning" | "error";
  message: string;
}

export interface HealthReport {
  checkedAt: string;
  overallStatus: "ok" | "warning" | "error";
  binSizeMb: number;
  totalSizeMb: number;
  items: HealthCheckItem[];
}

export interface ServiceStatus {
  id: string;
  name: string;
  installed: boolean;
  running: boolean;
  port: number;
  pids: number[];
  version: string;
  memoryMB: number;
  lastError?: string;
}

export interface DashboardState {
  runtimeRoot: string;
  appVersion: string;
  config: AppConfig;
  services: ServiceStatus[];
  projectCount: number;
  missingBinaries: string[];
  helperAvailable: boolean;
  ready: boolean;
}

export interface ActionResult {
  success: boolean;
  message: string;
  data?: string;
  warnings?: string[];
}

export interface SetupStepResult {
  key: string;
  title: string;
  status: string;
  message: string;
}

export interface SetupReport {
  ready: boolean;
  config: AppConfig;
  missingBinaries: string[];
  steps: SetupStepResult[];
}

export interface SSLStatus {
  rootExists: boolean;
  rootTrusted: boolean;
  rootCertPath: string;
  commonName: string;
}

export interface TunnelInfo {
  projectId: string;
  domain: string;
  provider?: ShareProvider;
  publicUrl: string;
  targetUrl: string;
  pid: number;
  running: boolean;
  startedAt?: string;
  lastError?: string;
}

export interface ShareStatus {
  provider: ShareProvider;
  installed: boolean;
  binaryPath: string;
  cloudflareInstalled: boolean;
  cloudflareBinaryPath: string;
  ngrokInstalled: boolean;
  ngrokBinaryPath: string;
  ngrokConfigPath: string;
  ngrokAuthConfigured: boolean;
  ngrokAuthMasked?: string;
  activeCount: number;
  tunnels: TunnelInfo[];
}

export interface ShareDownloadProgress {
  provider?: ShareProvider;
  stage?: string;
  downloaded: number;
  total: number;
  percent: number;
}

export type ProjectType = "php" | "proxy";

export interface Project {
  id: string;
  name: string;
  domain: string;
  rootPath: string;
  documentRoot: string;
  framework: string;
  type?: ProjectType;
  proxyPort?: number;
  phpVersion?: string;
  sslEnabled: boolean;
  lanAccess?: boolean;
  lanIp?: string;
  autoManaged: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface LANIPCandidate {
  ip: string;
  interfaceName: string;
  privateRfc1918: boolean;
  virtual: boolean;
  score: number;
}

export interface LANNetworkState {
  currentIp: string;
  candidates: LANIPCandidate[];
  firewallEnabled: boolean;
  firewallMessage: string;
  httpPort: number;
  httpsPort: number;
  needsIpSync: boolean;
  staleLanProjectCount: number;
  activeLanCount: number;
}

export interface ProjectSyncResult {
  project?: Project;
  projects: Project[];
  hostsSynced: boolean;
  nginxReloaded: boolean;
  warning?: string;
}

export interface DatabaseInfo {
  name: string;
  tables: number;
  sizeMb: number;
}

export interface DatabaseOverview {
  mysql: ServiceStatus;
  host: string;
  port: number;
  defaultUser: string;
  dataDir: string;
  adminerAvailable: boolean;
  adminerPath: string;
  adminerDomain: string;
  adminerUrl: string;
}

export interface PHPVersion {
  name: string;
  path: string;
  hasCgi: boolean;
  hasCli: boolean;
  active: boolean;
}

export interface PHPExtension {
  name: string;
  enabled: boolean;
  zend: boolean;
  available: boolean;
  lineNumber?: number;
}

export interface ModuleCard {
  id: string;
  name: string;
  category: string;
  installed: boolean;
  active: boolean;
  comingSoon: boolean;
  description: string;
  binaryPath: string;
}

export interface ModulesState {
  activePhpVersion: string;
  phpIniPath: string;
  phpVersions: PHPVersion[];
  phpExtensions: PHPExtension[];
  modules: ModuleCard[];
}

export interface ZipPackageInfo {
  zipPath: string;
  fileName: string;
  kind: "php" | "nginx" | "mysql" | "adminer";
  displayName: string;
  versionName: string;
  totalFiles: number;
  keptFiles: number;
  trimmedFiles: number;
  rawSizeMb: number;
  trimmedSizeMb: number;
  savedSizeMb: number;
}

export interface ZipInstallResult {
  kind: "php" | "nginx" | "mysql" | "adminer";
  displayName: string;
  versionName: string;
  targetDir: string;
  keptFiles: number;
  trimmedFiles: number;
  installedSizeMb: number;
  savedSizeMb: number;
  activated: boolean;
  restarted: boolean;
  message: string;
}

export interface LogSource {
  id: string;
  label: string;
  path: string;
}

export interface LogContent {
  sourceId: string;
  path: string;
  lines: string[];
}

export interface PortStatus {
  port: number;
  inUse: boolean;
  pid?: number;
  processName?: string;
  localAddr?: string;
}

export type UpdatePackageKind = "core" | "full" | "component";

export type UpdateComponentKind = "" | "nginx" | "php" | "mysql" | "adminer";

export interface UpdateAsset {
  name: string;
  downloadUrl: string;
  size: number;
  kind: UpdatePackageKind;
  component?: UpdateComponentKind;
  label: string;
}

export interface UpdateCheckResult {
  currentVersion: string;
  latestVersion: string;
  tagName: string;
  releaseName: string;
  releaseUrl: string;
  releaseNotes: string;
  publishedAt: string;
  assetSize?: number;
  updateAvailable: boolean;
  checksumsUrl?: string;
  assets: UpdateAsset[];
}

export interface UpdateProgressEvent {
  stage: string;
  message: string;
  downloaded: number;
  total: number;
  percent: number;
}

export interface UpdateApplyResult {
  success: boolean;
  requiresRestart: boolean;
  kind: UpdatePackageKind;
  component?: UpdateComponentKind;
  appliedFiles?: string[];
  backupPaths?: string[];
  restartedServices?: string[];
  helperScriptPath?: string;
  message: string;
}

export interface PHPQuickConfig {
  uploadMaxFilesize: string;
  postMaxSize: string;
  memoryLimit: string;
  displayErrors: boolean;
}

export interface PortConflictInfo {
  serviceId: string;
  serviceName: string;
  port: number;
  pid: number;
  processName: string;
  executablePath?: string;
  canTerminate: boolean;
  blockedReason?: string;
  suggestedPort?: number;
  message: string;
}

export type ProjectTemplate = "starter" | "empty" | "laravel";

export interface CreateProjectRequest {
  name: string;
  template: ProjectTemplate;
  parentDir?: string;
  createDb: boolean;
  dbName?: string;
  runMigrate: boolean;
}

export interface CreateProjectProgress {
  stage: string;
  line: string;
  percent?: number;
}

export interface CreateProjectResult {
  project: Project;
  projects: Project[];
  dbCreated: boolean;
  dbName?: string;
  migrated: boolean;
  hostsSynced: boolean;
  nginxReloaded: boolean;
  warnings?: string[];
}

export interface PHPExtensionItem {
  name: string;
  description: string;
  dllName: string;
  dllFound: boolean;
  enabled: boolean;
  zend: boolean;
  curated: boolean;
}

export interface PHPExtensionsReport {
  phpVersion: string;
  phpDir: string;
  iniPath: string;
  availableVersions: string[];
  extensions: PHPExtensionItem[];
  error?: string;
}

export interface ProjectQueueStatus {
  running: boolean;
  pid?: number;
  phpVersion?: string;
  startedAt?: string;
  lastError?: string;
  lastOutput?: string;
}

export interface ProjectDevServerStatus {
  supported: boolean;
  runtime?: string;
  commandLabel?: string;
  reason?: string;
  running: boolean;
  pid?: number;
  startedAt?: string;
  lastError?: string;
  lastOutput?: string;
}

export type MobileConnectionType = "usb" | "wifi" | "avd";
export type MobileDeviceState = "device" | "offline" | "unauthorized" | "stopped" | string;

export interface MobileToolStatus {
  adbFound: boolean;
  adbPath: string;
  emulatorFound: boolean;
  emulatorPath: string;
  scrcpyFound: boolean;
  scrcpyPath: string;
  sdkPath: string;
  customSdkPath?: string;
  customScrcpyPath?: string;
}

export interface MobileDevice {
  id: string;
  serial: string;
  name: string;
  model?: string;
  avdName?: string;
  connection: MobileConnectionType;
  state: MobileDeviceState;
  running: boolean;
  isActive: boolean;
}

export interface MobileDevicesState {
  tools: MobileToolStatus;
  activeTargetId: string;
  devices: MobileDevice[];
  scannedAt: string;
  scanError?: string;
}

export type MobileProjectType = "android-gradle" | "flutter";
export type MobileBuildStage =
  | "idle"
  | "building"
  | "installing"
  | "launching"
  | "failed"
  | "canceled";

export interface MobileBuildStatus {
  running: boolean;
  stage?: MobileBuildStage;
  lastError?: string;
  apkPath?: string;
}

export interface ProjectMobileInfo {
  isMobile: boolean;
  projectType?: MobileProjectType;
  applicationId?: string;
  detectedApkPath?: string;
  canBuild: boolean;
  buildStatus: MobileBuildStatus;
}

export type MobileRunStatus = "launched" | "apk_missing" | "device_offline" | "error";

export interface MobileRunResult {
  status: MobileRunStatus;
  message: string;
  projectId?: string;
  serial?: string;
  deviceName?: string;
  applicationId?: string;
  projectType?: MobileProjectType;
  detectedApkPath?: string;
}

export type LogcatFilter = "all" | "warn" | "error";
export type LogcatLevel = "V" | "D" | "I" | "W" | "E" | "F" | "?";

export interface LogcatEntry {
  seq: number;
  timestamp?: string;
  level: LogcatLevel;
  tag?: string;
  message: string;
}

export interface AppLogcatSnapshot {
  running: boolean;
  serial?: string;
  applicationId?: string;
  pid?: number;
  levelFilter: LogcatFilter;
  entries: LogcatEntry[];
  totalBuffered: number;
  droppedCount: number;
  appNotRunning?: boolean;
  error?: string;
  startedAt?: string;
}

export interface DatabaseImportStatus {
  running: boolean;
  database?: string;
  fileName?: string;
  filePath?: string;
  isGzip?: boolean;
  bytesRead: number;
  totalBytes: number;
  startedAt?: string;
  finishedAt?: string;
  durationMs?: number;
  cancelled?: boolean;
  completed?: boolean;
  error?: string;
}

export type LogCategoryId = "nginx" | "php" | "mysql" | "app";

export interface LogCategoryUsage {
  category: LogCategoryId;
  label: string;
  fileCount: number;
  sizeBytes: number;
}

export interface LogDiskUsageReport {
  totalBytes: number;
  totalFiles: number;
  categories: LogCategoryUsage[];
  scannedAt: string;
}

export interface LogCleanResult {
  success: boolean;
  message: string;
  freedBytes: number;
  cleanedFiles: number;
  skippedFiles: number;
  categories: LogCategoryId[];
  warnings?: string[];
}