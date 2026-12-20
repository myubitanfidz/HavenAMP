import assert from "node:assert/strict";
import test from "node:test";
import {
  MAX_PROXY_PORT,
  MIN_PROXY_PORT,
  PROJECT_TYPE_PHP,
  PROJECT_TYPE_PROXY,
  effectiveProjectType,
  formatProxyBadge,
  formatProxyUpstream,
  isProxyProject,
  slugifyFolderName,
  validateProxyPort,
} from "../src/lib/projectProxyHelpers.ts";

test("effectiveProjectType and isProxyProject handle legacy, case, and whitespace", () => {
  assert.equal(PROJECT_TYPE_PHP, "php");
  assert.equal(PROJECT_TYPE_PROXY, "proxy");
  assert.equal(MIN_PROXY_PORT, 1);
  assert.equal(MAX_PROXY_PORT, 65535);

  assert.equal(effectiveProjectType(undefined), "php");
  assert.equal(effectiveProjectType(null), "php");
  assert.equal(effectiveProjectType({}), "php");
  assert.equal(effectiveProjectType({ type: "" }), "php");
  assert.equal(effectiveProjectType({ type: "php" }), "php");
  assert.equal(effectiveProjectType({ type: "laravel" }), "php");
  assert.equal(effectiveProjectType({ type: "proxy" }), "proxy");
  assert.equal(effectiveProjectType({ type: " PROXY " }), "proxy");
  assert.equal(effectiveProjectType({ type: "Proxy" }), "proxy");

  assert.equal(isProxyProject(undefined), false);
  assert.equal(isProxyProject({ type: "php" }), false);
  assert.equal(isProxyProject({ type: "proxy" }), true);
  assert.equal(isProxyProject({ type: " PrOxY " }), true);
});

test("validateProxyPort enforces integer bounds 1..65535 and rejects non-port inputs", () => {
  assert.deepEqual(validateProxyPort("1"), { port: 1, error: null });
  assert.deepEqual(validateProxyPort("5173"), { port: 5173, error: null });
  assert.deepEqual(validateProxyPort(" 3000 "), { port: 3000, error: null });
  assert.deepEqual(validateProxyPort("65535"), { port: 65535, error: null });
  assert.deepEqual(validateProxyPort(8080), { port: 8080, error: null });

  const invalidCases = [
    "",
    "   ",
    "0",
    0,
    -1,
    "-5173",
    "+5173",
    "65536",
    65536,
    99999999999999999999999,
    "5173.5",
    5173.5,
    Number.NaN,
    Number.POSITIVE_INFINITY,
    "51 73",
    "abc",
    "http://127.0.0.1:5173",
    "127.0.0.1:5173",
    "localhost:3000",
    "1e3",
  ];

  for (const input of invalidCases) {
    const res = validateProxyPort(input);
    assert.equal(res.port, null, `Expected invalid for ${String(input)}`);
    assert.ok(res.error && res.error.length > 0, `Expected error message for ${String(input)}`);
  }
});

test("validateProxyPort rejects collisions with active Nginx HTTP and HTTPS ports", () => {
  const hitHttp = validateProxyPort("80", 80, 443);
  assert.equal(hitHttp.port, null);
  assert.match(hitHttp.error ?? "", /80/);
  assert.match(hitHttp.error ?? "", /HTTP/);

  const hitHttps = validateProxyPort(8443, 8080, 8443);
  assert.equal(hitHttps.port, null);
  assert.match(hitHttps.error ?? "", /8443/);
  assert.match(hitHttps.error ?? "", /HTTPS/);

  // Non-positive Nginx ports are ignored.
  assert.deepEqual(validateProxyPort(80, 0, 0), { port: 80, error: null });
  assert.deepEqual(validateProxyPort(5173, 80, 443), { port: 5173, error: null });
});

test("formatProxyUpstream and formatProxyBadge format valid and invalid ports cleanly", () => {
  assert.equal(formatProxyUpstream(5173), "127.0.0.1:5173");
  assert.equal(formatProxyUpstream(1), "127.0.0.1:1");
  assert.equal(formatProxyUpstream(65535), "127.0.0.1:65535");
  assert.equal(formatProxyUpstream(0), "-");
  assert.equal(formatProxyUpstream(65536), "-");
  assert.equal(formatProxyUpstream(3000.5), "-");
  assert.equal(formatProxyUpstream(undefined), "-");
  assert.equal(formatProxyUpstream(null), "-");

  assert.equal(formatProxyBadge(5173), "Proxy :5173");
  assert.equal(formatProxyBadge(8080), "Proxy :8080");
  assert.equal(formatProxyBadge(0), "Proxy");
  assert.equal(formatProxyBadge(65536), "Proxy");
  assert.equal(formatProxyBadge(undefined), "Proxy");
  assert.equal(formatProxyBadge(null), "Proxy");
});

test("slugifyFolderName extracts Windows/POSIX basenames and caps at 63 chars", () => {
  assert.equal(slugifyFolderName("C:\\Users\\Dev\\My Cool App"), "my-cool-app");
  assert.equal(slugifyFolderName("D:\\Projects\\vite_app-2026\\"), "vite-app-2026");
  assert.equal(slugifyFolderName("/home/dev/Next.js Demo///"), "next-js-demo");
  assert.equal(slugifyFolderName("---hello---world---"), "hello-world");
  assert.equal(slugifyFolderName(""), "");
  assert.equal(slugifyFolderName("   "), "");
  assert.equal(slugifyFolderName("///"), "");

  const longSlug = slugifyFolderName(`C:\\work\\${"a".repeat(62)}-extra-suffix`);
  assert.equal(longSlug.length, 62);
  assert.equal(longSlug.endsWith("-"), false);

  const veryLong = slugifyFolderName(`/tmp/${"x".repeat(80)}`);
  assert.equal(veryLong.length, 63);
});
