import assert from "node:assert/strict";
import test from "node:test";
import {
  getProtectedBadgeTitle,
  isProcessTerminable,
  portConflictKey,
} from "../src/lib/portConflictHelpers.ts";

test("portConflictKey formats deterministic port:pid keys", () => {
  assert.equal(portConflictKey(80, 5120), "80:5120");
  assert.equal(portConflictKey(3306, 0), "3306:0");
});

test("isProcessTerminable rejects protected/invalid PIDs and allows external killable PIDs", () => {
  assert.equal(isProcessTerminable(null), false);
  assert.equal(isProcessTerminable(undefined), false);
  assert.equal(isProcessTerminable({ pid: 0, canTerminate: true }), false);
  assert.equal(isProcessTerminable({ pid: 4, canTerminate: true }), false);
  assert.equal(isProcessTerminable({ pid: 1480, canTerminate: false }), false);
  assert.equal(isProcessTerminable({ pid: 5510, canTerminate: true }), true);
});

test("getProtectedBadgeTitle returns specific blocked reason when provided", () => {
  assert.equal(
    getProtectedBadgeTitle("Proses sistem terlindungi"),
    "Proses sistem terlindungi — tidak dapat dihentikan dari HavenAMP."
  );
  assert.equal(
    getProtectedBadgeTitle(""),
    "Proses sistem terlindungi — tidak dapat dihentikan dari HavenAMP."
  );
});
