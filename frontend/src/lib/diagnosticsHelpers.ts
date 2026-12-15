import type {
  DiagnosticCheckID,
  DiagnosticCheckItem,
  DiagnosticHealResult,
  DiagnosticReport,
  DiagnosticStatus,
} from "../types/diagnostics";

export const DIAGNOSTIC_CHECK_ORDER: readonly DiagnosticCheckID[] = [
  "ntfs_acl",
  "ssl_root_ca",
  "port_conflicts",
  "hosts_helper",
];

/** Computes the highest severity across diagnostic items (critical > warning > healthy). */
export function computeOverallDiagnosticStatus(
  items: readonly DiagnosticCheckItem[]
): DiagnosticStatus {
  let overall: DiagnosticStatus = "healthy";
  for (const item of items) {
    if (item.status === "critical") {
      return "critical";
    }
    if (item.status === "healthy") {
      continue;
    }
    overall = "warning";
  }
  return overall;
}

/** Immutably applies a self-heal recheck item onto a report and recalculates overallStatus. */
export function applyHealResultToReport(
  report: DiagnosticReport,
  result: DiagnosticHealResult
): DiagnosticReport {
  const items = report.items.map((item) => {
    if (item.id === result.checkId) {
      return {
        ...result.recheck,
        details: [...(result.recheck.details ?? [])],
      };
    }
    return {
      ...item,
      details: [...(item.details ?? [])],
    };
  });

  return {
    checkedAt: report.checkedAt,
    overallStatus: computeOverallDiagnosticStatus(items),
    items,
  };
}

/** Counts diagnostic check items by severity status. */
export function summarizeStatusCounts(items: readonly DiagnosticCheckItem[]): {
  healthy: number;
  warning: number;
  critical: number;
} {
  let healthy = 0;
  let warning = 0;
  let critical = 0;
  for (const item of items) {
    if (item.status === "critical") {
      critical += 1;
    } else if (item.status === "healthy") {
      healthy += 1;
    } else {
      warning += 1;
    }
  }
  return { healthy, warning, critical };
}

/** Returns Indonesian label, semantic CSS class, and icon key for a diagnostic status. */
export function getStatusMeta(status: DiagnosticStatus): {
  label: string;
  colorClass: string;
  icon: string;
} {
  switch (status) {
    case "critical":
      return {
        label: "Kritis",
        colorClass: "diag-status-critical",
        icon: "x-circle",
      };
    case "warning":
      return {
        label: "Peringatan",
        colorClass: "diag-status-warning",
        icon: "alert-triangle",
      };
    case "healthy":
      return {
        label: "Sehat",
        colorClass: "diag-status-healthy",
        icon: "check-circle",
      };
  }
}

function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

/** Formats an ISO timestamp into a local string like "Hari ini pukul HH:mm:ss". */
export function formatDiagnosticTime(isoString: string, now: Date = new Date()): string {
  const trimmed = isoString.trim();
  if (!trimmed) {
    return "-";
  }
  const parsed = new Date(trimmed);
  if (Number.isNaN(parsed.getTime())) {
    return "-";
  }

  const timeStr = `${pad2(parsed.getHours())}:${pad2(parsed.getMinutes())}:${pad2(parsed.getSeconds())}`;
  const isSameDay =
    parsed.getFullYear() === now.getFullYear() &&
    parsed.getMonth() === now.getMonth() &&
    parsed.getDate() === now.getDate();

  if (isSameDay) {
    return `Hari ini pukul ${timeStr}`;
  }

  const dateStr = new Intl.DateTimeFormat("id-ID", {
    day: "numeric",
    month: "short",
    year: "numeric",
  }).format(parsed);

  return `${dateStr} pukul ${timeStr}`;
}
