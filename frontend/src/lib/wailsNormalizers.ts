import type { PHPVersionsOverview } from "../types/runtimeControl";
import type {
  ActionResult,
  AppLogcatSnapshot,
  DatabaseImportStatus,
  LANIPCandidate,
  LANNetworkState,
  LogCategoryId,
  LogCategoryUsage,
  LogCleanResult,
  LogDiskUsageReport,
  LogcatEntry,
  LogcatFilter,
  LogcatLevel,
  MailpitStatus,
  MobileBuildStage,
  MobileDevicesState,
  MobileRunResult,
  MobileRunStatus,
  PHPExtensionItem,
  PHPExtensionsReport,
  ProjectDevServerStatus,
  ProjectMobileInfo,
  ProjectQueueStatus,
} from "../types/havenamp";
import { normalizeLANPort } from "./lanAccessHelpers";
import { LOGCAT_FILTERS } from "./logcatHelpers";
import {
  DEFAULT_MAILPIT_HTTP_PORT,
  DEFAULT_MAILPIT_MAX_MESSAGES,
  DEFAULT_MAILPIT_SMTP_PORT,
  normalizeMailpitStorageMode,
} from "./mailpitHelpers";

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

const VALID_LOGCAT_FILTERS = new Set<string>(LOGCAT_FILTERS.map((opt) => opt.value));
const VALID_LOGCAT_LEVELS = new Set<string>(["V", "D", "I", "W", "E", "F", "?"]);
const VALID_LOG_CATEGORIES: ReadonlySet<string> = new Set(["nginx", "php", "mysql", "app"]);

const LOG_CATEGORY_DEFAULT_LABELS: Record<LogCategoryId, string> = {
  nginx: "Nginx",
  php: "PHP",
  mysql: "MySQL / MariaDB",
  app: "HavenAMP & Tunnel",
};

function normalizeNonNegativeInt(value: unknown): number {
  return typeof value === "number" && Number.isInteger(value) && value >= 0 ? value : 0;
}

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

export function normalizePHPVersionsOverview(res: PHPVersionsOverview | undefined): PHPVersionsOverview {
  return {
    globalVersionId: res?.globalVersionId ?? "",
    globalPort: res?.globalPort ?? 0,
    phpRunning: Boolean(res?.phpRunning),
    versions: Array.isArray(res?.versions) ? res.versions : [],
  };
}

export function normalizeMailpitStatus(res: MailpitStatus | undefined): MailpitStatus {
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
}

export function normalizeProjectQueueStatuses(
  raw: Record<string, ProjectQueueStatus> | undefined
): Record<string, ProjectQueueStatus> {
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

export function normalizeProjectDevServerStatuses(
  raw: Record<string, ProjectDevServerStatus> | undefined
): Record<string, ProjectDevServerStatus> {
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

export function normalizeMobileDevicesState(
  res: MobileDevicesState | undefined
): MobileDevicesState {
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
}

export function normalizeProjectMobileInfos(
  res: Record<string, ProjectMobileInfo> | undefined
): Record<string, ProjectMobileInfo> {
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

export function normalizeMobileRunResult(res: MobileRunResult | undefined): MobileRunResult {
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

export function normalizeLANNetworkState(res: LANNetworkState | undefined): LANNetworkState {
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

export function normalizeLogcatFilter(raw: unknown, fallback: LogcatFilter = "all"): LogcatFilter {
  return typeof raw === "string" && VALID_LOGCAT_FILTERS.has(raw) ? (raw as LogcatFilter) : fallback;
}

function normalizeLogcatLevel(raw: unknown): LogcatLevel {
  return typeof raw === "string" && VALID_LOGCAT_LEVELS.has(raw) ? (raw as LogcatLevel) : "?";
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

export function normalizeAppLogcatSnapshot(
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

export function normalizeActionResult(raw: unknown): ActionResult {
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

export function normalizeDatabaseImportStatus(raw: unknown): DatabaseImportStatus {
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
    ...(typeof item.durationMs === "number" &&
    Number.isFinite(item.durationMs) &&
    item.durationMs >= 0
      ? { durationMs: item.durationMs }
      : {}),
    ...(typeof item.cancelled === "boolean" ? { cancelled: item.cancelled } : {}),
    ...(typeof item.completed === "boolean" ? { completed: item.completed } : {}),
    ...(typeof item.error === "string" && item.error ? { error: item.error } : {}),
  };
}

export function normalizeLogDiskUsageReport(raw: unknown): LogDiskUsageReport {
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

export function normalizeLogCleanResult(raw: unknown): LogCleanResult {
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

export function normalizePHPExtensionsReport(raw: unknown): PHPExtensionsReport {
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
