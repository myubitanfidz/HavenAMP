import type { LogCleanResult } from "../types/havenamp";

/** Formats byte counts into compact human-readable units (B, KB, MB, GB). */
export function formatByteSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return "0 B";
  }
  const units = ["B", "KB", "MB", "GB"];
  let value = bytes;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx += 1;
  }
  const decimals = unitIdx === 0 ? 0 : value >= 100 ? 0 : value >= 10 ? 1 : 2;
  return `${value.toFixed(decimals)} ${units[unitIdx]}`;
}

/** Returns a clamped integer progress percentage between 0 and 100. */
export function calculateProgressPercent(bytesRead: number, totalBytes: number): number {
  if (
    !Number.isFinite(bytesRead) ||
    !Number.isFinite(totalBytes) ||
    bytesRead <= 0 ||
    totalBytes <= 0
  ) {
    return 0;
  }
  return Math.min(100, Math.max(0, Math.round((bytesRead / totalBytes) * 100)));
}

/** Extracts the base filename from Windows or POSIX paths, ignoring trailing slashes. */
export function extractWindowsFileName(filePath: string): string {
  const trimmed = filePath.trim().replace(/[\\/]+$/, "");
  if (!trimmed) {
    return "";
  }
  const parts = trimmed.split(/[\\/]/);
  const last = parts[parts.length - 1] ?? "";
  if (/^[a-zA-Z]:$/.test(last)) {
    return "";
  }
  return last;
}

/** Checks whether a path ends with .sql or .sql.gz (case-insensitive) with a valid non-empty stem. */
export function isSupportedSQLDumpPath(filePath: string): boolean {
  const baseName = extractWindowsFileName(filePath);
  if (!baseName) {
    return false;
  }
  const lower = baseName.toLowerCase();
  let stem = "";
  if (lower.endsWith(".sql.gz")) {
    stem = lower.slice(0, -".sql.gz".length);
  } else if (lower.endsWith(".sql")) {
    stem = lower.slice(0, -".sql".length);
  } else {
    return false;
  }
  return stem !== "" && stem !== "." && stem !== "..";
}

/** Formats a log cleanup result into UI feedback tone and concise message. */
export function summarizeLogCleanResult(result: LogCleanResult): {
  tone: "ok" | "warn" | "err";
  message: string;
} {
  if (!result.success) {
    return {
      tone: "err",
      message: result.message || "Gagal membersihkan file log.",
    };
  }
  const freed = formatByteSize(result.freedBytes);
  const cleaned = Math.max(0, Math.trunc(result.cleanedFiles));
  const skipped = Math.max(0, Math.trunc(result.skippedFiles));
  if (cleaned === 0 && skipped === 0 && result.message) {
    return {
      tone: "ok",
      message: result.message,
    };
  }
  if (skipped > 0) {
    return {
      tone: "warn",
      message: `Dibebaskan ${freed} (${cleaned} file dibersihkan, ${skipped} file sedang terkunci dan dilewati).`,
    };
  }
  return {
    tone: "ok",
    message: `Dibebaskan ${freed} (${cleaned} file dibersihkan).`,
  };
}
