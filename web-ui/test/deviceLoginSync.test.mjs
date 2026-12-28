import assert from "node:assert/strict";
import test from "node:test";
import { shouldApplyDeviceMessage } from "../src/shared/utils/deviceLoginSync.mjs";

const poll = { run: 1, deviceCode: "old-code", startedAt: 1000 };
const base = (over = {}) => ({
  type: "success", provider: "freepi",
  deviceCode: "new-code", sentAt: 1200, ...over,
});

test("another tab's success retires a stale device-code poll", () => {
  assert.equal(shouldApplyDeviceMessage(base(), "freepi", poll), true);
});

test("another tab starting a login also retires a stale poll", () => {
  assert.equal(shouldApplyDeviceMessage(base({ type: "start" }), "freepi", poll), true);
});

test("a notice for another provider is ignored", () => {
  assert.equal(shouldApplyDeviceMessage(base({ provider: "github" }), "freepi", poll), false);
});

test("a notice older than this tab's poll is ignored", () => {
  assert.equal(shouldApplyDeviceMessage(base({ sentAt: 900 }), "freepi", poll), false);
});

test("a notice is ignored when no device poll is active", () => {
  assert.equal(shouldApplyDeviceMessage(base(), "freepi", { ...poll, deviceCode: null }), false);
});

test("unknown notice types are ignored", () => {
  assert.equal(shouldApplyDeviceMessage(base({ type: "ping" }), "freepi", poll), false);
});
