import assert from "node:assert/strict";
import { test } from "node:test";
import { isOutsideDialog } from "../src/lib/dialogHelpers.ts";

const rectDialog = {
  getBoundingClientRect: () => ({
    left: 100,
    right: 500,
    top: 80,
    bottom: 420,
  }),
};

test("isOutsideDialog returns false inside and on exact edges", () => {
  assert.equal(isOutsideDialog({ clientX: 300, clientY: 200 }, rectDialog), false);
  assert.equal(isOutsideDialog({ clientX: 100, clientY: 80 }, rectDialog), false);
  assert.equal(isOutsideDialog({ clientX: 500, clientY: 420 }, rectDialog), false);
});

test("isOutsideDialog returns true outside every edge", () => {
  assert.equal(isOutsideDialog({ clientX: 99, clientY: 200 }, rectDialog), true);
  assert.equal(isOutsideDialog({ clientX: 501, clientY: 200 }, rectDialog), true);
  assert.equal(isOutsideDialog({ clientX: 300, clientY: 79 }, rectDialog), true);
  assert.equal(isOutsideDialog({ clientX: 300, clientY: 421 }, rectDialog), true);
});
