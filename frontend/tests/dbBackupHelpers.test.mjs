import assert from "node:assert/strict";
import test from "node:test";
import {
  filterUserDatabases,
  formatSnapshotSize,
  formatSnapshotTimestamp,
  isSystemDatabase,
  parseSnapshotFileName,
  suggestCloneDatabaseName,
  validateCloneTargetName,
} from "../src/lib/dbBackupHelpers.ts";

test("formatSnapshotSize formats bytes, KB, MB, GB, and invalid values", () => {
  assert.equal(formatSnapshotSize(0), "0 B");
  assert.equal(formatSnapshotSize(-50), "0 B");
  assert.equal(formatSnapshotSize(Number.NaN), "0 B");
  assert.equal(formatSnapshotSize(Number.POSITIVE_INFINITY), "0 B");
  assert.equal(formatSnapshotSize(512), "512 B");
  assert.equal(formatSnapshotSize(1536), "1.50 KB");
  assert.equal(formatSnapshotSize(15 * 1024 * 1024), "15.0 MB");
  assert.equal(formatSnapshotSize(2 * 1024 * 1024 * 1024), "2.00 GB");
});

test("parseSnapshotFileName parses manual, pre-restore, hyphenated names, and rejects traversal", () => {
  assert.deepEqual(parseSnapshotFileName("laravel_app-20261216-111415.sql.gz"), {
    dbName: "laravel_app",
    kind: "manual",
    timestampRaw: "20261216-111415",
  });

  assert.deepEqual(parseSnapshotFileName("my-app$1-pre-restore-20261216-111415.sql.gz"), {
    dbName: "my-app$1",
    kind: "pre-restore",
    timestampRaw: "20261216-111415",
  });

  assert.equal(parseSnapshotFileName("../secret-20261216-111415.sql.gz"), null);
  assert.equal(parseSnapshotFileName("sub/app-20261216-111415.sql.gz"), null);
  assert.equal(parseSnapshotFileName("sub\\app-20261216-111415.sql.gz"), null);
  assert.equal(parseSnapshotFileName("app-20261216-111415.sql"), null);
  assert.equal(parseSnapshotFileName(""), null);
});

test("isSystemDatabase and filterUserDatabases exclude protected schemas and unsafe names", () => {
  assert.equal(isSystemDatabase("mysql"), true);
  assert.equal(isSystemDatabase("INFORMATION_SCHEMA"), true);
  assert.equal(isSystemDatabase("performance_schema"), true);
  assert.equal(isSystemDatabase("sys"), true);
  assert.equal(isSystemDatabase(""), true);
  assert.equal(isSystemDatabase("haven_app"), false);

  const filtered = filterUserDatabases([
    "information_schema",
    "mysql",
    "performance_schema",
    "sys",
    "zebra-db",
    "app_one",
    "app_one",
    "bad;drop",
    "../escape",
    "",
  ]);
  assert.deepEqual(filtered, ["app_one", "zebra-db"]);
});

test("formatSnapshotTimestamp formats valid RFC3339 strings and guards invalid input", () => {
  assert.equal(formatSnapshotTimestamp(""), "-");
  assert.equal(formatSnapshotTimestamp("not-a-date"), "-");
  const formatted = formatSnapshotTimestamp("2026-12-16T11:14:15Z");
  assert.match(formatted, /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
});

test("suggestCloneDatabaseName appends _copy and clamps to 64 characters", () => {
  assert.equal(suggestCloneDatabaseName("laravel_app"), "laravel_app_copy");
  assert.equal(suggestCloneDatabaseName("  uks_db  "), "uks_db_copy");

  const longSource = "a".repeat(64);
  const suggested = suggestCloneDatabaseName(longSource);
  assert.equal(suggested.length, 64);
  assert.equal(suggested.endsWith("_copy"), true);
});

test("validateCloneTargetName validates syntax, length, system DBs, source match, and duplicates", () => {
  const existing = ["laravel_app", "uks_db"];

  assert.equal(validateCloneTargetName("laravel_app_copy", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("   ", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("bad-name", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("bad;drop", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("a".repeat(65), "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("mysql", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("INFORMATION_SCHEMA", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("LARAVEL_APP", "laravel_app", existing), null);
  assert.notEqual(validateCloneTargetName("UKS_DB", "laravel_app", existing), null);
});
