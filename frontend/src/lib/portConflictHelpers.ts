export interface TerminablePortConflict {
  pid: number;
  canTerminate?: boolean;
}

/** Builds a stable UI state key for one conflicting (port, pid) entry. */
export function portConflictKey(port: number, pid: number): string {
  return `${port}:${pid}`;
}

/** Returns true only when the conflicting entry holds a killable non-system external PID. */
export function isProcessTerminable(conflict: TerminablePortConflict | null | undefined): boolean {
  if (!conflict || !Number.isInteger(conflict.pid) || conflict.pid <= 4) {
    return false;
  }
  return Boolean(conflict.canTerminate);
}

/** Resolves tooltip text explaining why a port conflict process is protected from termination. */
export function getProtectedBadgeTitle(blockedReason?: string): string {
  const trimmed = blockedReason?.trim();
  return trimmed
    ? `${trimmed} — tidak dapat dihentikan dari HavenAMP.`
    : "Proses sistem terlindungi — tidak dapat dihentikan dari HavenAMP.";
}
