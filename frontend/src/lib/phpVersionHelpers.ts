import type { PHPVersionInfo, PHPVersionsOverview } from "../types/runtimeControl";

export const PHP_VERSION_GLOBAL = "global";

export interface DomainPHPResolvedStatus {
  selection: string;
  mode: "global" | "override";
  effectiveId: string;
  effectiveLabel: string;
  port: number;
  endpoint: string;
  running: boolean;
  missingOverride: boolean;
}

export function formatPHPVersionLabel(info: Pick<PHPVersionInfo, "id" | "version" | "label" | "legacy">): string {
  const label = (info.label || "").trim();
  if (label) {
    return label;
  }
  const ver = (info.version || "").trim();
  if (ver) {
    return `PHP ${ver}`;
  }
  if (info.legacy || info.id === "default") {
    return "PHP Default";
  }
  return info.id || "PHP";
}

export function formatFastCGIEndpoint(port: number): string {
  if (!Number.isFinite(port) || port <= 0) {
    return "-";
  }
  return `127.0.0.1:${Math.trunc(port)}`;
}

export function normalizeDomainPHPSelection(phpVersion?: string): string {
  const trimmed = (phpVersion || "").trim();
  if (!trimmed || trimmed.toLowerCase() === PHP_VERSION_GLOBAL) {
    return PHP_VERSION_GLOBAL;
  }
  return trimmed;
}

export function findPHPVersionById(
  versions: PHPVersionInfo[],
  targetId?: string
): PHPVersionInfo | undefined {
  const trimmed = (targetId || "").trim().toLowerCase();
  if (!trimmed) {
    return undefined;
  }
  return versions.find((v) => v.id.toLowerCase() === trimmed);
}

export function resolveDomainPHPStatus(
  projectPHPVersion: string | undefined,
  overview: PHPVersionsOverview | null | undefined
): DomainPHPResolvedStatus {
  const selection = normalizeDomainPHPSelection(projectPHPVersion);
  const versions = overview?.versions ?? [];
  const globalMatch =
    findPHPVersionById(versions, overview?.globalVersionId) ??
    versions.find((v) => v.isGlobal) ??
    versions[0];

  if (selection === PHP_VERSION_GLOBAL) {
    const port = globalMatch?.port ?? overview?.globalPort ?? 0;
    return {
      selection: PHP_VERSION_GLOBAL,
      mode: "global",
      effectiveId: globalMatch?.id ?? overview?.globalVersionId ?? "",
      effectiveLabel: globalMatch ? formatPHPVersionLabel(globalMatch) : "PHP Global",
      port,
      endpoint: formatFastCGIEndpoint(port),
      running: Boolean(globalMatch?.running ?? overview?.phpRunning),
      missingOverride: false,
    };
  }

  const overrideMatch = findPHPVersionById(versions, selection);
  if (!overrideMatch) {
    return {
      selection,
      mode: "override",
      effectiveId: selection,
      effectiveLabel: selection,
      port: 0,
      endpoint: "-",
      running: false,
      missingOverride: versions.length > 0,
    };
  }

  return {
    selection: overrideMatch.id,
    mode: "override",
    effectiveId: overrideMatch.id,
    effectiveLabel: formatPHPVersionLabel(overrideMatch),
    port: overrideMatch.port,
    endpoint: formatFastCGIEndpoint(overrideMatch.port),
    running: Boolean(overrideMatch.running),
    missingOverride: false,
  };
}

export function shouldShowExtensionVersionSelector(versions: PHPVersionInfo[] | undefined): boolean {
  return Array.isArray(versions) && versions.length > 1;
}

export function resolveExtensionTargetVersion(
  requestedId: string | undefined,
  overview: PHPVersionsOverview | null | undefined
): string {
  const versions = overview?.versions ?? [];
  if (versions.length === 0) {
    return "";
  }
  const matchedRequested = findPHPVersionById(versions, requestedId);
  if (matchedRequested) {
    return matchedRequested.id;
  }
  const matchedGlobal =
    findPHPVersionById(versions, overview?.globalVersionId) ??
    versions.find((v) => v.isGlobal) ??
    versions[0];
  return matchedGlobal?.id ?? "";
}
