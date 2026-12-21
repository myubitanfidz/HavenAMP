import assert from "node:assert/strict";
import test from "node:test";
import {
  formatDevicesSummary,
  formatMobileProjectTypeLabel,
  formatRunOnDeviceLabel,
  getConnectionBadge,
  getDeviceHint,
  getDeviceStatusBadge,
  parseBridgePortsInput,
  partitionMobileDevices,
  resolveActiveOnlineTarget,
  resolveActiveTargetSerial,
  validatePairingCode,
  validateWirelessAddress,
} from "../src/lib/deviceHelpers.ts";

test("validateWirelessAddress accepts valid IPv4, hostname, and bracketed IPv6 addresses", () => {
  assert.deepEqual(validateWirelessAddress("192.168.1.50:5555"), {
    valid: true,
    normalized: "192.168.1.50:5555",
    error: "",
  });
  assert.deepEqual(validateWirelessAddress("  10.0.0.2:37123  "), {
    valid: true,
    normalized: "10.0.0.2:37123",
    error: "",
  });
  assert.deepEqual(validateWirelessAddress("pixel-7.local:5555"), {
    valid: true,
    normalized: "pixel-7.local:5555",
    error: "",
  });
  assert.deepEqual(validateWirelessAddress("[::1]:5555"), {
    valid: true,
    normalized: "[::1]:5555",
    error: "",
  });
  assert.deepEqual(validateWirelessAddress("[fe80::1]:4242"), {
    valid: true,
    normalized: "[fe80::1]:4242",
    error: "",
  });
  assert.deepEqual(validateWirelessAddress("192.168.1.1:65535"), {
    valid: true,
    normalized: "192.168.1.1:65535",
    error: "",
  });
});

test("validateWirelessAddress rejects empty, injection, control chars, bad host, and invalid ports", () => {
  const invalidCases = [
    "",
    "   ",
    "-s 192.168.1.50:5555",
    "-connect:5555",
    "192.168.1.50",
    "192.168.1.50:",
    "192.168.1.50:0",
    "192.168.1.50:65536",
    "192.168.1.50:-5555",
    "192.168.1.50:+5555",
    "192.168.1.50:05555",
    "192.168.1.50:abc",
    "192.168.1.50:5555 extra",
    "192.168.1.50:5555\n",
    "192.168.1.50\u0000:5555",
    "999.168.1.1:5555",
    "192.168.1:5555",
    ".example.com:5555",
    "example.com.:5555",
    "example..com:5555",
    "bad-.example.com:5555",
    "::1:5555",
    "[::1]",
    "[::1]5555",
    "[not-ipv6]:5555",
    "[1::2::3]:5555",
    ":5555",
  ];
  for (const input of invalidCases) {
    const res = validateWirelessAddress(input);
    assert.equal(res.valid, false, `expected invalid for ${JSON.stringify(input)}`);
    assert.ok(res.error.length > 0, `expected error message for ${JSON.stringify(input)}`);
  }
});

test("validatePairingCode accepts exact 6 ASCII digits and rejects everything else", () => {
  assert.deepEqual(validatePairingCode("123456"), {
    valid: true,
    normalized: "123456",
    error: "",
  });
  assert.deepEqual(validatePairingCode("  004829  "), {
    valid: true,
    normalized: "004829",
    error: "",
  });
  for (const bad of ["", "12345", "1234567", "12ab56", "123-456", "12 345", "١٢٣٤٥٦"]) {
    const res = validatePairingCode(bad);
    assert.equal(res.valid, false, `expected invalid pairing code for ${JSON.stringify(bad)}`);
    assert.ok(res.error.length > 0);
  }
});

test("status and connection badge helpers map states cleanly", () => {
  assert.deepEqual(getDeviceStatusBadge("device"), { label: "Online", tone: "ok" });
  assert.deepEqual(getDeviceStatusBadge("unauthorized"), { label: "Unauthorized", tone: "warn" });
  assert.deepEqual(getDeviceStatusBadge("offline"), { label: "Offline", tone: "err" });
  assert.deepEqual(getDeviceStatusBadge("stopped"), { label: "Stopped", tone: "muted" });
  assert.deepEqual(getDeviceStatusBadge("recovery"), { label: "recovery", tone: "muted" });
  assert.deepEqual(getDeviceStatusBadge(""), { label: "Unknown", tone: "muted" });

  assert.deepEqual(getConnectionBadge("usb"), { label: "USB", tone: "accent" });
  assert.deepEqual(getConnectionBadge("wifi"), { label: "Wi-Fi", tone: "ok" });
  assert.deepEqual(getConnectionBadge("avd"), { label: "AVD", tone: "muted" });
});

