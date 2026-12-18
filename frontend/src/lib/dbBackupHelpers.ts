import type { DatabaseSnapshotKind } from "../types/dbbackup";

const VALID_DB_NAME_RE = /^[a-zA-Z0-9_$-]{1,64}$/;
const CLONE_DB_NAME_RE = /^[a-zA-Z0-9_]{1,64}$/;
const MAX_DB_NAME_LENGTH = 64;
const PRE_RESTORE_NAME_RE = /^([a-zA-Z0-9_$-]+)-pre-restore-(\d{8}-\d{6})\.sql\.gz$/i;
const MANUAL_SNAPSHOT_NAME_RE = /^([a-zA-Z0-9_$-]+)-(\d{8}-\d{6})\.sql\.gz$/i;

export const SYSTEM_DATABASES = new Set([
  "information_schema",
  "performance_schema",
  "mysql",
  "sys",
]);

export interface ParsedSnapshotFileName {
  dbName: string;
  kind: DatabaseSnapshotKind;
  timestampRaw: string;
}

/** Returns true when name matches a protected MySQL/MariaDB system schema. */
export function isSystemDatabase(name: string): boolean {
  const cleaned = name.trim().toLowerCase();
  return cleaned === "" || SYSTEM_DATABASES.has(cleaned);
}

/** Filters system schemas and unsafe names, deduplicates, and sorts alphabetically. */
export function filterUserDatabases(names: readonly string[]): string[] {
  const seen = new Set<string>();
  const filtered: string[] = [];
  for (const raw of names) {
    const trimmed = raw.trim();
    if (!trimmed || !VALID_DB_NAME_RE.test(trimmed) || isSystemDatabase(trimmed)) {
      continue;
    }
    if (!seen.has(trimmed)) {
      seen.add(trimmed);
      filtered.push(trimmed);
    }
  }
  return filtered.sort((a, b) => a.localeCompare(b));
}

/** Formats archive byte sizes into compact human-readable units. */
export function formatSnapshotSize(sizeBytes: number): string {
  if (!Number.isFinite(sizeBytes) || sizeBytes <= 0) {
    return "0 B";
  }
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = sizeBytes;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx += 1;
  }
  const decimals = unitIdx === 0 ? 0 : value >= 100 ? 0 : value >= 10 ? 1 : 2;
  return `${value.toFixed(decimals)} ${units[unitIdx]}`;
}

/** Parses deterministic snapshot filenames (<db>-<ts>.sql.gz or <db>-pre-restore-<ts>.sql.gz). */
export function parseSnapshotFileName(fileName: string): ParsedSnapshotFileName | null {
  if (
    !fileName ||
    fileName.includes("..") ||
    fileName.includes("/") ||
    fileName.includes("\\") ||
    fileName.includes(":")
  ) {
    return null;
  }

  const preMatch = PRE_RESTORE_NAME_RE.exec(fileName);
  if (preMatch) {
    return {
      dbName: preMatch[1],
      kind: "pre-restore",
      timestampRaw: preMatch[2],
    };
  }

  const manualMatch = MANUAL_SNAPSHOT_NAME_RE.exec(fileName);
  if (manualMatch) {
    return {
      dbName: manualMatch[1],
      kind: "manual",
      timestampRaw: manualMatch[2],
    };
  }

  return null;
}

/** Formats RFC3339 snapshot creation timestamps safely for UI display. */
export function formatSnapshotTimestamp(isoString: string): string {
  const trimmed = isoString.trim();
  if (!trimmed) {
    return "-";
  }
  const dt = new Date(trimmed);
  if (Number.isNaN(dt.getTime())) {
    return "-";
  }
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${dt.getFullYear()}-${pad(dt.getMonth() + 1)}-${pad(dt.getDate())} ${pad(
    dt.getHours()
  )}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`;
}

/** Suggests a valid target database name (<source>_copy) clamped to 64 characters. */
export function suggestCloneDatabaseName(sourceName: string): string {
  const suffix = "_copy";
  const maxPrefixLen = MAX_DB_NAME_LENGTH - suffix.length;
  const cleaned = sourceName.trim().replace(/[^a-zA-Z0-9_]/g, "_");
  const prefix = cleaned.slice(0, maxPrefixLen) || "db";
  return `${prefix}${suffix}`;
}

/** Validates target database name for streaming clone against charset, system schemas, and existing DBs. */
export function validateCloneTargetName(
  targetName: string,
  sourceName: string,
  existingNames: readonly string[]
): string | null {
  const target = targetName.trim();
  const source = sourceName.trim();
  if (!target) {
    return "Nama database target wajib diisi.";
  }
  if (target.length > MAX_DB_NAME_LENGTH) {
    return `Maksimal ${MAX_DB_NAME_LENGTH} karakter.`;
  }
  if (!CLONE_DB_NAME_RE.test(target)) {
    return "Gunakan hanya huruf, angka, dan underscore (_).";
  }
  if (isSystemDatabase(target)) {
    return `Nama database sistem "${target}" tidak diperbolehkan.`;
  }
  if (source && target.toLowerCase() === source.toLowerCase()) {
    return "Nama target harus berbeda dari database sumber.";
  }
  const targetLower = target.toLowerCase();
  if (existingNames.some((name) => name.trim().toLowerCase() === targetLower)) {
    return `Database "${target}" sudah ada.`;
  }
  return null;
}
