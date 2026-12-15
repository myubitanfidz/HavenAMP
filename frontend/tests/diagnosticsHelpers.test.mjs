import assert from "node:assert/strict";
import test from "node:test";
import {
  applyHealResultToReport,
  computeOverallDiagnosticStatus,
  formatDiagnosticTime,
  getStatusMeta,
  summarizeStatusCounts,
} from "../src/lib/diagnosticsHelpers.ts";

function makeItem(id, status, summary = "Ringkasan") {
  return {
    id,
    title: id,
    status,
    summary,
    details: ["baris 1"],
    canSelfHeal: status !== "healthy",
    requiresAdmin: id !== "port_conflicts",
  };
}

test("computeOverallDiagnosticStatus prioritizes critical > warning > healthy", () => {
  assert.equal(computeOverallDiagnosticStatus([]), "healthy");
  assert.equal(
    computeOverallDiagnosticStatus([makeItem("ntfs_acl", "healthy"), makeItem("ssl_root_ca", "healthy")]),
    "healthy"
  );
  assert.equal(
    computeOverallDiagnosticStatus([makeItem("ntfs_acl", "healthy"), makeItem("ssl_root_ca", "warning")]),
    "warning"
  );
  assert.equal(
    computeOverallDiagnosticStatus([
      makeItem("ntfs_acl", "warning"),
      makeItem("port_conflicts", "critical"),
      makeItem("hosts_helper", "healthy"),
    ]),
    "critical"
  );
});

test("applyHealResultToReport updates target item immutably and recalculates overallStatus", () => {
  const originalItems = [
    makeItem("ntfs_acl", "critical", "ACL longgar"),
    makeItem("ssl_root_ca", "warning", "CA belum tepercaya"),
  ];
  const originalReport = {
    checkedAt: "2026-12-15T04:00:00Z",
    overallStatus: "critical",
    items: originalItems,
  };

  const recheckItem = makeItem("ntfs_acl", "healthy", "ACL aman");
  const nextFromCriticalToWarn = applyHealResultToReport(originalReport, {
    checkId: "ntfs_acl",
    healed: true,
    message: "Berhasil dikunci",
    recheck: recheckItem,
  });

  assert.equal(nextFromCriticalToWarn.checkedAt, "2026-12-15T04:00:00Z");
  assert.equal(nextFromCriticalToWarn.overallStatus, "warning");
  assert.equal(nextFromCriticalToWarn.items[0].status, "healthy");
  assert.equal(nextFromCriticalToWarn.items[0].summary, "ACL aman");
  assert.notEqual(nextFromCriticalToWarn, originalReport);
  assert.notEqual(nextFromCriticalToWarn.items, originalReport.items);
  assert.equal(originalReport.overallStatus, "critical");
  assert.equal(originalReport.items[0].status, "critical");
  assert.equal(originalReport.items[0].summary, "ACL longgar");

  const nextToHealthy = applyHealResultToReport(nextFromCriticalToWarn, {
    checkId: "ssl_root_ca",
    healed: true,
    message: "CA dipasang",
    recheck: makeItem("ssl_root_ca", "healthy", "CA aktif"),
  });
  assert.equal(nextToHealthy.overallStatus, "healthy");

  const missingTarget = applyHealResultToReport(originalReport, {
    checkId: "hosts_helper",
    healed: false,
    message: "Tidak ditemukan",
    recheck: makeItem("hosts_helper", "healthy", "Sehat"),
  });
  assert.equal(missingTarget.overallStatus, "critical");
  assert.equal(missingTarget.items.length, 2);
});

test("summarizeStatusCounts tallies healthy, warning, and critical counts", () => {
  assert.deepEqual(summarizeStatusCounts([]), {
    healthy: 0,
    warning: 0,
    critical: 0,
  });

  const counts = summarizeStatusCounts([
    makeItem("ntfs_acl", "healthy"),
    makeItem("ssl_root_ca", "warning"),
    makeItem("port_conflicts", "critical"),
    makeItem("hosts_helper", "healthy"),
  ]);
  assert.deepEqual(counts, {
    healthy: 2,
    warning: 1,
    critical: 1,
  });
});

test("getStatusMeta returns expected label, colorClass, and icon per status", () => {
  const critical = getStatusMeta("critical");
  const warning = getStatusMeta("warning");
  const healthy = getStatusMeta("healthy");

  assert.deepEqual(critical, {
    label: "Kritis",
    colorClass: "diag-status-critical",
    icon: "x-circle",
  });
  assert.deepEqual(warning, {
    label: "Peringatan",
    colorClass: "diag-status-warning",
    icon: "alert-triangle",
  });
  assert.deepEqual(healthy, {
    label: "Sehat",
    colorClass: "diag-status-healthy",
    icon: "check-circle",
  });
});

test("formatDiagnosticTime formats same-day, other-day, and invalid timestamps", () => {
  const referenceNow = new Date(2026, 11, 15, 14, 0, 0);
  const sameDay = new Date(2026, 11, 15, 9, 5, 7);
  const expectedSameTime = `${String(sameDay.getHours()).padStart(2, "0")}:${String(
    sameDay.getMinutes()
  ).padStart(2, "0")}:${String(sameDay.getSeconds()).padStart(2, "0")}`;

  assert.equal(
    formatDiagnosticTime(sameDay.toISOString(), referenceNow),
    `Hari ini pukul ${expectedSameTime}`
  );

  const otherDay = new Date(2026, 11, 14, 21, 30, 45);
  const expectedOtherTime = `${String(otherDay.getHours()).padStart(2, "0")}:${String(
    otherDay.getMinutes()
  ).padStart(2, "0")}:${String(otherDay.getSeconds()).padStart(2, "0")}`;
  const formattedOther = formatDiagnosticTime(otherDay.toISOString(), referenceNow);
  assert.equal(formattedOther.startsWith("Hari ini"), false);
  assert.equal(formattedOther.endsWith(`pukul ${expectedOtherTime}`), true);

  assert.equal(formatDiagnosticTime("", referenceNow), "-");
  assert.equal(formatDiagnosticTime("   ", referenceNow), "-");
  assert.equal(formatDiagnosticTime("bukan-tanggal", referenceNow), "-");
});
