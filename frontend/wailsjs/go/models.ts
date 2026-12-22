export namespace appearance {
	
	export class Settings {
	    mode: string;
	    fileName: string;
	    mediaUrl: string;
	    panelOpacity: number;
	    overlayDim: number;
	    backdropBlur: number;
	    fitMode: string;
	    warning?: string;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mode = source["mode"];
	        this.fileName = source["fileName"];
	        this.mediaUrl = source["mediaUrl"];
	        this.panelOpacity = source["panelOpacity"];
	        this.overlayDim = source["overlayDim"];
	        this.backdropBlur = source["backdropBlur"];
	        this.fitMode = source["fitMode"];
	        this.warning = source["warning"];
	    }
	}
	export class SettingsInput {
	    mode: string;
	    panelOpacity: number;
	    overlayDim: number;
	    backdropBlur: number;
	    fitMode: string;
	
	    static createFrom(source: any = {}) {
	        return new SettingsInput(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mode = source["mode"];
	        this.panelOpacity = source["panelOpacity"];
	        this.overlayDim = source["overlayDim"];
	        this.backdropBlur = source["backdropBlur"];
	        this.fitMode = source["fitMode"];
	    }
	}

}

export namespace config {
	
	export class PortsConfig {
	    http: number;
	    https: number;
	    mysql: number;
	    phpCgiBase: number;
	
	    static createFrom(source: any = {}) {
	        return new PortsConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.http = source["http"];
	        this.https = source["https"];
	        this.mysql = source["mysql"];
	        this.phpCgiBase = source["phpCgiBase"];
	    }
	}
	export class AppConfig {
	    version: string;
	    firstRunCompleted: boolean;
	    activeWebServer: string;
	    activePhpVersion: string;
	    phpVersionPorts?: Record<string, number>;
	    phpVersionDirs?: Record<string, string>;
	    ports: PortsConfig;
	    phpPoolWorkers: number;
	    memoryProfile?: string;
	    syncUserPath: boolean;
	    minimizeToTray: boolean;
	    startMinimized?: boolean;
	    autoStartServices?: boolean;
	    skipMysqlOnStartAll?: boolean;
	    shareProvider: string;
	    mailpitSmtpPort?: number;
	    mailpitHttpPort?: number;
	    mailpitStorageMode?: string;
	    mailpitMaxMessages?: number;
	    activeMobileTarget?: string;
	    androidSdkPath?: string;
	    scrcpyPath?: string;
	
