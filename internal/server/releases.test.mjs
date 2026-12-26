import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { dayOf, gave, stageOf, sums } = await import("./web/releases.js");

const release = more => ({ state: "done", changes: [], removed: [], ...more });

test("a release says what became of it and how much it changed", () => {
  for (const [r, want] of [
    [release({ runs: true, changes: [{}, {}] }), "runs now · 2 changes"],
    [release({ hotfix: true, changes: [{}] }), "hotfix · 1 change"],
    [release({ removed: [{}, {}] }), "went back · took away 2 changes"],
    [release(), "nothing new"],
    [release({ state: "failed", changes: [{}] }), "failed · 1 change"],
    [release({ unknown: "it wasn't known what ran there before" }), ""],
  ]) assert.equal(sums(r), want);
});

test("releases are under the day that they ended on, wherever midnight is", () => {
  const now = new Date(2026, 0, 1, 0, 30);
  assert.equal(dayOf(new Date(2026, 0, 1, 0, 5), now), "Today");
  assert.equal(dayOf(new Date(2025, 11, 31, 23, 55), now), "Yesterday");
  assert.match(dayOf(new Date(2025, 11, 30, 12), now), /2025/);
});

test("only a stage with an environment has releases", () => {
  const data = { stages: [{ name: "fast" }, { name: "production", environment: {} }] };
  assert.equal(stageOf(data, "releases production"), "production");
  assert.equal(stageOf(data, "releases fast"), "");
  assert.equal(stageOf(data, "releases gone"), "");
  assert.equal(stageOf(data, "stage production"), "");
});

test("a release says which package it had", () => {
  assert.equal(gave({}), "");
  assert.equal(gave({ rollout: { given: { release_url: "https://x", package_version: "1.4", package_digest: `sha256:${"ab".repeat(32)}` } } }), "package digest abababab, package version 1.4");
});
