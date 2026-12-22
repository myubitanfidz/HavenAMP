import { memo } from "react";
import type { PHPVersionsOverview } from "../types/runtimeControl";
import { GlobalPHPVersionCard } from "./GlobalPHPVersionCard";
import { NginxConfigCheckCard } from "./NginxConfigCheckCard";
import { PHPExtensionsPanel } from "./PHPExtensionsPanel";
import "../styles/settings.css";

interface RuntimeControlTabProps {
  phpOverview: PHPVersionsOverview | null;
  phpOverviewLoading: boolean;
  onOverviewChange: (next: PHPVersionsOverview) => void;
  onRefreshDashboard: () => Promise<void>;
  onNotify: (tone: "ok" | "warn" | "err", message: string) => void;
}

export const RuntimeControlTab = memo(function RuntimeControlTab({
  phpOverview,
  phpOverviewLoading,
  onOverviewChange,
  onRefreshDashboard,
  onNotify,
}: RuntimeControlTabProps) {
  return (
    <div className="section-group">
      <GlobalPHPVersionCard
        overview={phpOverview}
        loading={phpOverviewLoading}
        onOverviewChange={onOverviewChange}
        onRefreshDashboard={onRefreshDashboard}
        onNotify={onNotify}
      />
      <NginxConfigCheckCard onNotify={onNotify} />
      <PHPExtensionsPanel
        phpOverview={phpOverview}
        onRefreshDashboard={onRefreshDashboard}
        onNotify={onNotify}
      />
    </div>
  );
});