test("getDeviceHint provides actionable guidance for unauthorized and offline states", () => {
  const unauth = getDeviceHint({ state: "unauthorized", connection: "usb" });
  assert.match(unauth, /USB Debugging/i);

  const offlineUsb = getDeviceHint({ state: "offline", connection: "usb" });
  assert.match(offlineUsb, /kabel|USB|ADB/i);

  const offlineWifi = getDeviceHint({ state: "offline", connection: "wifi" });
  assert.match(offlineWifi, /Wi-Fi/i);

  assert.equal(getDeviceHint({ state: "device", connection: "usb" }), "");
  assert.equal(getDeviceHint({ state: "stopped", connection: "avd" }), "");
});

test("partitionMobileDevices splits stopped AVDs from active/connected entries", () => {
  const devices = [
    {
      id: "usb-1",
      serial: "R5CT123",
      name: "Galaxy S23",
      connection: "usb",
      state: "device",
      running: true,
      isActive: true,
    },
    {
      id: "avd-running",
      serial: "emulator-5554",
      name: "Pixel 7",
      avdName: "Pixel_7",
      connection: "avd",
      state: "device",
      running: true,
      isActive: false,
    },
    {
      id: "avd-stopped",
      serial: "",
      name: "Pixel 8",
      avdName: "Pixel_8",
      connection: "avd",
      state: "stopped",
      running: false,
      isActive: false,
    },
    {
      id: "wifi-unauth",
      serial: "192.168.1.50:5555",
      name: "Pixel WiFi",
      connection: "wifi",
      state: "unauthorized",
      running: true,
      isActive: false,
    },
  ];

  const result = partitionMobileDevices(devices);
  assert.deepEqual(
    result.active.map((d) => d.id),
    ["usb-1", "avd-running", "wifi-unauth"]
  );
  assert.deepEqual(
    result.stoppedAvds.map((d) => d.id),
    ["avd-stopped"]
  );
});

test("formatDevicesSummary handles null, missing tools, empty, and mixed device lists", () => {
  assert.equal(formatDevicesSummary(null), "Memindai perangkat dan emulator...");

  assert.match(
    formatDevicesSummary({
      tools: {
        adbFound: false,
        adbPath: "",
        emulatorFound: false,
        emulatorPath: "",
        scrcpyFound: false,
        scrcpyPath: "",
        sdkPath: "",
      },
      activeTargetId: "",
      devices: [],
      scannedAt: "",
    }),
    /belum terdeteksi/i
  );

  assert.equal(
    formatDevicesSummary({
      tools: {
        adbFound: true,
        adbPath: "adb",
        emulatorFound: false,
        emulatorPath: "",
        scrcpyFound: false,
        scrcpyPath: "",
        sdkPath: "",
      },
      activeTargetId: "",
      devices: [],
      scannedAt: "2026-12-19T00:00:00Z",
    }),
    "Belum ada perangkat atau AVD yang terdeteksi."
  );

  assert.equal(
    formatDevicesSummary({
      tools: {
        adbFound: true,
        adbPath: "adb",
        emulatorFound: true,
        emulatorPath: "emulator",
        scrcpyFound: true,
        scrcpyPath: "scrcpy",
        sdkPath: "C:\\Android\\Sdk",
      },
      activeTargetId: "usb-1",
      devices: [
        {
          id: "usb-1",
          serial: "R5CT123",
          name: "Galaxy S23",
          connection: "usb",
          state: "device",
          running: true,
          isActive: true,
        },
        {
          id: "wifi-2",
          serial: "192.168.1.9:5555",
          name: "Phone 2",
          connection: "wifi",
          state: "unauthorized",
          running: true,
          isActive: false,
        },
        {
          id: "avd-1",
          serial: "",
          name: "Pixel 8",
          avdName: "Pixel_8",
          connection: "avd",
          state: "stopped",
          running: false,
          isActive: false,
        },
      ],
      scannedAt: "2026-12-19T00:00:00Z",
    }),
    "1 online · 1 perlu perhatian · 1 AVD berhenti · Target: Galaxy S23"
  );
});

test("parseBridgePortsInput accepts valid comma/whitespace non-privileged port lists up to 8 ports", () => {
  assert.deepEqual(parseBridgePortsInput("8000, 5173"), {
    valid: true,
    ports: [8000, 5173],
    error: "",
  });
  assert.deepEqual(parseBridgePortsInput("3000 5173 8000"), {
    valid: true,
    ports: [3000, 5173, 8000],
    error: "",
  });
  assert.deepEqual(parseBridgePortsInput("  1024, 2000,3000   4000,5000, 6000, 7000, 65535  "), {
    valid: true,
    ports: [1024, 2000, 3000, 4000, 5000, 6000, 7000, 65535],
    error: "",
  });
});

