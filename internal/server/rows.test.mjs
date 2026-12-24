import assert from "node:assert/strict";
import test from "node:test";

// rows.js imports modules that ask this about the screen.
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { rows } = await import("./web/rows.js");

const stage = (name, behind, environment) => ({ name, behind, environment, state: "passed", tagged: `c${behind}`, target: `c${behind}`, checks: [{ name, state: "passed" }] });
const history = (n, more = {}) => Array.from({ length: n }, (_, i) => ({ sha: `c${i}`, title: `Change ${i}`, author: "ann", time: new Date().toISOString(), ...more[i] }));
const at = (all, sha) => all.find(r => r.commits?.some(c => c.sha === sha));

test("stages share the line of the commit that they are at, the last one first", () => {
  const all = rows({ branch: "origin/main", commits: history(3), stages: [stage("fast", 0), stage("soak", 0), stage("live", 2, { running: "c2", behind: 2 })] });
  assert.deepEqual(all.map(r => r.title), [undefined, "Change 0", "Change 1", "Change 2"]);
  assert.deepEqual(at(all, "c0").stages.map(s => s.name), ["soak", "fast"]);
  assert.deepEqual(at(all, "c2").stages.map(s => s.name), ["live"]);
});

test("a stage that is further back than the page goes has a line of its own", () => {
  const all = rows({ branch: "origin/main", commits: history(3), stages: [stage("fast", 0), stage("live", 9, { running: "c9", behind: 9 })] });
  assert.equal(all.at(-1).lane, undefined);
  assert.match(all.at(-1).stages[0].text, /9 commits back/);
});

test("a stage splits work that landed together and commits that fold up", () => {
  const together = Object.fromEntries(Array.from({ length: 6 }, (_, i) => [i, { together: 6 }]));
  let all = rows({ branch: "origin/main", commits: history(8, together), stages: [stage("fast", 0), stage("soak", 5)] });
  assert.equal(all[1].title, "5 landed together");
  assert.deepEqual(all[2].stages.map(s => s.name), ["soak"]);
  all = rows({ branch: "origin/main", commits: history(40), stages: [stage("fast", 0), stage("soak", 25)] });
  assert.deepEqual(all.filter(r => r.count).map(r => r.title), ["13 more commits", "15 more commits"]);
  assert.deepEqual(at(all, "c25").stages.map(s => s.name), ["soak"]);
});

test("a hotfix has a line of its own above what it is on top of, with the stage that runs it", () => {
  const hotfix = { base: "c2", requests: [], fixes: [{ sha: "f1", title: "Fix", live: true, in: "c1", how: "merged" }] };
  const all = rows({ branch: "origin/main", commits: history(4), stages: [stage("fast", 0), stage("live", 2, { running: "f1", behind: 2, hotfix })] });
  assert.deepEqual(all.slice(1).map(r => r.title), ["Change 0", "Change 1", "Fix", "Change 2", "Change 3"]);
  assert.deepEqual(all[3].stages.map(s => s.name), ["live"]);
  assert.deepEqual(at(all, "c1").meta, ["has the hotfix"]);
  assert.equal(at(all, "c2").stages, undefined);
});
