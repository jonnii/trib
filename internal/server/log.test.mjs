import assert from "node:assert/strict";
import test from "node:test";

// log.js imports modules that ask this about the screen.
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { foldLabels, logOf } = await import("./web/log.js");

const stage = (name, behind, environment) => ({ name, behind, environment: environment && { running: `c${behind}`, behind, ...environment }, state: "passed", tagged: `c${behind}`, target: `c${behind}`, checks: [{ name, state: "passed" }] });
const report = (n, ...stages) => ({ branch: "origin/main", stages, commits: Array.from({ length: n }, (_, i) => ({ sha: `c${i}`, title: `Change ${i}`, author: i % 2 ? "ann" : "bo", time: new Date().toISOString() })) });
const said = lines => lines.filter(l => l.say).map(l => [l.labels.map(o => o.name).join(" "), l.say]);

test("each stage says how far it is ahead of the next environment", () => {
  const lines = logOf(report(8, stage("fast", 0), stage("soak", 1), stage("staging", 2, {}), stage("live", 5, {})));
  assert.deepEqual(said(lines), [["main", "2 ahead of staging"], ["soak", "has passed from here down"], ["staging", "3 ahead of live"], ["live", "runs this and all below"]]);
});

test("a commit that changes nothing for an environment isn't ahead of it", () => {
  const live = same => said(logOf(report(8, stage("fast", 0), stage("live", 3, { same })))).map(([, say]) => say);
  assert.deepEqual(live("c0"), ["nothing new for live", "runs this and all below"]);
  assert.deepEqual(live("c2"), ["2 ahead of live", "runs this and all below"]);
});

test("environments that are together, and none at all", () => {
  assert.deepEqual(said(logOf(report(3, stage("fast", 0), stage("staging", 0, {}), stage("live", 0, {})))), [["main staging live", "runs this and all below"]]);
  assert.deepEqual(said(logOf(report(3, stage("fast", 0)))), []);
});

test("a hotfix is shown beside the branch, and the commit that brought it says so", () => {
  const hotfix = { base: "c3", requests: [], fixes: [{ sha: "f1", title: "Fix", live: true, in: "c1", how: "merged" }] };
  const lines = logOf(report(5, stage("fast", 0), stage("live", 3, { running: "f1", hotfix })));
  assert.deepEqual(said(lines), [["main", "3 ahead of live"], ["live hotfix", "runs this"]]);
  assert.deepEqual(lines.filter(l => l.brought).map(l => l.title), ["Change 1"]);
});

test("the work of one person stands out, whoever wrote it for them", () => {
  const data = report(12, stage("fast", 0), stage("soak", 11));
  data.commits[0].person = "ann";
  const lines = logOf(data, "ann");
  assert.deepEqual(lines.filter(l => l.mine).map(l => l.title), ["Change 0", "Change 1", "Change 11"]);
  assert.equal(lines.find(l => l.more).title, "8 more commits, 4 by ann");
});

test("labels without room fold, but never what people look for", () => {
  const wide = () => 20, names = (room, chosen, change = {}) => {
    const [line] = logOf(report(3, stage("fast", 0), stage("soak", 0), ...["dev", "qa", "canary", "live"].map(name => ({ ...stage(name, 0, {}), ...change[name] }))));
    return foldLabels(line.labels, wide, room, chosen).map(l => l.name);
  };
  assert.deepEqual(names(200), []);
  assert.deepEqual(names(140), []);
  assert.deepEqual(names(120), ["soak", "canary"]);
  assert.deepEqual(names(1), ["soak", "dev", "qa", "canary"]);
  assert.deepEqual(names(1, "stage qa"), ["soak", "dev", "canary"]);
  assert.deepEqual(names(1, "", { dev: { state: "failed" } }), ["soak", "qa", "canary"]);
});
