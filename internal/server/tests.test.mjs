import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { lastTime } = await import("./web/tests.js");

test("the last failure says when it was, where and for what", () => {
  const time = new Date(2026, 0, 5, 9, 30);
  assert.match(lastTime({ time, on: "linux/arm64", title: "Round totals" }), /^Last on .*5.* on linux\/arm64, for “Round totals”\.$/);
  assert.match(lastTime({ time, commit: "0123456789".repeat(4) }), /, for 01234567\.$/);
  assert.match(lastTime({ time: new Date() }), /^Last at .*:.*\.$/);
});
