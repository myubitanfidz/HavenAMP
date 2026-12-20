import { buildProjectLANUrl, hasProjectLANIPMismatch } from "../lib/lanAccessHelpers";
import type { Project } from "../types/havenamp";

interface ProjectLANBoxProps {
  project: Project;
  currentIp: string;
  httpPort: number;
  httpsPort: number;
  onCopyURL: (url: string) => void;
}

export function ProjectLANBox({
  project,
  currentIp,
  httpPort,
  httpsPort,
  onCopyURL,
}: ProjectLANBoxProps) {
  const isLANStale = hasProjectLANIPMismatch(project, currentIp);
  // Pass "" as fallbackIp so Copy URL only appears for a valid IP actually served by Nginx.
  const servedUrl = buildProjectLANUrl(project, httpPort, httpsPort, "");
  const badgeTone = isLANStale ? "warn" : servedUrl ? "ok" : "muted";

  return (
    <div className={`lan-access-box${isLANStale ? " is-stale" : ""}`}>
      <div className="lan-access-row">
        <div className="lan-access-meta">
          <span
            className={`pill pill-${badgeTone} lan-access-pill`}
            title={
              isLANStale
                ? `IP proyek (${project.lanIp || "kosong"}) tidak cocok dengan IP laptop saat ini (${currentIp}).`
                : undefined
            }
          >
            <span className={`dot dot-${badgeTone}`} aria-hidden="true" />
            {isLANStale ? "LAN IP Stale" : "Wi-Fi LAN"}
          </span>
          {servedUrl ? (
            <span
              className="mono lan-access-url scrollable-mono"
              title={
                isLANStale
                  ? `${servedUrl} — IP berbeda dari laptop (${currentIp}). Klik Sync LAN IP.`
                  : servedUrl
              }
            >
              {servedUrl}
            </span>
          ) : (
            <span className="muted lan-access-fallback">
              {isLANStale
                ? "URL LAN belum aktif di Nginx — klik Sync LAN IP di bilah atas agar memakai IP laptop saat ini."
                : "IP LAN valid belum terdeteksi — sambungkan Wi-Fi lalu klik Sync LAN IP."}
            </span>
          )}
        </div>
        {servedUrl && (
          <div className="btn-row tunnel-actions">
            <button
              type="button"
              className="btn btn-xs btn-ghost"
              onClick={() => onCopyURL(servedUrl)}
            >
              Copy URL
            </button>
          </div>
        )}
      </div>
      {isLANStale && (
        <div className="lan-access-note muted">
          IP tersimpan (<span className="mono">{project.lanIp || "kosong"}</span>) berbeda dari IP
          laptop saat ini (<span className="mono">{currentIp}</span>). Klik{" "}
          <strong>Sync LAN IP</strong> di bilah atas agar URL sesuai.
        </div>
      )}
    </div>
  );
}
