import assert from "node:assert/strict";
import test from "node:test";
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { isSlow, namesOf, usualOf } = await import("./web/workers.js");

const ago = seconds => new Date(Date.now() - seconds * 1000).toISOString();
const runs = (name, ...seconds) => ({ name, timings: seconds.map(s => ({ checks: [{ name: "test", state: "passed", seconds: s }, { name: "lint", state: "failed", seconds: 1 }] })) });
const data = { stages: [runs("fast", 100, 120, 110), runs("soak", 900)] };
data.stages[0].timings.push(...[5, 5, 5, 5].map(s => ({ by: "commit", checks: [{ name: "test", state: "passed", seconds: s }] })));
const job = (check, kind, seconds) => ({ check, kind, since: ago(seconds) });

test("what is usual comes from runs of the same kind on workers that passed", () => {
  assert.equal(usualOf(data, job("test", "fast", 0)), 110);
  assert.equal(usualOf(data, job("test", "soak", 0)), 900);
  assert.equal(usualOf(data, job("lint", "fast", 0)), 0);
});

test("a job is slow far past its usual time, and never if that isn't known", () => {
  assert.equal(isSlow(data, job("test", "fast", 190)), false);
  assert.equal(isSlow(data, job("test", "fast", 230)), true);
  assert.equal(isSlow(data, job("lint", "fast", 9000)), false);
});

test("workers go by the end of their name only if that tells them apart", () => {
  const called = (...names) => [...namesOf(names.map(name => ({ name }))).values()];
  assert.deepEqual(called("rep-1-aaa", "rep-1-bbb"), ["aaa", "bbb"]);
  assert.deepEqual(called("a-1", "b-1"), ["a-1", "b-1"]);
  assert.deepEqual(called("rep-1-aaa"), ["rep-1-aaa"]);
});
