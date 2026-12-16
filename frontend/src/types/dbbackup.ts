export type DatabaseSnapshotKind = "manual" | "pre-restore";

export interface DatabaseSnapshotInfo {
  fileName: string;
  dbName: string;
  kind: DatabaseSnapshotKind;
  createdAt: string;
  sizeBytes: number;
}

export interface DatabaseRestoreResult {
  restored: boolean;
  cancelled: boolean;
  targetDb: string;
  sourceFile: string;
  preRestoreBackup?: DatabaseSnapshotInfo;
  createdTargetDb: boolean;
  message: string;
}
