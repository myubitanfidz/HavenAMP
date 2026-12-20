import assert from "node:assert/strict";
import test from "node:test";
import {
  LOGCAT_FILTERS,
  formatLogcatEntriesForCopy,
  formatLogcatEntryLine,
  getLogcatLevelTone,
  normalizeApplicationIdInput,
  shouldAutoScrollLogcat,
} from "../src/lib/logcatHelpers.ts";

test("LOGCAT_FILTERS defines all, warn, and error in display order", () => {
  assert.deepEqual(LOGCAT_FILTERS, [
    { value: "all", label: "All" },
    { value: "warn", label: "Warn" },
    { value: "error", label: "Error" },
  ]);
});

test("normalizeApplicationIdInput trims and accepts valid Android package names", () => {
  assert.deepEqual(normalizeApplicationIdInput("com.example.app"), {
    value: "com.example.app",
    error: null,
  });
  assert.deepEqual(normalizeApplicationIdInput("  id.havenamp.mobile_app2.Debug  "), {
    value: "id.havenamp.mobile_app2.Debug",
    error: null,
  });
  const maxValid = `a.${"b".repeat(148)}`;
  assert.equal(maxValid.length, 150);
  assert.deepEqual(normalizeApplicationIdInput(maxValid), {
    value: maxValid,
    error: null,
  });
});

test("normalizeApplicationIdInput rejects empty, control chars, too long, and malformed names", () => {
  assert.ok(normalizeApplicationIdInput("").error);
  assert.ok(normalizeApplicationIdInput("   ").error);
  assert.ok(normalizeApplicationIdInput("com.example.app\u0000").error);
  assert.ok(normalizeApplicationIdInput("com.example.app\n").error);
  assert.ok(normalizeApplicationIdInput("com.example\t.app").error);
  assert.ok(normalizeApplicationIdInput(`a.${"b".repeat(149)}`).error);
  assert.ok(normalizeApplicationIdInput("singlelabel").error);
  assert.ok(normalizeApplicationIdInput("1com.example.app").error);
  assert.ok(normalizeApplicationIdInput("com.1example.app").error);
  assert.ok(normalizeApplicationIdInput("com.example-app.test").error);
  assert.ok(normalizeApplicationIdInput("com.example..app").error);
  assert.ok(normalizeApplicationIdInput(".com.example.app").error);
  assert.ok(normalizeApplicationIdInput("com.example.app.").error);
  assert.ok(normalizeApplicationIdInput("com.example app").error);
  assert.ok(normalizeApplicationIdInput("-s com.example.app").error);
});

test("getLogcatLevelTone maps levels to semantic tones", () => {
  assert.equal(getLogcatLevelTone("F"), "err");
  assert.equal(getLogcatLevelTone("E"), "err");
  assert.equal(getLogcatLevelTone("W"), "warn");
  assert.equal(getLogcatLevelTone("I"), "info");
  assert.equal(getLogcatLevelTone("D"), "muted");
  assert.equal(getLogcatLevelTone("V"), "muted");
  assert.equal(getLogcatLevelTone("?"), "muted");
});

test("formatLogcatEntryLine omits missing or blank timestamp and tag cleanly", () => {
  assert.equal(
    formatLogcatEntryLine({
      seq: 1,
      timestamp: "12-20 08:54:19.123",
      level: "E",
      tag: "AndroidRuntime",
      message: "NullPointerException",
    }),
    "[12-20 08:54:19.123] E/AndroidRuntime: NullPointerException"
  );
  assert.equal(
    formatLogcatEntryLine({
      seq: 2,
      level: "W",
      tag: "MainActivity",
      message: "Slow frame",
    }),
    "W/MainActivity: Slow frame"
  );
  assert.equal(
    formatLogcatEntryLine({
      seq: 3,
      timestamp: "12-20 08:54:20.000",
      level: "I",
      tag: "   ",
      message: "Started",
    }),
    "[12-20 08:54:20.000] I: Started"
  );
  assert.equal(
    formatLogcatEntryLine({
      seq: 4,
      timestamp: "  ",
      level: "?",
      message: "raw line",
    }),
    "?: raw line"
  );
});

test("formatLogcatEntriesForCopy joins lines with newline and handles empty list", () => {
  assert.equal(formatLogcatEntriesForCopy([]), "");
  assert.equal(
    formatLogcatEntriesForCopy([
      { seq: 1, timestamp: "01:02:03.456", level: "I", tag: "App", message: "Boot" },
      { seq: 2, level: "E", message: "Crash" },
    ]),
    "[01:02:03.456] I/App: Boot\nE: Crash"
  );
});

test("shouldAutoScrollLogcat respects threshold, bounds, and non-finite inputs", () => {
  assert.equal(shouldAutoScrollLogcat(1000, 640, 360), true);
  assert.equal(shouldAutoScrollLogcat(1000, 604, 360), true);
  assert.equal(shouldAutoScrollLogcat(1000, 603, 360), false);
  assert.equal(shouldAutoScrollLogcat(1000, 580, 360, 60), true);
  assert.equal(shouldAutoScrollLogcat(1000, 579, 360, 60), false);
  assert.equal(shouldAutoScrollLogcat(200, 0, 360), true);
  assert.equal(shouldAutoScrollLogcat(1000, 700, 360), true);
  assert.equal(shouldAutoScrollLogcat(Number.NaN, 0, 360), true);
  assert.equal(shouldAutoScrollLogcat(1000, Number.POSITIVE_INFINITY, 360), true);
  assert.equal(shouldAutoScrollLogcat(1000, 604, 360, -10), true);
});
