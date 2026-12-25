import assert from "node:assert/strict";
import test from "node:test";
const { checkOf, joined, plain, tapeOf } = await import("./web/output.js");

test("output goes on, or starts over if something is missing", () => {
  assert.equal(joined("one\n", 4, { from: 4, to: 8, text: "two\n" }), "one\ntwo\n");
  assert.equal(joined("one\n", 4, { from: 9, to: 12, text: "end" }), "end");
  const long = joined("first\n", 6, { from: 6, to: 0, text: "x".repeat(99).concat("\n").repeat(700) });
  assert.ok(long.length <= 64 << 10 && long.startsWith("xxx") && long.length % 100 === 0);
});

test("output is shown without colors and what was written over", () => {
  assert.equal(plain("\x1b[32mok\x1b[0m\r\n10%\r50%\r100%\ndone"), "ok\n100%\ndone");
  assert.equal(plain("10%\r"), "10%\r");
});

test("a check is found by its output", () => {
  const data = { stages: [{ name: "fast", checks: [{ name: "vet", state: "passed" }, { name: "test", state: "running", started: "then", tape: "a" }] }],
    queue: { worker: { checks: [], pool: { workers: [{ name: "w", jobs: [{ check: "test", kind: "fast", since: "then", tape: "a" }, { check: "soak", kind: "soak", since: "now", tape: "b" }] }] } } } };
  assert.deepEqual(checkOf(data, "a"), { name: "test", state: "running", started: "then", seconds: undefined, for: "fast", on: "w", commit: undefined });
  assert.equal(checkOf(data, "b").name, "soak");
  assert.equal(checkOf(data, "c"), null);
  assert.equal(checkOf({ stages: [] }, "c"), null);
  assert.equal(tapeOf("output a"), "a");
  assert.equal(tapeOf("events"), "");
});
