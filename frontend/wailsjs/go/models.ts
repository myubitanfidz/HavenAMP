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
	    ports: PortsConfig;
	    phpPoolWorkers: number;
	    syncUserPath: boolean;
	    minimizeToTray: boolean;
	    shareProvider: string;
	
	    static createFrom(source: any = {}) {
	        return new AppConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.firstRunCompleted = source["firstRunCompleted"];
	        this.activeWebServer = source["activeWebServer"];
	        this.activePhpVersion = source["activePhpVersion"];
	        this.ports = this.convertValues(source["ports"], PortsConfig);
	        this.phpPoolWorkers = source["phpPoolWorkers"];
	        this.syncUserPath = source["syncUserPath"];
	        this.minimizeToTray = source["minimizeToTray"];
	        this.shareProvider = source["shareProvider"];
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
	
	export class PortConflictInfo {
	    serviceId: string;
	    serviceName: string;
	    port: number;
	    pid: number;
	    processName: string;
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

export namespace diagnostics {
	
	export class CheckItem {
	    id: string;
	    title: string;
	    status: string;
	    summary: string;
	    details: string[];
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
	        this.canSelfHeal = source["canSelfHeal"];
	        this.requiresAdmin = source["requiresAdmin"];
	        this.suggestedAction = source["suggestedAction"];
	        this.suggestedPort = source["suggestedPort"];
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
	
	    static createFrom(source: any = {}) {
	        return new ActionResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.success = source["success"];
	        this.message = source["message"];
	        this.warnings = source["warnings"];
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
	    syncUserPath: boolean;
	    minimizeToTray: boolean;
	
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
	        this.syncUserPath = source["syncUserPath"];
	        this.minimizeToTray = source["minimizeToTray"];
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
	    sslEnabled: boolean;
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
	        this.sslEnabled = source["sslEnabled"];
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

