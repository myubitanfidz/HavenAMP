import assert from "node:assert/strict";
import test from "node:test";
import {
  filterUserDatabases,
  formatSnapshotSize,
  formatSnapshotTimestamp,
  isSystemDatabase,
  parseSnapshotFileName,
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
