import type { LogcatEntry, LogcatFilter, LogcatLevel } from "../types/havenamp";

const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;
const APPLICATION_ID_RE = /^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$/;
const MAX_APPLICATION_ID_LEN = 150;

export const LOGCAT_FILTERS: ReadonlyArray<{ value: LogcatFilter; label: string }> = [
  { value: "all", label: "All" },
  { value: "warn", label: "Warn" },
  { value: "error", label: "Error" },
];

/** Validates and trims an Android applicationId input matching Go ValidateApplicationID. */
export function normalizeApplicationIdInput(raw: string): {
  value: string;
  error: string | null;
} {
  const input = raw ?? "";
  if (CONTROL_CHAR_RE.test(input)) {
    return {
      value: input.trim(),
      error: "Application ID contains invalid control characters.",
    };
  }
  const value = input.trim();
  if (!value) {
    return { value: "", error: "Application ID is required." };
  }
  if (value.length > MAX_APPLICATION_ID_LEN) {
    return {
      value,
      error: `Application ID must be ${MAX_APPLICATION_ID_LEN} characters or fewer.`,
    };
  }
  if (!APPLICATION_ID_RE.test(value)) {
    return {
      value,
      error: "Enter a valid Android Application ID (e.g. com.example.app).",
    };
  }
  return { value, error: null };
}

/** Maps a logcat priority level to its semantic UI color tone. */
export function getLogcatLevelTone(level: LogcatLevel): "err" | "warn" | "info" | "muted" {
  if (level === "E" || level === "F") {
    return "err";
  }
  if (level === "W") {
    return "warn";
  }
  if (level === "I") {
    return "info";
  }
  return "muted";
}

/** Formats one logcat entry as `[timestamp] LEVEL/Tag: message`, omitting missing parts cleanly. */
export function formatLogcatEntryLine(entry: LogcatEntry): string {
  const ts = typeof entry.timestamp === "string" ? entry.timestamp.trim() : "";
  const tag = typeof entry.tag === "string" ? entry.tag.trim() : "";
  const head = tag ? `${entry.level}/${tag}` : entry.level;
  const prefix = ts ? `[${ts}] ${head}` : head;
  return `${prefix}: ${entry.message}`;
}

/** Joins formatted logcat entries with newlines for clipboard copy. */
export function formatLogcatEntriesForCopy(entries: ReadonlyArray<LogcatEntry>): string {
  return entries.map(formatLogcatEntryLine).join("\n");
}

/** Returns true when a log container is close enough to the bottom to keep auto-scrolling. */
export function shouldAutoScrollLogcat(
  scrollHeight: number,
  scrollTop: number,
  clientHeight: number,
  thresholdPx = 36
): boolean {
  if (
    !Number.isFinite(scrollHeight) ||
    !Number.isFinite(scrollTop) ||
    !Number.isFinite(clientHeight)
  ) {
    return true;
  }
  const safeThreshold = Number.isFinite(thresholdPx) && thresholdPx >= 0 ? thresholdPx : 36;
  return scrollHeight - (scrollTop + clientHeight) <= safeThreshold;
}
