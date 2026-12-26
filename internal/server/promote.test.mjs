import assert from "node:assert/strict";
import test from "node:test";

// promote.js imports modules that ask this about the screen.
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { offers } = await import("./web/promote.js");

const at = i => String.fromCharCode(97 + i).repeat(40);
const fix = more => ({ sha: "f".repeat(40), title: "Stop login from looping", skipped: ["soak"], live: false, ...more });

// report has production two commits behind staging, which is one behind the branch.
function report(environment, more) {
  return { branch: "origin/main", commits: [0, 1, 2, 3].map(i => ({ sha: at(i), title: `Change ${i}` })), stages: [
    { name: "fast", behind: 0, state: "passed" },
    { name: "staging", behind: 1, state: "checking", environment: { running: at(1), behind: 1, after: "fast" } },
    { name: "production", behind: 3, state: "passed", environment: { running: at(3), behind: 3, after: "staging", deploys: true, promotions: [], ready: at(1), newer: 2, ...environment } }], ...more };
}

test("the branch and a hotfix can both be promoted, each by its own commit", () => {
  const [o, ...rest] = offers(report({ hotfix: { fixes: [fix({ in: at(0) })] } }));
  assert.equal(rest.length, 0);
  assert.deepEqual(o.from.map(f => [f.name, f.commit]), [["hotfix", "f".repeat(40)], ["main", at(1)]]);
  assert.match(o.from[0].note, /skipped soak$/);
  assert.match(o.from[1].note, /and 1 earlier commit · passed staging$/);
  assert.match(o.rest, /1 commit waits for staging/);
});

test("the branch says that it has the hotfix, if that landed there before", () => {
  const passed = [{ name: "soak", state: "passed" }];
  const [o] = offers(report({ hotfix: { fixes: [fix({ in: at(2), checks: passed })] } }));
  assert.match(o.from[0].note, /skipped soak, which passed since/);
  assert.match(o.from[1].note, /has the hotfix too/);
});

test("a version at the tip can be up to date while it waits to land work", () => {
  const atTip = { ready: "", newer: 0, running: at(0), behind: 0 };
  const data = report(atTip);
  assert.equal(offers(data)[0].current, true);
  data.stages.at(-1).state = "waiting";
  assert.equal(offers(data)[0].current, true);
  data.stages.at(-1).state = "failed";
  assert.equal(offers(data)[0].current, false);
  assert.equal(offers(report({ ...atTip, hotfix: { fixes: [fix()] } }))[0].current, false);
  assert.equal(offers(report({ ...atTip, strays: [{ service: "shop" }] }))[0].current, false);
  assert.equal(offers(report({ ...atTip, running: at(3) }))[0].current, false);
  assert.equal(offers(report(atTip, { asked: [{ stage: "production", commit: at(1) }] }))[0].current, false);
});

test("nothing can be promoted during a deployment, or if nothing is ready, and it says so", () => {
  const [busy] = offers(report({ promotions: [{ commit: at(1), state: "deploying", time: new Date().toISOString() }] }));
  assert.deepEqual(busy.from, []);
  assert.match(busy.news, /Deploying bbbbbbbb/);
  const [none] = offers(report({ ready: "", newer: 0 }));
  assert.deepEqual(none.from, []);
  assert.match(none.rest, /^Nothing to promote yet: /);
});

test("the branch isn't offered while it lacks a hotfix that is live, and it says what to wait for", () => {
  const live = { running: "f".repeat(40), hotfix: { base: at(3), fixes: [fix({ live: true, in: at(0) })] } };
  const [lacks] = offers(report(live));
  assert.deepEqual(lacks.from, []);
  assert.match(lacks.rest, /^Nothing to promote yet: b{8} passed staging, but it doesn’t have the hotfix “Stop login from looping” that production runs\. .* Wait for a{8}, which has it and still has to pass staging\.$/);
  live.hotfix.fixes[0].in = undefined;
  assert.match(offers(report(live))[0].rest, /Wait until the hotfix is in main and has passed staging/);
  for (const place of [1, 2]) {
    live.hotfix.fixes[0].in = at(place);
    assert.deepEqual(offers(report(live))[0].from.map(f => f.name), ["main"]);
  }
  const [refused] = offers(report({ refused: "it isn’t proven" }));
  assert.deepEqual(refused.from, []);
  assert.match(refused.rest, /^Nothing to promote yet: b{8} passed staging, but it isn’t proven\.$/);
  live.hotfix.fixes[0].in = "9".repeat(40); // too long ago to be in the report
  assert.deepEqual(offers(report(live))[0].from.map(f => f.name), ["main"]);
});

test("a hotfix that is being checked would start over, and the offer says so", () => {
  const checked = state => offers(report({ hotfix: { fixes: [], requests: [{ title: "Mend it", state }] } }))[0];
  assert.match(checked("checking").caution, /“Mend it” is being checked on top of what production runs now/);
  assert.deepEqual(checked("checking").from.map(f => f.name), ["main"]);
  assert.equal(checked("returned").caution, "");
});

test("checks that the rules let run later aren't called skipped", () => {
  const later = more => offers(report({ hotfix: { fixes: [fix({ skipped: undefined, later: ["soak"], ...more })] } }))[0].from[0].note;
  assert.match(later(), /landed before soak$/);
  assert.match(later({ checks: [{ name: "soak", state: "passed" }] }), /landed before soak, which passed since/);
});
