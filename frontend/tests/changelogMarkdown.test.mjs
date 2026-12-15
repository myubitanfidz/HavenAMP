import assert from "node:assert/strict";
import test from "node:test";
import { parseChangelogMarkdown, sanitizeHttpsUrl } from "../src/lib/changelogMarkdown.ts";

test("sanitizeHttpsUrl allows valid https URLs and rejects unsafe schemes", () => {
  const cases = [
    { raw: "https://github.com/myubitanfidz/HavenAMP/releases/tag/v1.6.2", want: "https://github.com/myubitanfidz/HavenAMP/releases/tag/v1.6.2" },
    { raw: "  https://github.com/myubitanfidz/HavenAMP  ", want: "https://github.com/myubitanfidz/HavenAMP" },
    { raw: "http://github.com/myubitanfidz/HavenAMP", want: null },
    { raw: "javascript:alert(1)", want: null },
    { raw: "JAVASCRIPT:alert(1)", want: null },
    { raw: "data:text/html,<script>alert(1)</script>", want: null },
    { raw: "file:///C:/Windows/System32/calc.exe", want: null },
    { raw: "https://user:pass@github.com/secret", want: null },
    { raw: "", want: null },
  ];

  for (const tc of cases) {
    assert.equal(sanitizeHttpsUrl(tc.raw), tc.want);
  }
});

test("parseChangelogMarkdown parses headings, lists, inline code, bold, and safe links", () => {
  const md = [
    "## Pembaruan v1.6.2",
    "",
    "Ringkasan **penting** untuk `HavenAMP.exe` dan [catatan lengkap](https://github.com/myubitanfidz/HavenAMP/releases/tag/v1.6.2).",
    "",
    "- Tambah rollback otomatis",
    "- Bersihkan folder `%TEMP%`",
    "",
    "1. Unduh paket",
    "2. Terapkan pembaruan",
  ].join("\n");

  const blocks = parseChangelogMarkdown(md);
  assert.equal(blocks.length, 4);
  assert.deepEqual(blocks[0], {
    type: "heading",
    level: 2,
    tokens: [{ type: "text", text: "Pembaruan v1.6.2" }],
  });
  assert.deepEqual(blocks[1], {
    type: "paragraph",
    tokens: [
      { type: "text", text: "Ringkasan " },
      { type: "strong", text: "penting" },
      { type: "text", text: " untuk " },
      { type: "code", text: "HavenAMP.exe" },
      { type: "text", text: " dan " },
      {
        type: "link",
        label: "catatan lengkap",
        href: "https://github.com/myubitanfidz/HavenAMP/releases/tag/v1.6.2",
      },
      { type: "text", text: "." },
    ],
  });
  assert.equal(blocks[2].type, "list");
  assert.equal(blocks[2].ordered, false);
  assert.equal(blocks[2].items.length, 2);
  assert.equal(blocks[3].type, "list");
  assert.equal(blocks[3].ordered, true);
  assert.equal(blocks[3].items.length, 2);
});

test("parseChangelogMarkdown neutralizes XSS payloads and unsafe link schemes", () => {
  const md = [
    "# <script>alert(1)</script>",
    "",
    "Klik [hadiah](javascript:alert(1)) atau [xss](JAVASCRIPT:alert(2)) atau [data](data:text/html,boom).",
    "",
    "- <img src=x onerror=alert(1)>",
  ].join("\n");

  const blocks = parseChangelogMarkdown(md);
  assert.equal(blocks.length, 3);

  assert.deepEqual(blocks[0], {
    type: "heading",
    level: 1,
    tokens: [{ type: "text", text: "<script>alert(1)</script>" }],
  });

  assert.deepEqual(blocks[1], {
    type: "paragraph",
    tokens: [{ type: "text", text: "Klik hadiah atau xss atau data." }],
  });

  const allTokens = blocks.flatMap((b) => (b.type === "list" ? b.items.flat() : b.tokens));
  assert.equal(
    allTokens.some((tok) => tok.type === "link"),
    false,
    "no unsafe scheme may emit a link token"
  );
});

test("parseChangelogMarkdown returns empty array for blank input", () => {
  assert.deepEqual(parseChangelogMarkdown("   \r\n\n  "), []);
});