	    static createFrom(source: any = {}) {
	        return new AppConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.firstRunCompleted = source["firstRunCompleted"];
	        this.activeWebServer = source["activeWebServer"];
	        this.activePhpVersion = source["activePhpVersion"];
	        this.phpVersionPorts = source["phpVersionPorts"];
	        this.phpVersionDirs = source["phpVersionDirs"];
	        this.ports = this.convertValues(source["ports"], PortsConfig);
	        this.phpPoolWorkers = source["phpPoolWorkers"];
	        this.memoryProfile = source["memoryProfile"];
	        this.syncUserPath = source["syncUserPath"];
	        this.minimizeToTray = source["minimizeToTray"];
	        this.startMinimized = source["startMinimized"];
	        this.autoStartServices = source["autoStartServices"];
	        this.skipMysqlOnStartAll = source["skipMysqlOnStartAll"];
	        this.shareProvider = source["shareProvider"];
	        this.mailpitSmtpPort = source["mailpitSmtpPort"];
	        this.mailpitHttpPort = source["mailpitHttpPort"];
	        this.mailpitStorageMode = source["mailpitStorageMode"];
	        this.mailpitMaxMessages = source["mailpitMaxMessages"];
	        this.activeMobileTarget = source["activeMobileTarget"];
	        this.androidSdkPath = source["androidSdkPath"];
	        this.scrcpyPath = source["scrcpyPath"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace core {
	
	export class LANIPCandidate {
	    ip: string;
	    interfaceName: string;
	    privateRfc1918: boolean;
	    virtual: boolean;
	    score: number;
	
	    static createFrom(source: any = {}) {
	        return new LANIPCandidate(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ip = source["ip"];
	        this.interfaceName = source["interfaceName"];
	        this.privateRfc1918 = source["privateRfc1918"];
	        this.virtual = source["virtual"];
	        this.score = source["score"];
	    }
	}
	export class LogCategoryUsage {
	    category: string;
	    label: string;
	    fileCount: number;
	    sizeBytes: number;
	
	    static createFrom(source: any = {}) {
	        return new LogCategoryUsage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.category = source["category"];
	        this.label = source["label"];
	        this.fileCount = source["fileCount"];
	        this.sizeBytes = source["sizeBytes"];
	    }
	}
	export class LogCleanResult {
	    success: boolean;
	    message: string;
	    freedBytes: number;
	    cleanedFiles: number;
	    skippedFiles: number;
	    categories: string[];
	    warnings?: string[];
	
	    static createFrom(source: any = {}) {
	        return new LogCleanResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.success = source["success"];
	        this.message = source["message"];
	        this.freedBytes = source["freedBytes"];
	        this.cleanedFiles = source["cleanedFiles"];
	        this.skippedFiles = source["skippedFiles"];
	        this.categories = source["categories"];
	        this.warnings = source["warnings"];
	    }
	}
	export class LogDiskUsageReport {
	    totalBytes: number;
	    totalFiles: number;
	    categories: LogCategoryUsage[];
	    scannedAt: string;
	
	    static createFrom(source: any = {}) {
	        return new LogDiskUsageReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.totalBytes = source["totalBytes"];
	        this.totalFiles = source["totalFiles"];
	        this.categories = this.convertValues(source["categories"], LogCategoryUsage);
	        this.scannedAt = source["scannedAt"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class PortConflictInfo {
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
	
	    static createFrom(source: any = {}) {
	        return new PortConflictInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.serviceId = source["serviceId"];
	        this.serviceName = source["serviceName"];
	        this.port = source["port"];
	        this.pid = source["pid"];
	        this.processName = source["processName"];
	        this.executablePath = source["executablePath"];
	        this.canTerminate = source["canTerminate"];
	        this.blockedReason = source["blockedReason"];
	        this.suggestedPort = source["suggestedPort"];
	        this.message = source["message"];
	    }
	}
	export class PortStatus {
	    port: number;
	    inUse: boolean;
	    pid?: number;
	    processName?: string;
	    localAddr?: string;
	
	    static createFrom(source: any = {}) {
	        return new PortStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.port = source["port"];
	        this.inUse = source["inUse"];
	        this.pid = source["pid"];
	        this.processName = source["processName"];
	        this.localAddr = source["localAddr"];
	    }
	}

}

export namespace db {
	
	export class DatabaseInfo {
	    name: string;
	    tables: number;
	    sizeMb: number;
	
	    static createFrom(source: any = {}) {
	        return new DatabaseInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.tables = source["tables"];
	        this.sizeMb = source["sizeMb"];
	    }
	}

}

export namespace dbbackup {
	
	export class SnapshotInfo {
	    fileName: string;
	    dbName: string;
	    kind: string;
	    createdAt: string;
	    sizeBytes: number;
	
	    static createFrom(source: any = {}) {
	        return new SnapshotInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.fileName = source["fileName"];
	        this.dbName = source["dbName"];
	        this.kind = source["kind"];
	        this.createdAt = source["createdAt"];
	        this.sizeBytes = source["sizeBytes"];
	    }
	}
	export class RestoreResult {
	    restored: boolean;
	    cancelled: boolean;
	    targetDb: string;
	    sourceFile: string;
	    preRestoreBackup?: SnapshotInfo;
	    createdTargetDb: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new RestoreResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.restored = source["restored"];
	        this.cancelled = source["cancelled"];
	        this.targetDb = source["targetDb"];
	        this.sourceFile = source["sourceFile"];
	        this.preRestoreBackup = this.convertValues(source["preRestoreBackup"], SnapshotInfo);
	        this.createdTargetDb = source["createdTargetDb"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace diagnostics {
	
	export class PortConflictProcess {
	    serviceId: string;
	    serviceName: string;
	    port: number;
	    pid: number;
	    processName: string;
	    executablePath?: string;
	    canTerminate: boolean;
	    blockedReason?: string;
	    suggestedPort?: number;
	
	    static createFrom(source: any = {}) {
	        return new PortConflictProcess(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.serviceId = source["serviceId"];
	        this.serviceName = source["serviceName"];
	        this.port = source["port"];
	        this.pid = source["pid"];
	        this.processName = source["processName"];
	        this.executablePath = source["executablePath"];
	        this.canTerminate = source["canTerminate"];
	        this.blockedReason = source["blockedReason"];
	        this.suggestedPort = source["suggestedPort"];
	    }
	}
	export class CheckItem {
	    id: string;
	    title: string;
	    status: string;
	    summary: string;
	    details: string[];
	    conflicts?: PortConflictProcess[];
	    canSelfHeal: boolean;
	    requiresAdmin: boolean;
	    suggestedAction?: string;
	    suggestedPort?: number;
	
	    static createFrom(source: any = {}) {
	        return new CheckItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.title = source["title"];
	        this.status = source["status"];
	        this.summary = source["summary"];
	        this.details = source["details"];
	        this.conflicts = this.convertValues(source["conflicts"], PortConflictProcess);
	        this.canSelfHeal = source["canSelfHeal"];
	        this.requiresAdmin = source["requiresAdmin"];
	        this.suggestedAction = source["suggestedAction"];
	        this.suggestedPort = source["suggestedPort"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class HealResult {
	    checkId: string;
	    healed: boolean;
	    message: string;
	    recheck: CheckItem;
	
	    static createFrom(source: any = {}) {
	        return new HealResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.checkId = source["checkId"];
	        this.healed = source["healed"];
	        this.message = source["message"];
	        this.recheck = this.convertValues(source["recheck"], CheckItem);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class Report {
	    checkedAt: string;
	    overallStatus: string;
	    items: CheckItem[];
	
	    static createFrom(source: any = {}) {
	        return new Report(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.checkedAt = source["checkedAt"];
	        this.overallStatus = source["overallStatus"];
	        this.items = this.convertValues(source["items"], CheckItem);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace drivers {
	
	export class LogcatEntry {
	    seq: number;
	    timestamp?: string;
	    level: string;
	    tag?: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new LogcatEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.seq = source["seq"];
	        this.timestamp = source["timestamp"];
	        this.level = source["level"];
	        this.tag = source["tag"];
	        this.message = source["message"];
	    }
	}
	export class MobileDevice {
	    id: string;
	    serial: string;
	    name: string;
	    model?: string;
	    avdName?: string;
	    connection: string;
	    state: string;
	    running: boolean;
	    isActive: boolean;
	
	    static createFrom(source: any = {}) {
	        return new MobileDevice(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.serial = source["serial"];
	        this.name = source["name"];
	        this.model = source["model"];
	        this.avdName = source["avdName"];
	        this.connection = source["connection"];
	        this.state = source["state"];
	        this.running = source["running"];
	        this.isActive = source["isActive"];
	    }
	}
	export class MobileToolStatus {
	    adbFound: boolean;
	    adbPath: string;
	    emulatorFound: boolean;
	    emulatorPath: string;
	    scrcpyFound: boolean;
	    scrcpyPath: string;
	    sdkPath: string;
	    customSdkPath?: string;
	    customScrcpyPath?: string;
	
	    static createFrom(source: any = {}) {
	        return new MobileToolStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.adbFound = source["adbFound"];
	        this.adbPath = source["adbPath"];
	        this.emulatorFound = source["emulatorFound"];
	        this.emulatorPath = source["emulatorPath"];
	        this.scrcpyFound = source["scrcpyFound"];
	        this.scrcpyPath = source["scrcpyPath"];
	        this.sdkPath = source["sdkPath"];
	        this.customSdkPath = source["customSdkPath"];
	        this.customScrcpyPath = source["customScrcpyPath"];
	    }
	}
	export class MobileDevicesState {
	    tools: MobileToolStatus;
	    activeTargetId: string;
	    devices: MobileDevice[];
	    scannedAt: string;
	    scanError?: string;
	
	    static createFrom(source: any = {}) {
	        return new MobileDevicesState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tools = this.convertValues(source["tools"], MobileToolStatus);
	        this.activeTargetId = source["activeTargetId"];
	        this.devices = this.convertValues(source["devices"], MobileDevice);
	        this.scannedAt = source["scannedAt"];
	        this.scanError = source["scanError"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class MobileRunResult {
	    status: string;
	    message: string;
	    projectId?: string;
	    serial?: string;
	    deviceName?: string;
	    applicationId?: string;
	    projectType?: string;
	    detectedApkPath?: string;
	
	    static createFrom(source: any = {}) {
	        return new MobileRunResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status = source["status"];
	        this.message = source["message"];
	        this.projectId = source["projectId"];
	        this.serial = source["serial"];
	        this.deviceName = source["deviceName"];
	        this.applicationId = source["applicationId"];
	        this.projectType = source["projectType"];
	        this.detectedApkPath = source["detectedApkPath"];
	    }
	}
	
	export class PHPExtensionItem {
	    name: string;
	    description: string;
	    dllName: string;
	    dllFound: boolean;
	    enabled: boolean;
	    zend: boolean;
	    curated: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PHPExtensionItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.description = source["description"];
	        this.dllName = source["dllName"];
	        this.dllFound = source["dllFound"];
	        this.enabled = source["enabled"];
	        this.zend = source["zend"];
	        this.curated = source["curated"];
	    }
	}
	export class PHPExtensionsReport {
	    phpVersion: string;
	    phpDir: string;
	    iniPath: string;
	    availableVersions: string[];
	    extensions: PHPExtensionItem[];
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new PHPExtensionsReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.phpVersion = source["phpVersion"];
	        this.phpDir = source["phpDir"];
	        this.iniPath = source["iniPath"];
	        this.availableVersions = source["availableVersions"];
	        this.extensions = this.convertValues(source["extensions"], PHPExtensionItem);
	        this.error = source["error"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class PHPExtensionsResetResult {
	    enabledExtensions: string[];
	    disabledExtensions: string[];
	    verified: boolean;
	    restartRequired: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new PHPExtensionsResetResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabledExtensions = source["enabledExtensions"];
	        this.disabledExtensions = source["disabledExtensions"];
	        this.verified = source["verified"];
	        this.restartRequired = source["restartRequired"];
	        this.message = source["message"];
	    }
	}
	export class ServiceStatus {
	    id: string;
	    name: string;
	    installed: boolean;
	    running: boolean;
	    port: number;
	    pids: number[];
	    version: string;
	    memoryMB: number;
	    lastError?: string;
	
	    static createFrom(source: any = {}) {
	        return new ServiceStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.installed = source["installed"];
	        this.running = source["running"];
	        this.port = source["port"];
	        this.pids = source["pids"];
	        this.version = source["version"];
	        this.memoryMB = source["memoryMB"];
	        this.lastError = source["lastError"];
	    }
	}

}

export namespace installer {
	
	export class InstallResult {
	    kind: string;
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
	
	    static createFrom(source: any = {}) {
	        return new InstallResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.kind = source["kind"];
	        this.displayName = source["displayName"];
	        this.versionName = source["versionName"];
	        this.targetDir = source["targetDir"];
	        this.keptFiles = source["keptFiles"];
	        this.trimmedFiles = source["trimmedFiles"];
	        this.installedSizeMb = source["installedSizeMb"];
	        this.savedSizeMb = source["savedSizeMb"];
	        this.activated = source["activated"];
	        this.restarted = source["restarted"];
	        this.message = source["message"];
	    }
	}
	export class PackageInfo {
	    zipPath: string;
	    fileName: string;
	    kind: string;
	    displayName: string;
	    versionName: string;
	    totalFiles: number;
	    keptFiles: number;
	    trimmedFiles: number;
	    rawSizeMb: number;
	    trimmedSizeMb: number;
	    savedSizeMb: number;
	
	    static createFrom(source: any = {}) {
	        return new PackageInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.zipPath = source["zipPath"];
	        this.fileName = source["fileName"];
	        this.kind = source["kind"];
	        this.displayName = source["displayName"];
	        this.versionName = source["versionName"];
	        this.totalFiles = source["totalFiles"];
	        this.keptFiles = source["keptFiles"];
	        this.trimmedFiles = source["trimmedFiles"];
	        this.rawSizeMb = source["rawSizeMb"];
	        this.trimmedSizeMb = source["trimmedSizeMb"];
	        this.savedSizeMb = source["savedSizeMb"];
	    }
	}

}

export namespace main {
	
	export class ActionResult {
	    success: boolean;
	    message: string;
	    warnings?: string[];
	    data?: string;
	
	    static createFrom(source: any = {}) {
	        return new ActionResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.success = source["success"];
	        this.message = source["message"];
	        this.warnings = source["warnings"];
	        this.data = source["data"];
	    }
	}
	export class AppLogcatSnapshot {
	    running: boolean;
	    serial?: string;
	    applicationId?: string;
	    pid?: number;
	    levelFilter: string;
	    entries: drivers.LogcatEntry[];
	    totalBuffered: number;
	    droppedCount: number;
	    appNotRunning?: boolean;
	    error?: string;
	    startedAt?: string;
	
	    static createFrom(source: any = {}) {
	        return new AppLogcatSnapshot(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.serial = source["serial"];
	        this.applicationId = source["applicationId"];
	        this.pid = source["pid"];
	        this.levelFilter = source["levelFilter"];
	        this.entries = this.convertValues(source["entries"], drivers.LogcatEntry);
	        this.totalBuffered = source["totalBuffered"];
	        this.droppedCount = source["droppedCount"];
	        this.appNotRunning = source["appNotRunning"];
	        this.error = source["error"];
	        this.startedAt = source["startedAt"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DashboardState {
	    runtimeRoot: string;
	    appVersion: string;
	    config: config.AppConfig;
	    services: drivers.ServiceStatus[];
	    projectCount: number;
	    missingBinaries: string[];
	    helperAvailable: boolean;
	    ready: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DashboardState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.runtimeRoot = source["runtimeRoot"];
	        this.appVersion = source["appVersion"];
	        this.config = this.convertValues(source["config"], config.AppConfig);
	        this.services = this.convertValues(source["services"], drivers.ServiceStatus);
	        this.projectCount = source["projectCount"];
	        this.missingBinaries = source["missingBinaries"];
	        this.helperAvailable = source["helperAvailable"];
	        this.ready = source["ready"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DatabaseImportStatus {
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
	
	    static createFrom(source: any = {}) {
	        return new DatabaseImportStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.database = source["database"];
	        this.fileName = source["fileName"];
	        this.filePath = source["filePath"];
	        this.isGzip = source["isGzip"];
	        this.bytesRead = source["bytesRead"];
	        this.totalBytes = source["totalBytes"];
	        this.startedAt = source["startedAt"];
	        this.finishedAt = source["finishedAt"];
	        this.durationMs = source["durationMs"];
	        this.cancelled = source["cancelled"];
	        this.completed = source["completed"];
	        this.error = source["error"];
	    }
	}
	export class DatabaseOverview {
	    mysql: drivers.ServiceStatus;
	    host: string;
	    port: number;
	    defaultUser: string;
	    dataDir: string;
	    adminerAvailable: boolean;
	    adminerPath: string;
	    adminerDomain: string;
	    adminerUrl: string;
	
	    static createFrom(source: any = {}) {
	        return new DatabaseOverview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mysql = this.convertValues(source["mysql"], drivers.ServiceStatus);
	        this.host = source["host"];
	        this.port = source["port"];
	        this.defaultUser = source["defaultUser"];
	        this.dataDir = source["dataDir"];
	        this.adminerAvailable = source["adminerAvailable"];
	        this.adminerPath = source["adminerPath"];
	        this.adminerDomain = source["adminerDomain"];
	        this.adminerUrl = source["adminerUrl"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class PHPVersionsOverview {
	    globalVersionId: string;
	    globalPort: number;
	    phpRunning: boolean;
	    versions: runtimecontrol.PHPVersionInfo[];
	
	    static createFrom(source: any = {}) {
	        return new PHPVersionsOverview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.globalVersionId = source["globalVersionId"];
	        this.globalPort = source["globalPort"];
	        this.phpRunning = source["phpRunning"];
	        this.versions = this.convertValues(source["versions"], runtimecontrol.PHPVersionInfo);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DomainPHPVersionResult {
	    project: vhost.Project;
	    projects: vhost.Project[];
	    overview: PHPVersionsOverview;
	    nginxValidated: boolean;
	    nginxReloaded: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new DomainPHPVersionResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.project = this.convertValues(source["project"], vhost.Project);
	        this.projects = this.convertValues(source["projects"], vhost.Project);
	        this.overview = this.convertValues(source["overview"], PHPVersionsOverview);
	        this.nginxValidated = source["nginxValidated"];
	        this.nginxReloaded = source["nginxReloaded"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class LANNetworkState {
	    currentIp: string;
	    candidates: core.LANIPCandidate[];
	    firewallEnabled: boolean;
	    firewallMessage: string;
	    httpPort: number;
	    httpsPort: number;
	    needsIpSync: boolean;
	    staleLanProjectCount: number;
	    activeLanCount: number;
	
	    static createFrom(source: any = {}) {
	        return new LANNetworkState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.currentIp = source["currentIp"];
	        this.candidates = this.convertValues(source["candidates"], core.LANIPCandidate);
	        this.firewallEnabled = source["firewallEnabled"];
	        this.firewallMessage = source["firewallMessage"];
	        this.httpPort = source["httpPort"];
	        this.httpsPort = source["httpsPort"];
	        this.needsIpSync = source["needsIpSync"];
	        this.staleLanProjectCount = source["staleLanProjectCount"];
	        this.activeLanCount = source["activeLanCount"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class LogContent {
	    sourceId: string;
	    path: string;
	    lines: string[];
	
	    static createFrom(source: any = {}) {
	        return new LogContent(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.sourceId = source["sourceId"];
	        this.path = source["path"];
	        this.lines = source["lines"];
	    }
	}
	export class LogSource {
	    id: string;
	    label: string;
	    path: string;
	
	    static createFrom(source: any = {}) {
	        return new LogSource(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.label = source["label"];
	        this.path = source["path"];
	    }
	}
	export class MailpitRecipientSummary {
	    address: string;
	    name: string;
	    total: number;
	    unread: number;
	    latestOtp?: string;
	
	    static createFrom(source: any = {}) {
	        return new MailpitRecipientSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.address = source["address"];
	        this.name = source["name"];
	        this.total = source["total"];
	        this.unread = source["unread"];
	        this.latestOtp = source["latestOtp"];
	    }
	}
	export class MailpitStatus {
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
	
	    static createFrom(source: any = {}) {
	        return new MailpitStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.installed = source["installed"];
	        this.running = source["running"];
	        this.binaryPath = source["binaryPath"];
	        this.webmailUrl = source["webmailUrl"];
	        this.directWebUrl = source["directWebUrl"];
	        this.smtpPort = source["smtpPort"];
	        this.httpPort = source["httpPort"];
	        this.storageMode = source["storageMode"];
	        this.maxMessages = source["maxMessages"];
	        this.totalMessages = source["totalMessages"];
	        this.unreadMessages = source["unreadMessages"];
	        this.recipients = this.convertValues(source["recipients"], MailpitRecipientSummary);
	        this.statusError = source["statusError"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ModuleCard {
	    id: string;
	    name: string;
	    category: string;
	    installed: boolean;
	    active: boolean;
	    comingSoon: boolean;
	    description: string;
	    binaryPath: string;
	
	    static createFrom(source: any = {}) {
	        return new ModuleCard(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.category = source["category"];
	        this.installed = source["installed"];
	        this.active = source["active"];
	        this.comingSoon = source["comingSoon"];
	        this.description = source["description"];
	        this.binaryPath = source["binaryPath"];
	    }
	}
	export class ModulesState {
	    activePhpVersion: string;
	    phpIniPath: string;
	    phpVersions: sys.PHPVersion[];
	    phpExtensions: sys.PHPExtension[];
	    modules: ModuleCard[];
	
	    static createFrom(source: any = {}) {
	        return new ModulesState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.activePhpVersion = source["activePhpVersion"];
	        this.phpIniPath = source["phpIniPath"];
	        this.phpVersions = this.convertValues(source["phpVersions"], sys.PHPVersion);
	        this.phpExtensions = this.convertValues(source["phpExtensions"], sys.PHPExtension);
	        this.modules = this.convertValues(source["modules"], ModuleCard);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class PHPVersionSwitchResult {
	    overview: PHPVersionsOverview;
	    nginxValidated: boolean;
	    nginxReloaded: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new PHPVersionSwitchResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.overview = this.convertValues(source["overview"], PHPVersionsOverview);
	        this.nginxValidated = source["nginxValidated"];
	        this.nginxReloaded = source["nginxReloaded"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class ProjectSyncResult {
	    project?: vhost.Project;
	    projects: vhost.Project[];
	    hostsSynced: boolean;
	    nginxReloaded: boolean;
	    warning?: string;
	
	    static createFrom(source: any = {}) {
	        return new ProjectSyncResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.project = this.convertValues(source["project"], vhost.Project);
	        this.projects = this.convertValues(source["projects"], vhost.Project);
	        this.hostsSynced = source["hostsSynced"];
	        this.nginxReloaded = source["nginxReloaded"];
	        this.warning = source["warning"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SettingsPayload {
	    httpPort: number;
	    httpsPort: number;
	    mysqlPort: number;
	    phpCgiBasePort: number;
	    phpPoolWorkers: number;
	    memoryProfile?: string;
	    syncUserPath: boolean;
	    minimizeToTray: boolean;
	    startMinimized?: boolean;
	    autoStartServices?: boolean;
	    skipMysqlOnStartAll?: boolean;
	    mailpitSmtpPort?: number;
	    mailpitHttpPort?: number;
	    mailpitStorageMode?: string;
	    mailpitMaxMessages?: number;
	
	    static createFrom(source: any = {}) {
	        return new SettingsPayload(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.httpPort = source["httpPort"];
	        this.httpsPort = source["httpsPort"];
	        this.mysqlPort = source["mysqlPort"];
	        this.phpCgiBasePort = source["phpCgiBasePort"];
	        this.phpPoolWorkers = source["phpPoolWorkers"];
	        this.memoryProfile = source["memoryProfile"];
	        this.syncUserPath = source["syncUserPath"];
	        this.minimizeToTray = source["minimizeToTray"];
	        this.startMinimized = source["startMinimized"];
	        this.autoStartServices = source["autoStartServices"];
	        this.skipMysqlOnStartAll = source["skipMysqlOnStartAll"];
	        this.mailpitSmtpPort = source["mailpitSmtpPort"];
	        this.mailpitHttpPort = source["mailpitHttpPort"];
	        this.mailpitStorageMode = source["mailpitStorageMode"];
	        this.mailpitMaxMessages = source["mailpitMaxMessages"];
	    }
	}
	export class SettingsResult {
	    config: config.AppConfig;
	    restarted?: string[];
	    warnings?: string[];
	    pathSynced: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SettingsResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.config = this.convertValues(source["config"], config.AppConfig);
	        this.restarted = source["restarted"];
	        this.warnings = source["warnings"];
	        this.pathSynced = source["pathSynced"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace project {
	
	export class CreateRequest {
	    name: string;
	    template: string;
	    parentDir?: string;
	    createDb: boolean;
	    dbName?: string;
	    runMigrate: boolean;
	
	    static createFrom(source: any = {}) {
	        return new CreateRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.template = source["template"];
	        this.parentDir = source["parentDir"];
	        this.createDb = source["createDb"];
	        this.dbName = source["dbName"];
	        this.runMigrate = source["runMigrate"];
	    }
	}
	export class CreateResult {
	    project: vhost.Project;
	    projects: vhost.Project[];
	    dbCreated: boolean;
	    dbName?: string;
	    migrated: boolean;
	    hostsSynced: boolean;
	    nginxReloaded: boolean;
	    warnings?: string[];
	
	    static createFrom(source: any = {}) {
	        return new CreateResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.project = this.convertValues(source["project"], vhost.Project);
	        this.projects = this.convertValues(source["projects"], vhost.Project);
	        this.dbCreated = source["dbCreated"];
	        this.dbName = source["dbName"];
	        this.migrated = source["migrated"];
	        this.hostsSynced = source["hostsSynced"];
	        this.nginxReloaded = source["nginxReloaded"];
	        this.warnings = source["warnings"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace runtimecontrol {
	
	export class NginxValidationResult {
	    valid: boolean;
	    output: string;
	    errorFile?: string;
	    errorLine?: number;
	    errorMessage?: string;
	
	    static createFrom(source: any = {}) {
	        return new NginxValidationResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.valid = source["valid"];
	        this.output = source["output"];
	        this.errorFile = source["errorFile"];
	        this.errorLine = source["errorLine"];
	        this.errorMessage = source["errorMessage"];
	    }
	}
	export class PHPVersionInfo {
	    id: string;
	    version: string;
	    label: string;
	    dir: string;
	    phpExePath: string;
	    cgiExePath: string;
	    iniPath: string;
	    extDir: string;
	    port: number;
	    isGlobal: boolean;
	    running: boolean;
	    legacy: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PHPVersionInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.version = source["version"];
	        this.label = source["label"];
	        this.dir = source["dir"];
	        this.phpExePath = source["phpExePath"];
	        this.cgiExePath = source["cgiExePath"];
	        this.iniPath = source["iniPath"];
	        this.extDir = source["extDir"];
	        this.port = source["port"];
	        this.isGlobal = source["isGlobal"];
	        this.running = source["running"];
	        this.legacy = source["legacy"];
	    }
	}

}

export namespace setup {
	
	export class HealthCheckItem {
	    key: string;
	    title: string;
	    status: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new HealthCheckItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.title = source["title"];
	        this.status = source["status"];
	        this.message = source["message"];
	    }
	}
	export class HealthReport {
	    // Go type: time
	    checkedAt: any;
	    overallStatus: string;
	    binSizeMb: number;
	    totalSizeMb: number;
	    items: HealthCheckItem[];
	
	    static createFrom(source: any = {}) {
	        return new HealthReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.checkedAt = this.convertValues(source["checkedAt"], null);
	        this.overallStatus = source["overallStatus"];
	        this.binSizeMb = source["binSizeMb"];
	        this.totalSizeMb = source["totalSizeMb"];
	        this.items = this.convertValues(source["items"], HealthCheckItem);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class StepResult {
	    key: string;
	    title: string;
	    status: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new StepResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.title = source["title"];
	        this.status = source["status"];
	        this.message = source["message"];
	    }
	}
	export class Report {
	    ready: boolean;
	    config: config.AppConfig;
	    missingBinaries: string[];
	    steps: StepResult[];
	
	    static createFrom(source: any = {}) {
	        return new Report(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ready = source["ready"];
	        this.config = this.convertValues(source["config"], config.AppConfig);
	        this.missingBinaries = source["missingBinaries"];
	        this.steps = this.convertValues(source["steps"], StepResult);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace share {
	
	export class TunnelInfo {
	    provider: string;
	    projectId: string;
	    domain: string;
	    publicUrl: string;
	    targetUrl: string;
	    pid: number;
	    running: boolean;
	    // Go type: time
	    startedAt?: any;
	    lastError?: string;
	
	    static createFrom(source: any = {}) {
	        return new TunnelInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.provider = source["provider"];
	        this.projectId = source["projectId"];
	        this.domain = source["domain"];
	        this.publicUrl = source["publicUrl"];
	        this.targetUrl = source["targetUrl"];
	        this.pid = source["pid"];
	        this.running = source["running"];
	        this.startedAt = this.convertValues(source["startedAt"], null);
	        this.lastError = source["lastError"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Status {
	    provider: string;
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
	
	    static createFrom(source: any = {}) {
	        return new Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.provider = source["provider"];
	        this.installed = source["installed"];
	        this.binaryPath = source["binaryPath"];
	        this.cloudflareInstalled = source["cloudflareInstalled"];
	        this.cloudflareBinaryPath = source["cloudflareBinaryPath"];
	        this.ngrokInstalled = source["ngrokInstalled"];
	        this.ngrokBinaryPath = source["ngrokBinaryPath"];
	        this.ngrokConfigPath = source["ngrokConfigPath"];
	        this.ngrokAuthConfigured = source["ngrokAuthConfigured"];
	        this.ngrokAuthMasked = source["ngrokAuthMasked"];
	        this.activeCount = source["activeCount"];
	        this.tunnels = this.convertValues(source["tunnels"], TunnelInfo);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace ssl {
	
	export class Status {
	    rootExists: boolean;
	    rootTrusted: boolean;
	    rootCertPath: string;
	    commonName: string;
	
	    static createFrom(source: any = {}) {
	        return new Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.rootExists = source["rootExists"];
	        this.rootTrusted = source["rootTrusted"];
	        this.rootCertPath = source["rootCertPath"];
	        this.commonName = source["commonName"];
	    }
	}

}

export namespace sys {
	
	export class PHPExtension {
	    name: string;
	    enabled: boolean;
	    zend: boolean;
	    available: boolean;
	    lineNumber?: number;
	
	    static createFrom(source: any = {}) {
	        return new PHPExtension(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.enabled = source["enabled"];
	        this.zend = source["zend"];
	        this.available = source["available"];
	        this.lineNumber = source["lineNumber"];
	    }
	}
	export class PHPQuickConfig {
	    uploadMaxFilesize: string;
	    postMaxSize: string;
	    memoryLimit: string;
	    displayErrors: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PHPQuickConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.uploadMaxFilesize = source["uploadMaxFilesize"];
	        this.postMaxSize = source["postMaxSize"];
	        this.memoryLimit = source["memoryLimit"];
	        this.displayErrors = source["displayErrors"];
	    }
	}
	export class PHPVersion {
	    name: string;
	    path: string;
	    hasCgi: boolean;
	    hasCli: boolean;
	    active: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PHPVersion(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.hasCgi = source["hasCgi"];
	        this.hasCli = source["hasCli"];
	        this.active = source["active"];
	    }
	}

}

export namespace updater {
	
	export class ApplyResult {
	    success: boolean;
	    requiresRestart: boolean;
	    kind: string;
	    component?: string;
	    appliedFiles?: string[];
	    backupPaths?: string[];
	    restartedServices?: string[];
	    helperScriptPath?: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ApplyResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.success = source["success"];
	        this.requiresRestart = source["requiresRestart"];
	        this.kind = source["kind"];
	        this.component = source["component"];
	        this.appliedFiles = source["appliedFiles"];
	        this.backupPaths = source["backupPaths"];
	        this.restartedServices = source["restartedServices"];
	        this.helperScriptPath = source["helperScriptPath"];
	        this.message = source["message"];
	    }
	}
	export class ReleaseAsset {
	    name: string;
	    downloadUrl: string;
	    size: number;
	    kind: string;
	    component?: string;
	    label: string;
	
	    static createFrom(source: any = {}) {
	        return new ReleaseAsset(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.downloadUrl = source["downloadUrl"];
	        this.size = source["size"];
	        this.kind = source["kind"];
	        this.component = source["component"];
	        this.label = source["label"];
	    }
	}
	export class UpdateCheckResult {
	    currentVersion: string;
	    latestVersion: string;
	    tagName: string;
	    releaseName: string;
	    releaseUrl: string;
	    releaseNotes: string;
	    publishedAt: string;
	    assetSize: number;
	    updateAvailable: boolean;
	    checksumsUrl?: string;
	    assets: ReleaseAsset[];
	
	    static createFrom(source: any = {}) {
	        return new UpdateCheckResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.currentVersion = source["currentVersion"];
	        this.latestVersion = source["latestVersion"];
	        this.tagName = source["tagName"];
	        this.releaseName = source["releaseName"];
	        this.releaseUrl = source["releaseUrl"];
	        this.releaseNotes = source["releaseNotes"];
	        this.publishedAt = source["publishedAt"];
	        this.assetSize = source["assetSize"];
	        this.updateAvailable = source["updateAvailable"];
	        this.checksumsUrl = source["checksumsUrl"];
	        this.assets = this.convertValues(source["assets"], ReleaseAsset);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace vhost {
	
	export class Project {
	    id: string;
	    name: string;
	    domain: string;
	    rootPath: string;
	    documentRoot: string;
	    framework: string;
	    type?: string;
	    proxyPort?: number;
	    phpVersion?: string;
	    sslEnabled: boolean;
	    lanAccess?: boolean;
	    lanIp?: string;
	    autoManaged: boolean;
	    // Go type: time
	    createdAt: any;
	    // Go type: time
	    updatedAt: any;
	
	    static createFrom(source: any = {}) {
	        return new Project(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.domain = source["domain"];
	        this.rootPath = source["rootPath"];
	        this.documentRoot = source["documentRoot"];
	        this.framework = source["framework"];
	        this.type = source["type"];
	        this.proxyPort = source["proxyPort"];
	        this.phpVersion = source["phpVersion"];
	        this.sslEnabled = source["sslEnabled"];
	        this.lanAccess = source["lanAccess"];
	        this.lanIp = source["lanIp"];
	        this.autoManaged = source["autoManaged"];
	        this.createdAt = this.convertValues(source["createdAt"], null);
	        this.updatedAt = this.convertValues(source["updatedAt"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

