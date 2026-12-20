import type { ProjectDevServerStatus } from "../types/havenamp";

export const DEFAULT_DEV_SERVER_ERROR_MAX_CHARS = 320;

export interface DevServerStatusBadge {
  label: string;
  tone: "ok" | "muted";
}

/** Maps a backend Dev Server runtime identifier to its display label. */
export function formatDevServerRuntimeLabel(runtime?: string | null): string {
  switch ((runtime ?? "").trim().toLowerCase()) {
    case "node":
      return "Node.js";
    case "go":
      return "Go";
    case "python":
      return "Python";
    default:
      return "";
  }
}

/** Formats the compact status badge shown on reverse-proxy project cards. */
export function formatDevServerStatusBadge(
  status?: ProjectDevServerStatus | null
): DevServerStatusBadge {
  if (status?.running) {
    if (typeof status.pid === "number" && Number.isInteger(status.pid) && status.pid > 0) {
      return { label: `Running · PID ${status.pid}`, tone: "ok" };
    }
    return { label: "Running", tone: "ok" };
  }
  if (status?.supported) {
    return { label: "Stopped", tone: "muted" };
  }
  return { label: "Manual", tone: "muted" };
}

/** Formats the right-aligned state text inside the Dev Server switch button. */
export function formatDevServerButtonState(
  status?: ProjectDevServerStatus | null,
  toggling = false
): string {
  if (toggling) {
    return status?.running ? "Stopping..." : "Starting...";
  }
  return status?.running ? "Running" : "Stopped";
}

const ANSI_ESCAPE_RE = new RegExp(String.fromCharCode(27) + "\\[[0-9;]*[A-Za-z]", "g");

function sanitizeDevServerText(raw: string): string {
  return raw
    .replace(ANSI_ESCAPE_RE, "")
    .replace(/\r\n?/g, "\n")
    .split("\n")
    .map((line) => line.replace(/[ \t]+/g, " ").trim())
    .filter(Boolean)
    .join("\n");
}

function truncateCodePoints(text: string, limit: number): string {
  const chars = Array.from(text);
  if (chars.length <= limit) {
    return text;
  }
  if (limit <= 1) {
    return "…";
  }
  return `${chars.slice(0, limit - 1).join("").trimEnd()}…`;
}

/** Formats Dev Server error and tail output (ANSI-stripped, line-clean, bounded) without shadowing tail output. */
export function formatDevServerErrorSnippet(
  status?: ProjectDevServerStatus | null,
  maxChars = DEFAULT_DEV_SERVER_ERROR_MAX_CHARS
): string {
  const limit = Number.isFinite(maxChars) ? Math.floor(maxChars) : 0;
  if (limit <= 0) {
    return "";
  }
  const errText = sanitizeDevServerText(status?.lastError ?? "");
  const outText = sanitizeDevServerText(status?.lastOutput ?? "");
  let combined = "";
  if (errText && outText) {
    combined = errText.includes(outText) ? errText : `${errText}\n${outText}`;
  } else {
    combined = errText || outText;
  }
  if (!combined) {
    return "";
  }
  return truncateCodePoints(combined, limit);
}
