import assert from "node:assert/strict";
import test from "node:test";
import {
  buildProjectLANUrl,
  buildSSLIPDomain,
  countActiveLANProjects,
  countStaleLANProjects,
  formatLANFirewallStatus,
  hasProjectLANIPMismatch,
  isValidLANIPv4,
} from "../src/lib/lanAccessHelpers.ts";

test("isValidLANIPv4 accepts valid LAN IPv4 and rejects invalid/reserved addresses", () => {
  assert.equal(isValidLANIPv4("192.168.1.42"), true);
  assert.equal(isValidLANIPv4("10.0.0.5"), true);
  assert.equal(isValidLANIPv4("172.16.10.20"), true);
  assert.equal(isValidLANIPv4("100.64.0.1"), true);
  assert.equal(isValidLANIPv4("169.253.1.1"), true);
  assert.equal(isValidLANIPv4("223.255.255.254"), true);

  const invalid = [
    undefined,
    null,
    "",
    "   ",
    " 192.168.1.42",
    "192.168.1.42 ",
    "192.168.1.42\n",
    "192.168.1.42\t",
    "192.168.01.42",
    "010.0.0.1",
    "192.168.1.042",
    "256.168.1.1",
    "192.168.1.300",
    "192.168.1",
    "192.168.1.1.1",
    "127.0.0.1",
    "127.255.255.254",
    "0.0.0.0",
    "0.1.2.3",
    "169.254.0.1",
    "169.254.255.254",
    "224.0.0.1",
    "239.255.255.255",
    "240.0.0.1",
    "255.255.255.255",
    "localhost",
    "192.168.1.1/24",
    "192.168.1.1:80",
    "::1",
    "192.168.1.1;rm -rf /",
  ];

  for (const input of invalid) {
    assert.equal(isValidLANIPv4(input), false, `Expected invalid IPv4 for ${String(input)}`);
  }
});

