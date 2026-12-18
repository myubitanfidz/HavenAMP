export type DiagnosticCheckID =
  | 'ntfs_acl'
  | 'ssl_root_ca'
  | 'port_conflicts'
  | 'hosts_helper';

export type DiagnosticStatus = 'healthy' | 'warning' | 'critical';

export interface DiagnosticPortConflict {
  serviceId: string;
  serviceName: string;
  port: number;
  pid: number;
  processName: string;
  executablePath?: string;
  canTerminate: boolean;
  blockedReason?: string;
  suggestedPort?: number;
}

export interface DiagnosticCheckItem {
  id: DiagnosticCheckID;
  title: string;
  status: DiagnosticStatus;
  summary: string;
  details: string[];
  conflicts?: DiagnosticPortConflict[];
  canSelfHeal: boolean;
  requiresAdmin: boolean;
  suggestedAction?: string;
  suggestedPort?: number;
}

export interface DiagnosticReport {
  checkedAt: string;
  overallStatus: DiagnosticStatus;
  items: DiagnosticCheckItem[];
}

export interface DiagnosticHealResult {
  checkId: DiagnosticCheckID;
  healed: boolean;
  message: string;
  recheck: DiagnosticCheckItem;
}
