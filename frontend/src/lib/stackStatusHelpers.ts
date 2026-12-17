import type { DashboardState, ServiceStatus } from "../types/havenamp";

export interface StackStatusSummary {
  pillClass: string;
  dotClass: string;
  label: string;
}

export interface ServiceRowVisualState {
  dotClass: string;
  badgeText?: string;
}

export function resolveStackStatusSummary(dashboard: DashboardState | null): StackStatusSummary {
  if (!dashboard) {
    return {
      pillClass: "pill-muted",
      dotClass: "dot-muted",
      label: "Checking...",
    };
  }
  if (!dashboard.ready) {
    return {
      pillClass: "pill-warn",
      dotClass: "dot-warn",
      label: `Missing binaries (${dashboard.missingBinaries.length})`,
    };
  }

  const services = dashboard.services ?? [];
  const totalServices = services.length;
  const runningCount = services.filter((s) => s.running).length;

  if (runningCount === totalServices && totalServices > 0) {
    return {
      pillClass: "pill-ok",
      dotClass: "dot-ok",
      label: "All services operational",
    };
  }

  if (dashboard.config.skipMysqlOnStartAll) {
    const nginxRunning = services.some((s) => s.id === "nginx" && s.running);
    const phpRunning = services.some((s) => s.id === "php" && s.running);
    const mysqlStopped = services.some((s) => s.id === "mysql" && !s.running);
    if (nginxRunning && phpRunning && mysqlStopped) {
      return {
        pillClass: "pill-ok",
        dotClass: "dot-ok",
        label: "Web stack active (MySQL on-demand)",
      };
    }
  }

  if (runningCount > 0) {
    return {
      pillClass: "pill-warn",
      dotClass: "dot-warn",
      label: `${runningCount}/${totalServices} services running`,
    };
  }

  return {
    pillClass: "pill-err",
    dotClass: "dot-err",
    label: "All services stopped",
  };
}

export function resolveServiceRowState(
  svc: ServiceStatus,
  skipMysqlOnStartAll?: boolean
): ServiceRowVisualState {
  if (svc.running) {
    return { dotClass: "dot-ok" };
  }
  if (!svc.installed) {
    return { dotClass: "dot-warn" };
  }
  if (svc.id === "mysql" && Boolean(skipMysqlOnStartAll)) {
    return {
      dotClass: "dot-muted",
      badgeText: "On-demand",
    };
  }
  return { dotClass: "dot-err" };
}
