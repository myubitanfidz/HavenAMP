import type { PHPExtensionItem } from "../types/havenamp";

export type PHPExtensionFilter = "all" | "enabled" | "disabled";

export interface OutputDrawerSummary {
  text: string;
  isEmpty: boolean;
  lineCount: number;
}

export interface PHPExtensionCounts {
  total: number;
  enabled: number;
  disabled: number;
  missingDll: number;
}

// Matches CSI, OSC, and single-char ESC ANSI sequences without overlapping quantifiers.
const ANSI_ESCAPE_RE = new RegExp(
  "\\u001b(?:\\[[0-9;?]*[ -/]*[@-~]|\\][^\\u0007\\u001b]*(?:\\u0007|\\u001b\\\\)|[@-Z\\\\-_])",
  "g"
);

function cleanOutputText(value?: string): string {
  if (typeof value !== "string" || !value) {
    return "";
  }
  return value.replace(ANSI_ESCAPE_RE, "").replace(/\r\n?/g, "\n").trimEnd();
}

/** Strips ANSI escapes, normalizes newlines, trims trailing blanks, and falls back to lastError. */
export function summarizeOutputDrawer(
  rawOutput?: string,
  fallbackError?: string
): OutputDrawerSummary {
  const text = cleanOutputText(rawOutput) || cleanOutputText(fallbackError);
  if (!text) {
    return { text: "", isEmpty: true, lineCount: 0 };
  }
  return {
    text,
    isEmpty: false,
    lineCount: text.split("\n").length,
  };
}

/** Filters PHP extensions by status and query, returning a new alphabetically sorted array. */
export function filterAndSortPHPExtensions(
  items: readonly PHPExtensionItem[],
  query: string,
  filter: PHPExtensionFilter
): PHPExtensionItem[] {
  const normalizedQuery = query.trim().toLowerCase();
  const filtered = items.filter((item) => {
    if (filter === "enabled" && !item.enabled) {
      return false;
    }
    if (filter === "disabled" && item.enabled) {
      return false;
    }
    if (!normalizedQuery) {
      return true;
    }
    return (
      item.name.toLowerCase().includes(normalizedQuery) ||
      item.description.toLowerCase().includes(normalizedQuery) ||
      item.dllName.toLowerCase().includes(normalizedQuery)
    );
  });
  return filtered.sort(
    (a, b) =>
      a.name.localeCompare(b.name, "en", { sensitivity: "base" }) ||
      (a.name < b.name ? -1 : a.name > b.name ? 1 : 0)
  );
}

/** Tallies total, enabled, disabled, and missing-DLL PHP extensions. */
export function countPHPExtensions(items: readonly PHPExtensionItem[]): PHPExtensionCounts {
  let enabled = 0;
  let disabled = 0;
  let missingDll = 0;
  for (const item of items) {
    if (item.enabled) {
      enabled += 1;
    } else {
      disabled += 1;
    }
    if (!item.dllFound) {
      missingDll += 1;
    }
  }
  return {
    total: items.length,
    enabled,
    disabled,
    missingDll,
  };
}
