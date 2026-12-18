import assert from "node:assert/strict";
import test from "node:test";
import {
  formatMailpitSummaryLine,
  isPhpOrLaravelProject,
  normalizeMailpitOtp,
  normalizeMailpitStorageMode,
  shouldPollMailpit,
} from "../src/lib/mailpitHelpers.ts";

test("normalizeMailpitStorageMode normalizes valid modes and defaults safely to persistent", () => {
  assert.equal(normalizeMailpitStorageMode("persistent"), "persistent");
  assert.equal(normalizeMailpitStorageMode("ephemeral"), "ephemeral");
  assert.equal(normalizeMailpitStorageMode(" EPHEMERAL "), "ephemeral");
  assert.equal(normalizeMailpitStorageMode("PERSISTENT"), "persistent");
  assert.equal(normalizeMailpitStorageMode(""), "persistent");
  assert.equal(normalizeMailpitStorageMode(undefined), "persistent");
  assert.equal(normalizeMailpitStorageMode(null), "persistent");
  assert.equal(normalizeMailpitStorageMode("unknown"), "persistent");
});

test("shouldPollMailpit returns true only when activeNav is mailpit, window visible, installed, and running", () => {
  assert.equal(
    shouldPollMailpit({
      activeNav: "mailpit",
      windowVisible: true,
      installed: true,
      running: true,
    }),
    true
  );

  assert.equal(
    shouldPollMailpit({
      activeNav: "home",
      windowVisible: true,
      installed: true,
      running: true,
    }),
    false
  );
  assert.equal(
    shouldPollMailpit({
      activeNav: "mailpit",
      windowVisible: false,
      installed: true,
      running: true,
    }),
    false
  );
  assert.equal(
    shouldPollMailpit({
      activeNav: "mailpit",
      windowVisible: true,
      installed: false,
      running: true,
    }),
    false
  );
  assert.equal(
    shouldPollMailpit({
      activeNav: "mailpit",
      windowVisible: true,
      installed: true,
      running: false,
    }),
    false
  );
});

test("formatMailpitSummaryLine handles null, uninstalled, stopped, empty, and active inbox states", () => {
  assert.equal(formatMailpitSummaryLine(null), "Memeriksa status Local Mailpit...");
  assert.equal(
    formatMailpitSummaryLine({
      installed: false,
      running: false,
      totalMessages: 0,
      unreadMessages: 0,
      recipients: [],
    }),
    "Mailpit belum terpasang (0 MB RAM saat tidak dipakai)."
  );
  assert.equal(
    formatMailpitSummaryLine({
      installed: true,
      running: false,
      totalMessages: 3,
      unreadMessages: 1,
      recipients: [],
    }),
    "Mailpit sedang berhenti (0 MB RAM)."
  );
  assert.equal(
    formatMailpitSummaryLine({
      installed: true,
      running: true,
      totalMessages: 0,
      unreadMessages: 0,
      recipients: [],
    }),
    "0 alamat virtual aktif · 0 pesan"
  );
  assert.equal(
    formatMailpitSummaryLine({
      installed: true,
      running: true,
      totalMessages: 4,
      unreadMessages: 0,
      recipients: [
        { address: "rina@coba.test", name: "Rina", total: 3, unread: 0 },
        { address: "admin@uks.test", name: "Admin", total: 1, unread: 0 },
      ],
    }),
    "2 alamat virtual aktif · 4 pesan"
  );
  assert.equal(
    formatMailpitSummaryLine({
      installed: true,
      running: true,
      totalMessages: 5,
      unreadMessages: 2,
      recipients: [{ address: "rina@coba.test", name: "Rina", total: 5, unread: 2 }],
    }),
    "1 alamat virtual aktif · 5 pesan (2 belum dibaca)"
  );
});

test("isPhpOrLaravelProject matches PHP/Laravel project frameworks and excludes static", () => {
  assert.equal(isPhpOrLaravelProject("laravel"), true);
  assert.equal(isPhpOrLaravelProject("php"), true);
  assert.equal(isPhpOrLaravelProject("php-public"), true);
  assert.equal(isPhpOrLaravelProject("wordpress"), true);
  assert.equal(isPhpOrLaravelProject(" Laravel "), true);
  assert.equal(isPhpOrLaravelProject("static"), false);
  assert.equal(isPhpOrLaravelProject(""), false);
  assert.equal(isPhpOrLaravelProject(undefined), false);
});

test("normalizeMailpitOtp validates 4-8 digit OTP codes and rejects invalid values", () => {
  assert.equal(normalizeMailpitOtp("4829"), "4829");
  assert.equal(normalizeMailpitOtp("482910"), "482910");
  assert.equal(normalizeMailpitOtp("12345678"), "12345678");
  assert.equal(normalizeMailpitOtp(" 839201 "), "839201");
  assert.equal(normalizeMailpitOtp("123"), "");
  assert.equal(normalizeMailpitOtp("123456789"), "");
  assert.equal(normalizeMailpitOtp("12ab34"), "");
  assert.equal(normalizeMailpitOtp("123-456"), "");
  assert.equal(normalizeMailpitOtp(""), "");
  assert.equal(normalizeMailpitOtp("   "), "");
  assert.equal(normalizeMailpitOtp(undefined), "");
  assert.equal(normalizeMailpitOtp(null), "");
});