test("buildSSLIPDomain normalizes .test domains, validates labels, and enforces length limit", () => {
  assert.equal(buildSSLIPDomain("myapp.test", "192.168.1.42"), "myapp.192.168.1.42.sslip.io");
  assert.equal(
    buildSSLIPDomain("  API.MyApp.TEST  ", "10.0.0.9"),
    "api.myapp.10.0.0.9.sslip.io"
  );
  assert.equal(buildSSLIPDomain("a", "192.168.0.2"), "a.192.168.0.2.sslip.io");
  assert.equal(buildSSLIPDomain("sub-1.demo-app", "172.16.1.2"), "sub-1.demo-app.172.16.1.2.sslip.io");

  // Reject invalid IPs
  assert.equal(buildSSLIPDomain("myapp.test", "127.0.0.1"), null);
  assert.equal(buildSSLIPDomain("myapp.test", " 192.168.1.42 "), null);
  assert.equal(buildSSLIPDomain("myapp.test", ""), null);
  assert.equal(buildSSLIPDomain("myapp.test", null), null);

  // Reject empty / invalid labels / injection attempts
  assert.equal(buildSSLIPDomain("", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain(".test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("myapp.test.", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("-bad.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad-.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad..label.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad_label.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad/path.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad:80.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad host.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain("bad\n.test", "192.168.1.42"), null);
  assert.equal(buildSSLIPDomain(`${"a".repeat(64)}.test`, "192.168.1.42"), null);

  // Total domain length boundary (<= 253)
  const ip = "192.168.1.42";
  const suffixLen = `.${ip}.sslip.io`.length; // 22
  const exactBase = `${"a".repeat(60)}.${"b".repeat(60)}.${"c".repeat(60)}.${"d".repeat(
    253 - suffixLen - 183
  )}`;
  const exact = buildSSLIPDomain(`${exactBase}.test`, ip);
  assert.ok(exact);
  assert.equal(exact.length, 253);

  const tooLongBase = `${"a".repeat(60)}.${"b".repeat(60)}.${"c".repeat(60)}.${"d".repeat(
    254 - suffixLen - 183
  )}`;
  assert.equal(buildSSLIPDomain(`${tooLongBase}.test`, ip), null);
});

test("buildProjectLANUrl handles HTTP/HTTPS, default/custom ports, fallback IP, and invalid inputs", () => {
  assert.equal(
    buildProjectLANUrl({ domain: "shop.test", sslEnabled: false, lanIp: "192.168.1.10" }),
    "http://shop.192.168.1.10.sslip.io"
  );
  assert.equal(
    buildProjectLANUrl({ domain: "shop.test", sslEnabled: true, lanIp: "192.168.1.10" }),
    "https://shop.192.168.1.10.sslip.io"
  );
  assert.equal(
    buildProjectLANUrl({ domain: "shop.test", sslEnabled: false, lanIp: "192.168.1.10" }, 80, 443),
    "http://shop.192.168.1.10.sslip.io"
  );
  assert.equal(
    buildProjectLANUrl({ domain: "shop.test", sslEnabled: true, lanIp: "192.168.1.10" }, 8080, 443),
    "https://shop.192.168.1.10.sslip.io"
  );
  assert.equal(
    buildProjectLANUrl(
      { domain: "shop.test", sslEnabled: false, lanIp: "192.168.1.10" },
      8080,
      8443
    ),
    "http://shop.192.168.1.10.sslip.io:8080"
  );
  assert.equal(
    buildProjectLANUrl(
      { domain: "shop.test", sslEnabled: true, lanIp: "192.168.1.10" },
      8080,
      8443
    ),
    "https://shop.192.168.1.10.sslip.io:8443"
  );
  // Invalid custom ports fall back to omitting default port
  assert.equal(
    buildProjectLANUrl({ domain: "shop.test", sslEnabled: false, lanIp: "192.168.1.10" }, 0, 443),
    "http://shop.192.168.1.10.sslip.io"
  );
  assert.equal(
    buildProjectLANUrl(
      { domain: "shop.test", sslEnabled: true, lanIp: "192.168.1.10" },
      80,
      70000
    ),
    "https://shop.192.168.1.10.sslip.io"
  );
  // Fallback IP when project.lanIp is empty or invalid
  assert.equal(
    buildProjectLANUrl(
      { domain: "shop.test", sslEnabled: false, lanIp: "" },
      80,
      443,
      "192.168.0.55"
    ),
    "http://shop.192.168.0.55.sslip.io"
  );
  assert.equal(
    buildProjectLANUrl(
      { domain: "shop.test", sslEnabled: true, lanIp: "127.0.0.1" },
      80,
      8443,
      "10.0.0.8"
    ),
    "https://shop.10.0.0.8.sslip.io:8443"
  );
  // No valid IP or invalid domain returns null
  assert.equal(
    buildProjectLANUrl({ domain: "shop.test", sslEnabled: false, lanIp: "" }, 80, 443, ""),
    null
  );
  assert.equal(
    buildProjectLANUrl({ domain: "bad/domain.test", sslEnabled: false, lanIp: "192.168.1.10" }),
    null
  );
});

test("hasProjectLANIPMismatch, countActiveLANProjects, and countStaleLANProjects work accurately", () => {
  const projects = [
    { lanAccess: true, lanIp: "192.168.1.10" },
    { lanAccess: true, lanIp: "192.168.1.20" },
    { lanAccess: true, lanIp: " 192.168.1.10 " },
    { lanAccess: true, lanIp: "" },
    { lanAccess: false, lanIp: "192.168.1.99" },
    { lanAccess: undefined, lanIp: undefined },
  ];

  assert.equal(hasProjectLANIPMismatch(projects[0], "192.168.1.10"), false);
  assert.equal(hasProjectLANIPMismatch(projects[1], "192.168.1.10"), true);
  assert.equal(hasProjectLANIPMismatch(projects[2], "192.168.1.10"), false);
  assert.equal(hasProjectLANIPMismatch(projects[3], "192.168.1.10"), true);
  assert.equal(hasProjectLANIPMismatch(projects[4], "192.168.1.10"), false);
  assert.equal(hasProjectLANIPMismatch(projects[1], "127.0.0.1"), false);
  assert.equal(hasProjectLANIPMismatch(projects[1], ""), false);
  assert.equal(hasProjectLANIPMismatch(projects[1], null), false);

  assert.equal(countActiveLANProjects([]), 0);
  assert.equal(countActiveLANProjects(projects), 4);
  assert.equal(countStaleLANProjects(projects, "192.168.1.10"), 2);
  assert.equal(countStaleLANProjects(projects, ""), 0);
  assert.equal(countStaleLANProjects(projects, "169.254.1.2"), 0);
});

test("formatLANFirewallStatus formats null, open, and closed states with fallback details", () => {
  assert.deepEqual(formatLANFirewallStatus(null), {
    tone: "muted",
    label: "Firewall Unknown",
    actionLabel: "Open Private Firewall",
    detail: "Status Windows Firewall (Private) belum dimuat.",
  });

  assert.deepEqual(formatLANFirewallStatus({ firewallEnabled: true, firewallMessage: "" }), {
    tone: "ok",
    label: "Private Firewall Open",
    actionLabel: "Close Firewall",
    detail: "Aturan Firewall profil Private aktif.",
  });

  assert.deepEqual(
    formatLANFirewallStatus({ firewallEnabled: true, firewallMessage: "Port 80/443 terbuka." }),
    {
      tone: "ok",
      label: "Private Firewall Open",
      actionLabel: "Close Firewall",
      detail: "Port 80/443 terbuka.",
    }
  );

  assert.deepEqual(formatLANFirewallStatus({ firewallEnabled: false, firewallMessage: "" }), {
    tone: "warn",
    label: "Private Firewall Closed",
    actionLabel: "Open Private Firewall",
    detail: "Buka Firewall profil Private agar HP di Wi-Fi yang sama bisa terhubung.",
  });

  assert.deepEqual(
    formatLANFirewallStatus({ firewallEnabled: false, firewallMessage: "Belum diizinkan." }),
    {
      tone: "warn",
      label: "Private Firewall Closed",
      actionLabel: "Open Private Firewall",
      detail: "Belum diizinkan.",
    }
  );
});
