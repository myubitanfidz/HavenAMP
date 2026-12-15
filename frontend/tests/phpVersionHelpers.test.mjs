import assert from "node:assert/strict";
import test from "node:test";
import {
  PHP_VERSION_GLOBAL,
  formatFastCGIEndpoint,
  formatPHPVersionLabel,
  normalizeDomainPHPSelection,
  resolveDomainPHPStatus,
  resolveExtensionTargetVersion,
  shouldShowExtensionVersionSelector,
} from "../src/lib/phpVersionHelpers.ts";

const sampleOverview = {
  globalVersionId: "php-8.2.20",
  globalPort: 9082,
  phpRunning: true,
  versions: [
    {
      id: "php-8.3.11",
      version: "8.3.11",
      label: "PHP 8.3.11",
      dir: "C:\\HavenAMP\\runtime\\php-8.3.11",
      phpExePath: "C:\\HavenAMP\\runtime\\php-8.3.11\\php.exe",
      cgiExePath: "C:\\HavenAMP\\runtime\\php-8.3.11\\php-cgi.exe",
      iniPath: "C:\\HavenAMP\\runtime\\php-8.3.11\\php.ini",
      extDir: "C:\\HavenAMP\\runtime\\php-8.3.11\\ext",
      port: 9083,
      isGlobal: false,
      running: false,
      legacy: false,
    },
    {
      id: "php-8.2.20",
      version: "8.2.20",
      label: "PHP 8.2.20",
      dir: "C:\\HavenAMP\\runtime\\php-8.2.20",
      phpExePath: "C:\\HavenAMP\\runtime\\php-8.2.20\\php.exe",
      cgiExePath: "C:\\HavenAMP\\runtime\\php-8.2.20\\php-cgi.exe",
      iniPath: "C:\\HavenAMP\\runtime\\php-8.2.20\\php.ini",
      extDir: "C:\\HavenAMP\\runtime\\php-8.2.20\\ext",
      port: 9082,
      isGlobal: true,
      running: true,
      legacy: false,
    },
    {
      id: "php-8.1.29",
      version: "8.1.29",
      label: "PHP 8.1.29",
      dir: "C:\\HavenAMP\\runtime\\php-8.1.29",
      phpExePath: "C:\\HavenAMP\\runtime\\php-8.1.29\\php.exe",
      cgiExePath: "C:\\HavenAMP\\runtime\\php-8.1.29\\php-cgi.exe",
      iniPath: "C:\\HavenAMP\\runtime\\php-8.1.29\\php.ini",
      extDir: "C:\\HavenAMP\\runtime\\php-8.1.29\\ext",
      port: 9081,
      isGlobal: false,
      running: true,
      legacy: false,
    },
  ],
};

test("formatPHPVersionLabel and formatFastCGIEndpoint format fallbacks safely", () => {
  assert.equal(
    formatPHPVersionLabel({ id: "php-8.2.20", version: "8.2.20", label: "PHP 8.2.20", legacy: false }),
    "PHP 8.2.20"
  );
  assert.equal(
    formatPHPVersionLabel({ id: "default", version: "", label: "", legacy: true }),
    "PHP Default"
  );
  assert.equal(
    formatPHPVersionLabel({ id: "php-8.4", version: "8.4.1", label: "", legacy: false }),
    "PHP 8.4.1"
  );
  assert.equal(formatFastCGIEndpoint(9082), "127.0.0.1:9082");
  assert.equal(formatFastCGIEndpoint(0), "-");
  assert.equal(normalizeDomainPHPSelection(undefined), PHP_VERSION_GLOBAL);
  assert.equal(normalizeDomainPHPSelection(" GLOBAL "), PHP_VERSION_GLOBAL);
  assert.equal(normalizeDomainPHPSelection(" php-8.1.29 "), "php-8.1.29");
});

test("resolveDomainPHPStatus resolves global inheritance, explicit override, and missing override", () => {
  const inherited = resolveDomainPHPStatus("", sampleOverview);
  assert.deepEqual(inherited, {
    selection: "global",
    mode: "global",
    effectiveId: "php-8.2.20",
    effectiveLabel: "PHP 8.2.20",
    port: 9082,
    endpoint: "127.0.0.1:9082",
    running: true,
    missingOverride: false,
  });

  const explicitGlobal = resolveDomainPHPStatus("global", sampleOverview);
  assert.equal(explicitGlobal.mode, "global");
  assert.equal(explicitGlobal.endpoint, "127.0.0.1:9082");

  const override81 = resolveDomainPHPStatus("php-8.1.29", sampleOverview);
  assert.deepEqual(override81, {
    selection: "php-8.1.29",
    mode: "override",
    effectiveId: "php-8.1.29",
    effectiveLabel: "PHP 8.1.29",
    port: 9081,
    endpoint: "127.0.0.1:9081",
    running: true,
    missingOverride: false,
  });

  const stopped83 = resolveDomainPHPStatus("php-8.3.11", sampleOverview);
  assert.equal(stopped83.running, false);
  assert.equal(stopped83.port, 9083);

  const missing = resolveDomainPHPStatus("php-7.4.33", sampleOverview);
  assert.equal(missing.missingOverride, true);
  assert.equal(missing.endpoint, "-");
});

test("extension selector visibility and target version resolution follow active global default", () => {
  assert.equal(shouldShowExtensionVersionSelector(sampleOverview.versions), true);
  assert.equal(shouldShowExtensionVersionSelector(sampleOverview.versions.slice(0, 1)), false);
  assert.equal(shouldShowExtensionVersionSelector([]), false);

  assert.equal(resolveExtensionTargetVersion("", sampleOverview), "php-8.2.20");
  assert.equal(resolveExtensionTargetVersion("php-8.1.29", sampleOverview), "php-8.1.29");
  assert.equal(resolveExtensionTargetVersion("php-removed", sampleOverview), "php-8.2.20");
});
