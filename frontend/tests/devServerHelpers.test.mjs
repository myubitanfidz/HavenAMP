import assert from "node:assert/strict";
import test from "node:test";
import {
  DEFAULT_DEV_SERVER_ERROR_MAX_CHARS,
  formatDevServerButtonState,
  formatDevServerErrorSnippet,
  formatDevServerRuntimeLabel,
  formatDevServerStatusBadge,
} from "../src/lib/devServerHelpers.ts";

test("formatDevServerRuntimeLabel maps known runtimes and handles empty/unknown values", () => {
  assert.equal(formatDevServerRuntimeLabel("node"), "Node.js");
  assert.equal(formatDevServerRuntimeLabel(" NODE "), "Node.js");
  assert.equal(formatDevServerRuntimeLabel("go"), "Go");
  assert.equal(formatDevServerRuntimeLabel("Go"), "Go");
  assert.equal(formatDevServerRuntimeLabel("python"), "Python");
  assert.equal(formatDevServerRuntimeLabel("  PyThOn\t"), "Python");

  assert.equal(formatDevServerRuntimeLabel("ruby"), "");
  assert.equal(formatDevServerRuntimeLabel(""), "");
  assert.equal(formatDevServerRuntimeLabel("   "), "");
  assert.equal(formatDevServerRuntimeLabel(null), "");
  assert.equal(formatDevServerRuntimeLabel(undefined), "");
});

test("formatDevServerStatusBadge handles running PID, running without PID, stopped, and manual", () => {
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: true, running: true, pid: 14820 }),
    { label: "Running · PID 14820", tone: "ok" }
  );
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: true, running: true, pid: 0 }),
    { label: "Running", tone: "ok" }
  );
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: true, running: true, pid: -4 }),
    { label: "Running", tone: "ok" }
  );
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: true, running: true, pid: 12.5 }),
    { label: "Running", tone: "ok" }
  );
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: true, running: true }),
    { label: "Running", tone: "ok" }
  );
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: false, running: true, pid: 77 }),
    { label: "Running · PID 77", tone: "ok" }
  );

  assert.deepEqual(
    formatDevServerStatusBadge({ supported: true, running: false }),
    { label: "Stopped", tone: "muted" }
  );
  assert.deepEqual(
    formatDevServerStatusBadge({ supported: false, running: false }),
    { label: "Manual", tone: "muted" }
  );
  assert.deepEqual(formatDevServerStatusBadge(null), { label: "Manual", tone: "muted" });
  assert.deepEqual(formatDevServerStatusBadge(undefined), { label: "Manual", tone: "muted" });
});

test("formatDevServerButtonState handles idle and toggling ON/OFF transitions", () => {
  assert.equal(formatDevServerButtonState(undefined, false), "Stopped");
  assert.equal(formatDevServerButtonState(null, false), "Stopped");
  assert.equal(formatDevServerButtonState({ supported: true, running: false }, false), "Stopped");
  assert.equal(formatDevServerButtonState({ supported: true, running: true }, false), "Running");

  assert.equal(formatDevServerButtonState(undefined, true), "Starting...");
  assert.equal(formatDevServerButtonState(null, true), "Starting...");
  assert.equal(formatDevServerButtonState({ supported: true, running: false }, true), "Starting...");
  assert.equal(formatDevServerButtonState({ supported: true, running: true }, true), "Stopping...");
});

test("formatDevServerErrorSnippet combines lastError and lastOutput, strips ANSI, preserves lines, and truncates safely", () => {
  assert.equal(DEFAULT_DEV_SERVER_ERROR_MAX_CHARS, 320);
  assert.equal(formatDevServerErrorSnippet(null), "");
  assert.equal(formatDevServerErrorSnippet(undefined), "");
  assert.equal(formatDevServerErrorSnippet({ supported: true, running: false }), "");
  assert.equal(
    formatDevServerErrorSnippet({
      supported: true,
      running: false,
      lastError: "   \n\t  ",
      lastOutput: "   ",
    }),
    ""
  );

  assert.equal(
    formatDevServerErrorSnippet({
      supported: true,
      running: false,
      lastError: "  exit status 1  ",
      lastOutput: "\x1b[31mError:\x1b[0m\r\n\r\n   Port 5173\t\talready   in use  ",
    }),
    "exit status 1\nError:\nPort 5173 already in use"
  );

  // Deduplicates when lastError already contains lastOutput.
  assert.equal(
    formatDevServerErrorSnippet({
      supported: true,
      running: false,
      lastError: "exit status 1: port busy",
      lastOutput: "port busy",
    }),
    "exit status 1: port busy"
  );

  assert.equal(
    formatDevServerErrorSnippet({
      supported: true,
      running: false,
      lastError: "   \n ",
      lastOutput: "line 1\r\n\r\n   line 2\tline 3",
    }),
    "line 1\nline 2 line 3"
  );

  const exactDefault = "x".repeat(DEFAULT_DEV_SERVER_ERROR_MAX_CHARS);
  assert.equal(
    formatDevServerErrorSnippet({ supported: true, running: false, lastError: exactDefault }),
    exactDefault
  );

  const overDefault = "a".repeat(DEFAULT_DEV_SERVER_ERROR_MAX_CHARS + 25);
  const truncatedDefault = formatDevServerErrorSnippet({
    supported: true,
    running: false,
    lastError: overDefault,
  });
  assert.equal(truncatedDefault.length, DEFAULT_DEV_SERVER_ERROR_MAX_CHARS);
  assert.equal(truncatedDefault.endsWith("…"), true);
  assert.equal(truncatedDefault, `${"a".repeat(DEFAULT_DEV_SERVER_ERROR_MAX_CHARS - 1)}…`);

  const customTruncated = formatDevServerErrorSnippet(
    { supported: true, running: false, lastOutput: "hello world from vite dev server" },
    12
  );
  assert.equal(customTruncated.endsWith("…"), true);
  assert.equal(customTruncated.length <= 12, true);
  assert.equal(customTruncated, "hello world…");

  assert.equal(
    formatDevServerErrorSnippet({ supported: true, running: false, lastError: "abc" }, 1),
    "…"
  );
  assert.equal(
    formatDevServerErrorSnippet({ supported: true, running: false, lastError: "abc" }, 0),
    ""
  );
  assert.equal(
    formatDevServerErrorSnippet({ supported: true, running: false, lastError: "abc" }, -5),
    ""
  );
  assert.equal(
    formatDevServerErrorSnippet({ supported: true, running: false, lastError: "abc" }, Number.NaN),
    ""
  );
  assert.equal(
    formatDevServerErrorSnippet(
      { supported: true, running: false, lastError: "abc" },
      Number.POSITIVE_INFINITY
    ),
    ""
  );
});
