export type DiagnosticCheckID =
  | 'ntfs_acl'
  | 'ssl_root_ca'
  | 'port_conflicts'
  | 'hosts_helper';

export type DiagnosticStatus = 'healthy' | 'warning' | 'critical';

export interface DiagnosticCheckItem {
  id: DiagnosticCheckID;
  title: string;
  status: DiagnosticStatus;
  summary: string;
  details: string[];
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