test("parseBridgePortsInput rejects empty, privileged (<1024), control chars, invalid tokens, duplicates, out-of-range, and >8 ports", () => {
  const invalidCases = [
    "",
    "   ",
    ", ,",
    "80",
    "80, 443",
    "1023",
    "8000\n5173",
    "8000\u00005173",
    "0",
    "65536",
    "abc",
    "-8000",
    "+8000",
    "08000",
    "8000.5",
    "8000:5173",
    "8000, 5173, 8000",
    "1024, 1025, 1026, 1027, 1028, 1029, 1030, 1031, 1032",
  ];
  for (const input of invalidCases) {
    const res = parseBridgePortsInput(input);
    assert.equal(res.valid, false, `expected invalid for ${JSON.stringify(input)}`);
    assert.deepEqual(res.ports, []);
    assert.ok(res.error.length > 0, `expected error for ${JSON.stringify(input)}`);
  }
  const privRes = parseBridgePortsInput("80, 443");
  assert.match(privRes.error, /1024/);
  assert.match(privRes.error, /sslip\.io/i);
});

test("resolveActiveTargetSerial and formatRunOnDeviceLabel resolve active online device cleanly", () => {
  const baseTools = {
    adbFound: true,
    adbPath: "adb",
    emulatorFound: true,
    emulatorPath: "emulator",
    scrcpyFound: true,
    scrcpyPath: "scrcpy",
    sdkPath: "C:\\Android\\Sdk",
  };

  assert.equal(resolveActiveOnlineTarget(null), null);
  assert.equal(resolveActiveTargetSerial(null), "");
  assert.equal(formatRunOnDeviceLabel(null, false), "Run on Device");
  assert.equal(formatRunOnDeviceLabel(null, true), "Running...");

  const onlineState = {
    tools: baseTools,
    activeTargetId: "usb-1",
    devices: [
      {
        id: "usb-1",
        serial: "R5CT123",
        name: "Galaxy S23",
        connection: "usb",
        state: "device",
        running: true,
        isActive: true,
      },
    ],
    scannedAt: "2026-12-19T00:00:00Z",
  };
  assert.equal(resolveActiveOnlineTarget(onlineState)?.id, "usb-1");
  assert.equal(resolveActiveTargetSerial(onlineState), "R5CT123");
  assert.equal(formatRunOnDeviceLabel(onlineState, false), "Run on Galaxy S23");
  assert.equal(formatRunOnDeviceLabel(onlineState, true), "Running...");

  const serialOnlyState = {
    ...onlineState,
    devices: [
      {
        id: "wifi-1",
        serial: "192.168.1.50:5555",
        name: "",
        connection: "wifi",
        state: "device",
        running: true,
        isActive: true,
      },
    ],
  };
  assert.equal(resolveActiveOnlineTarget(serialOnlyState)?.id, "wifi-1");
  assert.equal(resolveActiveTargetSerial(serialOnlyState), "192.168.1.50:5555");
  assert.equal(formatRunOnDeviceLabel(serialOnlyState, false), "Run on 192.168.1.50:5555");

  const offlineState = {
    ...onlineState,
    devices: [
      {
        id: "usb-1",
        serial: "R5CT123",
        name: "Galaxy S23",
        connection: "usb",
        state: "offline",
        running: true,
        isActive: true,
      },
    ],
  };
  assert.equal(resolveActiveOnlineTarget(offlineState), null);
  assert.equal(resolveActiveTargetSerial(offlineState), "");
  assert.equal(formatRunOnDeviceLabel(offlineState, false), "Run on Device");

  const noSerialState = {
    ...onlineState,
    devices: [
      {
        id: "avd-1",
        serial: "",
        name: "Pixel 8",
        connection: "avd",
        state: "device",
        running: true,
        isActive: true,
      },
    ],
  };
  assert.equal(resolveActiveOnlineTarget(noSerialState), null);
  assert.equal(resolveActiveTargetSerial(noSerialState), "");
  assert.equal(formatRunOnDeviceLabel(noSerialState, false), "Run on Device");
});

test("formatMobileProjectTypeLabel formats android-gradle, flutter, and unknown types", () => {
  assert.equal(formatMobileProjectTypeLabel("android-gradle"), "Android Gradle");
  assert.equal(formatMobileProjectTypeLabel("flutter"), "Flutter");
  assert.equal(formatMobileProjectTypeLabel(undefined), "");
});
