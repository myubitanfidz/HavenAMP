import assert from "node:assert/strict";
import test from "node:test";
import {
  resolveServiceRowState,
  resolveStackStatusSummary,
} from "../src/lib/stackStatusHelpers.ts";

function makeDashboard(overrides = {}) {
  return {
    runtimeRoot: "C:\\HavenAMP\\runtime",
    appVersion: "1.8.1",
    config: {
      version: "1.0.0",
      firstRunCompleted: true,
      activeWebServer: "nginx",
      activePhpVersion: "php-8.3",
      ports: { http: 80, https: 443, mysql: 3306, phpCgiBase: 9001 },
      phpPoolWorkers: 4,
      memoryProfile: "balanced",
      syncUserPath: true,
      minimizeToTray: true,
      startMinimized: false,
      autoStartServices: false,
      skipMysqlOnStartAll: false,
    },
    services: [
      { id: "nginx", name: "Nginx", installed: true, running: false, port: 80, pids: [], version: "1.26", memoryMB: 0 },
      { id: "php", name: "PHP", installed: true, running: false, port: 9001, pids: [], version: "8.3", memoryMB: 0 },
      { id: "mysql", name: "MySQL", installed: true, running: false, port: 3306, pids: [], version: "8.0", memoryMB: 0 },
    ],
    projectCount: 0,
    missingBinaries: [],
    helperAvailable: true,
    ready: true,
    ...overrides,
  };
}

test("resolveStackStatusSummary handles loading, missing, operational, and on-demand states", () => {
  assert.deepEqual(resolveStackStatusSummary(null), {
    pillClass: "pill-muted",
    dotClass: "dot-muted",
    label: "Checking...",
  });

  const missingDash = makeDashboard({ ready: false, missingBinaries: ["mysql"] });
  assert.deepEqual(resolveStackStatusSummary(missingDash), {
    pillClass: "pill-warn",
    dotClass: "dot-warn",
    label: "Missing binaries (1)",
  });

  const allRunning = makeDashboard({
    services: makeDashboard().services.map((s) => ({ ...s, running: true })),
  });
  assert.deepEqual(resolveStackStatusSummary(allRunning), {
    pillClass: "pill-ok",
    dotClass: "dot-ok",
    label: "All services operational",
  });

  const webStackOnDemand = makeDashboard({
    config: { ...makeDashboard().config, skipMysqlOnStartAll: true },
    services: makeDashboard().services.map((s) =>
      s.id === "mysql" ? s : { ...s, running: true }
    ),
  });
  assert.deepEqual(resolveStackStatusSummary(webStackOnDemand), {
    pillClass: "pill-ok",
    dotClass: "dot-ok",
    label: "Web stack active (MySQL on-demand)",
  });

  const partialWithoutFlag = makeDashboard({
    services: makeDashboard().services.map((s) =>
      s.id === "mysql" ? s : { ...s, running: true }
    ),
  });
  assert.deepEqual(resolveStackStatusSummary(partialWithoutFlag), {
    pillClass: "pill-warn",
    dotClass: "dot-warn",
    label: "2/3 services running",
  });

  const partialOnlyNginx = makeDashboard({
    config: { ...makeDashboard().config, skipMysqlOnStartAll: true },
    services: makeDashboard().services.map((s) =>
      s.id === "nginx" ? { ...s, running: true } : s
    ),
  });
  assert.deepEqual(resolveStackStatusSummary(partialOnlyNginx), {
    pillClass: "pill-warn",
    dotClass: "dot-warn",
    label: "1/3 services running",
  });

  assert.deepEqual(resolveStackStatusSummary(makeDashboard()), {
    pillClass: "pill-err",
    dotClass: "dot-err",
    label: "All services stopped",
  });
});

test("resolveServiceRowState displays neutral On-demand badge only for stopped installed MySQL", () => {
  const mysqlStopped = { id: "mysql", name: "MySQL", installed: true, running: false, port: 3306, pids: [], version: "8.0", memoryMB: 0 };
  assert.deepEqual(resolveServiceRowState(mysqlStopped, true), {
    dotClass: "dot-muted",
    badgeText: "On-demand",
  });
  assert.deepEqual(resolveServiceRowState(mysqlStopped, false), {
    dotClass: "dot-err",
  });
  assert.deepEqual(resolveServiceRowState({ ...mysqlStopped, running: true }, true), {
    dotClass: "dot-ok",
  });
  assert.deepEqual(resolveServiceRowState({ ...mysqlStopped, installed: false }, true), {
    dotClass: "dot-warn",
  });

  const nginxStopped = { id: "nginx", name: "Nginx", installed: true, running: false, port: 80, pids: [], version: "1.26", memoryMB: 0 };
  assert.deepEqual(resolveServiceRowState(nginxStopped, true), {
    dotClass: "dot-err",
  });
});
