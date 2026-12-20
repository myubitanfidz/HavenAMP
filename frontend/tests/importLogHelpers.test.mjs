import assert from "node:assert/strict";
import test from "node:test";
import {
  calculateProgressPercent,
  extractWindowsFileName,
  formatByteSize,
  isSupportedSQLDumpPath,
  summarizeLogCleanResult,
} from "../src/lib/importLogHelpers.ts";

test("formatByteSize formats B, KB, MB, GB and guards invalid values", () => {
  assert.equal(formatByteSize(0), "0 B");
  assert.equal(formatByteSize(-1024), "0 B");
  assert.equal(formatByteSize(Number.NaN), "0 B");
  assert.equal(formatByteSize(Number.POSITIVE_INFINITY), "0 B");
  assert.equal(formatByteSize(512), "512 B");
  assert.equal(formatByteSize(1536), "1.50 KB");
  assert.equal(formatByteSize(15 * 1024 * 1024), "15.0 MB");
  assert.equal(formatByteSize(2 * 1024 * 1024 * 1024), "2.00 GB");
  assert.equal(formatByteSize(2048 * 1024 * 1024 * 1024), "2048 GB");
});

test("calculateProgressPercent clamps to 0..100 and guards invalid values", () => {
  assert.equal(calculateProgressPercent(0, 100), 0);
  assert.equal(calculateProgressPercent(-5, 100), 0);
  assert.equal(calculateProgressPercent(50, 0), 0);
  assert.equal(calculateProgressPercent(50, -100), 0);
  assert.equal(calculateProgressPercent(Number.NaN, 100), 0);
  assert.equal(calculateProgressPercent(50, Number.POSITIVE_INFINITY), 0);
  assert.equal(calculateProgressPercent(1, 3), 33);
  assert.equal(calculateProgressPercent(50, 100), 50);
  assert.equal(calculateProgressPercent(250, 100), 100);
});

test("extractWindowsFileName handles Windows, POSIX, trailing slashes, and empty paths", () => {
  assert.equal(extractWindowsFileName("C:\\dumps\\app.sql.gz"), "app.sql.gz");
  assert.equal(extractWindowsFileName("/var/backups/db.sql"), "db.sql");
  assert.equal(extractWindowsFileName("C:\\dumps\\db.sql\\\\"), "db.sql");
  assert.equal(extractWindowsFileName("/var/backups/db.sql///"), "db.sql");
  assert.equal(extractWindowsFileName("standalone.sql"), "standalone.sql");
  assert.equal(extractWindowsFileName("C:\\"), "");
  assert.equal(extractWindowsFileName("///"), "");
  assert.equal(extractWindowsFileName("   "), "");
  assert.equal(extractWindowsFileName(""), "");
});

test("isSupportedSQLDumpPath checks .sql and .sql.gz case-insensitively with non-empty stem", () => {
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\backup.sql"), true);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\backup.SQL"), true);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\backup.sql.gz"), true);
  assert.equal(isSupportedSQLDumpPath("/tmp/prod.db.SQL.GZ"), true);
  assert.equal(isSupportedSQLDumpPath(".sql"), false);
  assert.equal(isSupportedSQLDumpPath(".sql.gz"), false);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\.sql"), false);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\.sql.gz"), false);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\..sql"), false);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\...sql.gz"), false);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\backup.txt"), false);
  assert.equal(isSupportedSQLDumpPath("C:\\dumps\\backup.gz"), false);
  assert.equal(isSupportedSQLDumpPath(""), false);
});

test("summarizeLogCleanResult maps failure, locked-file warning, and clean success", () => {
  const errSummary = summarizeLogCleanResult({
    success: false,
    message: "Akses ditolak.",
    freedBytes: 0,
    cleanedFiles: 0,
    skippedFiles: 0,
    categories: ["nginx"],
  });
  assert.equal(errSummary.tone, "err");
  assert.equal(errSummary.message, "Akses ditolak.");

  const warnSummary = summarizeLogCleanResult({
    success: true,
    message: "Partial clean",
    freedBytes: 2 * 1024 * 1024,
    cleanedFiles: 3,
    skippedFiles: 1,
    categories: ["nginx", "php"],
  });
  assert.equal(warnSummary.tone, "warn");
  assert.match(warnSummary.message, /2\.00 MB/);
  assert.match(warnSummary.message, /3 file/);
  assert.match(warnSummary.message, /1 file/);
  assert.match(warnSummary.message, /terkunci/i);

  const okSummary = summarizeLogCleanResult({
    success: true,
    message: "Cleaned",
    freedBytes: 1536,
    cleanedFiles: 4,
    skippedFiles: 0,
    categories: ["app"],
  });
  assert.equal(okSummary.tone, "ok");
  assert.match(okSummary.message, /1\.50 KB/);
  assert.match(okSummary.message, /4 file/);

  const noopSummary = summarizeLogCleanResult({
    success: true,
    message: "Tidak ada berkas log yang perlu dibersihkan.",
    freedBytes: 0,
    cleanedFiles: 0,
    skippedFiles: 0,
    categories: ["nginx"],
  });
  assert.equal(noopSummary.tone, "ok");
  assert.equal(noopSummary.message, "Tidak ada berkas log yang perlu dibersihkan.");
});
