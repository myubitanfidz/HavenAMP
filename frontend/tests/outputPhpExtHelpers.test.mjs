import assert from "node:assert/strict";
import test from "node:test";
import {
  countPHPExtensions,
  filterAndSortPHPExtensions,
  summarizeOutputDrawer,
} from "../src/lib/outputPhpExtHelpers.ts";

test("summarizeOutputDrawer returns empty state when raw and fallback are empty, whitespace, or ANSI-only", () => {
  assert.deepEqual(summarizeOutputDrawer(), { text: "", isEmpty: true, lineCount: 0 });
  assert.deepEqual(summarizeOutputDrawer("", ""), { text: "", isEmpty: true, lineCount: 0 });
  assert.deepEqual(summarizeOutputDrawer("   \r\n\t\r  ", "\n  "), {
    text: "",
    isEmpty: true,
    lineCount: 0,
  });
  assert.deepEqual(summarizeOutputDrawer("\u001b[32m\u001b[0m   \r\n", "\u001b]0;title\u0007"), {
    text: "",
    isEmpty: true,
    lineCount: 0,
  });
});

test("summarizeOutputDrawer strips ANSI CSI/OSC sequences, normalizes newlines, and trims trailing blanks", () => {
  const raw =
    "\u001b]0;vite dev\u0007\u001b[32m  VITE\u001b[0m ready\r\n" +
    "\u001b]8;;http://127.0.0.1:5173\u001b\\http://127.0.0.1:5173\u001b]8;;\u001b\\\r" +
    "\u001b[2K\u001b[1G\r\n" +
    "  watching...\r\n\r\n   ";

  const summary = summarizeOutputDrawer(raw, "fallback error");
  assert.equal(summary.isEmpty, false);
  assert.equal(summary.text, "  VITE ready\nhttp://127.0.0.1:5173\n\n  watching...");
  assert.equal(summary.lineCount, 4);
});

test("summarizeOutputDrawer falls back to cleaned fallbackError when rawOutput is empty", () => {
  const summary = summarizeOutputDrawer("\u001b[0m  \n", "\u001b[31mexit status 1\u001b[0m\r\nline 2\r\n\r\n");
  assert.deepEqual(summary, {
    text: "exit status 1\nline 2",
    isEmpty: false,
    lineCount: 2,
  });
});

test("summarizeOutputDrawer counts single-line output accurately", () => {
  assert.deepEqual(summarizeOutputDrawer("single line\n"), {
    text: "single line",
    isEmpty: false,
    lineCount: 1,
  });
});

test("filterAndSortPHPExtensions filters by status and query, sorts alphabetically, and never mutates input", () => {
  const source = [
    {
      name: "zip",
      description: "Archive compression support",
      dllName: "php_zip.dll",
      dllFound: true,
      enabled: false,
      zend: false,
      curated: true,
    },
    {
      name: "opcache",
      description: "Zend bytecode cache",
      dllName: "php_opcache.dll",
      dllFound: true,
      enabled: true,
      zend: true,
      curated: true,
    },
    {
      name: "intl",
      description: "Internationalization ICU functions",
      dllName: "php_intl.dll",
      dllFound: false,
      enabled: false,
      zend: false,
      curated: true,
    },
    {
      name: "curl",
      description: "HTTP client library",
      dllName: "php_curl.dll",
      dllFound: true,
      enabled: true,
      zend: false,
      curated: true,
    },
  ];
  const originalOrder = source.map((item) => item.name);

  assert.deepEqual(
    filterAndSortPHPExtensions(source, "", "all").map((item) => item.name),
    ["curl", "intl", "opcache", "zip"]
  );
  assert.deepEqual(
    filterAndSortPHPExtensions(source, "", "enabled").map((item) => item.name),
    ["curl", "opcache"]
  );
  assert.deepEqual(
    filterAndSortPHPExtensions(source, "", "disabled").map((item) => item.name),
    ["intl", "zip"]
  );
  assert.deepEqual(
    filterAndSortPHPExtensions(source, "  ICU ", "all").map((item) => item.name),
    ["intl"]
  );
  assert.deepEqual(
    filterAndSortPHPExtensions(source, "PHP_CURL.DLL", "enabled").map((item) => item.name),
    ["curl"]
  );
  assert.deepEqual(
    filterAndSortPHPExtensions(source, "archive", "enabled"),
    []
  );
  assert.deepEqual(
    source.map((item) => item.name),
    originalOrder
  );
});

test("countPHPExtensions tallies total, enabled, disabled, and missingDll accurately", () => {
  assert.deepEqual(countPHPExtensions([]), {
    total: 0,
    enabled: 0,
    disabled: 0,
    missingDll: 0,
  });

  assert.deepEqual(
    countPHPExtensions([
      {
        name: "curl",
        description: "",
        dllName: "php_curl.dll",
        dllFound: true,
        enabled: true,
        zend: false,
        curated: true,
      },
      {
        name: "intl",
        description: "",
        dllName: "php_intl.dll",
        dllFound: false,
        enabled: false,
        zend: false,
        curated: true,
      },
      {
        name: "xdebug",
        description: "",
        dllName: "php_xdebug.dll",
        dllFound: false,
        enabled: true,
        zend: true,
        curated: false,
      },
    ]),
    {
      total: 3,
      enabled: 2,
      disabled: 1,
      missingDll: 2,
    }
  );
});
