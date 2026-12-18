import type { MailpitStatus, MailpitStorageMode } from "../types/havenamp";

export const DEFAULT_MAILPIT_SMTP_PORT = 1025;
export const DEFAULT_MAILPIT_HTTP_PORT = 8025;
export const DEFAULT_MAILPIT_MAX_MESSAGES = 500;
export const MAX_MAILPIT_MAX_MESSAGES = 50000;
export const DEFAULT_MAILPIT_RELEASE_URL = "https://github.com/axllent/mailpit/releases";

const PHP_OR_LARAVEL_FRAMEWORKS = new Set(["laravel", "php", "php-public", "wordpress"]);
const MAILPIT_OTP_RE = /^\d{4,8}$/;

export function normalizeMailpitOtp(otp?: string | null): string {
  const trimmed = (otp ?? "").trim();
  return MAILPIT_OTP_RE.test(trimmed) ? trimmed : "";
}

export function normalizeMailpitStorageMode(mode?: string | null): MailpitStorageMode {
  return (mode ?? "").trim().toLowerCase() === "ephemeral" ? "ephemeral" : "persistent";
}

export function shouldPollMailpit(params: {
  activeNav: string;
  windowVisible: boolean;
  installed: boolean;
  running: boolean;
}): boolean {
  return (
    params.activeNav === "mailpit" &&
    params.windowVisible === true &&
    params.installed === true &&
    params.running === true
  );
}

export function formatMailpitSummaryLine(
  status:
    | Pick<MailpitStatus, "installed" | "running" | "totalMessages" | "unreadMessages" | "recipients">
    | null
    | undefined
): string {
  if (!status) {
    return "Memeriksa status Local Mailpit...";
  }
  if (!status.installed) {
    return "Mailpit belum terpasang (0 MB RAM saat tidak dipakai).";
  }
  if (!status.running) {
    return "Mailpit sedang berhenti (0 MB RAM).";
  }

  const recipientCount = Array.isArray(status.recipients) ? status.recipients.length : 0;
  const total = Math.max(0, Number(status.totalMessages) || 0);
  const unread = Math.max(0, Number(status.unreadMessages) || 0);
  const base = `${recipientCount} alamat virtual aktif · ${total} pesan`;
  return unread > 0 ? `${base} (${unread} belum dibaca)` : base;
}

export function isPhpOrLaravelProject(framework?: string | null): boolean {
  return PHP_OR_LARAVEL_FRAMEWORKS.has((framework ?? "").trim().toLowerCase());
}
