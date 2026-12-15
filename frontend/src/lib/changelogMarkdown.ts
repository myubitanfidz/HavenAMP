export type InlineToken =
  | { type: "text"; text: string }
  | { type: "strong"; text: string }
  | { type: "code"; text: string }
  | { type: "link"; label: string; href: string };

export type MarkdownBlock =
  | { type: "heading"; level: 1 | 2 | 3; tokens: InlineToken[] }
  | { type: "list"; ordered: boolean; items: InlineToken[][] }
  | { type: "paragraph"; tokens: InlineToken[] };

/** Validates an external release or changelog URL, allowing only credential-free HTTPS URLs. */
export function sanitizeHttpsUrl(raw?: string): string | null {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== "https:" || !parsed.hostname || parsed.username || parsed.password) {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}

const INLINE_TOKEN_RE = /(`[^`\n]+`|\*\*[^*\n]+\*\*|\[[^\]\n]+\]\([^\s()]*(?:\([^)\s]*\)[^\s()]*)*\))/g;

function pushTextToken(tokens: InlineToken[], text: string): void {
  if (!text) {
    return;
  }
  const prev = tokens[tokens.length - 1];
  if (prev && prev.type === "text") {
    prev.text += text;
    return;
  }
  tokens.push({ type: "text", text });
}

function parseInlineTokens(raw: string): InlineToken[] {
  const tokens: InlineToken[] = [];
  let cursor = 0;
  INLINE_TOKEN_RE.lastIndex = 0;

  let match: RegExpExecArray | null = INLINE_TOKEN_RE.exec(raw);
  while (match !== null) {
    if (match.index > cursor) {
      pushTextToken(tokens, raw.slice(cursor, match.index));
    }

    const segment = match[0];
    if (segment.startsWith("`") && segment.endsWith("`")) {
      tokens.push({ type: "code", text: segment.slice(1, -1) });
    } else if (segment.startsWith("**") && segment.endsWith("**")) {
      tokens.push({ type: "strong", text: segment.slice(2, -2) });
    } else if (segment.startsWith("[")) {
      const closeBracket = segment.indexOf("](");
      const label = closeBracket > 1 ? segment.slice(1, closeBracket) : segment;
      const rawUrl = closeBracket > 1 ? segment.slice(closeBracket + 2, -1) : "";
      const href = sanitizeHttpsUrl(rawUrl);
      if (href) {
        tokens.push({ type: "link", label, href });
      } else {
        pushTextToken(tokens, label);
      }
    }

    cursor = match.index + segment.length;
    match = INLINE_TOKEN_RE.exec(raw);
  }

  if (cursor < raw.length) {
    pushTextToken(tokens, raw.slice(cursor));
  }
  return tokens;
}

const HEADING_RE = /^(#{1,6})\s+(.+)$/;
const UNORDERED_LIST_RE = /^[-*+]\s+(.+)$/;
const ORDERED_LIST_RE = /^\d+\.\s+(.+)$/;

/** Parses a deterministic safe subset of GitHub Release Markdown without HTML interpretation. */
export function parseChangelogMarkdown(input: string): MarkdownBlock[] {
  const normalized = input.replace(/\r\n?/g, "\n");
  const lines = normalized.split("\n");
  const blocks: MarkdownBlock[] = [];

  let paragraphLines: string[] = [];
  let activeList: { ordered: boolean; items: InlineToken[][] } | null = null;

  const flushParagraph = () => {
    if (paragraphLines.length === 0) {
      return;
    }
    const text = paragraphLines.join(" ").trim();
    if (text) {
      blocks.push({ type: "paragraph", tokens: parseInlineTokens(text) });
    }
    paragraphLines = [];
  };

  const flushList = () => {
    if (!activeList || activeList.items.length === 0) {
      activeList = null;
      return;
    }
    blocks.push({ type: "list", ordered: activeList.ordered, items: activeList.items });
    activeList = null;
  };

  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) {
      flushParagraph();
      flushList();
      continue;
    }

    const headingMatch = HEADING_RE.exec(line);
    if (headingMatch) {
      flushParagraph();
      flushList();
      const rawLevel = headingMatch[1].length;
      const level: 1 | 2 | 3 = rawLevel <= 1 ? 1 : rawLevel === 2 ? 2 : 3;
      blocks.push({ type: "heading", level, tokens: parseInlineTokens(headingMatch[2].trim()) });
      continue;
    }

    const unorderedMatch = UNORDERED_LIST_RE.exec(line);
    if (unorderedMatch) {
      flushParagraph();
      if (!activeList || activeList.ordered) {
        flushList();
        activeList = { ordered: false, items: [] };
      }
      activeList.items.push(parseInlineTokens(unorderedMatch[1].trim()));
      continue;
    }

    const orderedMatch = ORDERED_LIST_RE.exec(line);
    if (orderedMatch) {
      flushParagraph();
      if (!activeList || !activeList.ordered) {
        flushList();
        activeList = { ordered: true, items: [] };
      }
      activeList.items.push(parseInlineTokens(orderedMatch[1].trim()));
      continue;
    }

    flushList();
    paragraphLines.push(line);
  }

  flushParagraph();
  flushList();
  return blocks;
}
