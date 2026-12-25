import assert from "node:assert/strict";
import test from "node:test";
const { aside, headlineOf, noteOf, outcomeOf, runOf } = await import("./web/runs.js");

// Three pieces of work fail together. The first of them lands by itself, one is broken, and
// the last is tried again later, with nothing to say that it was split off.
let n = 0;
const event = (kind, run, more) => ({ n: ++n, time: new Date(1e12 + n * 1000).toISOString(), kind, run, ...more });
const all = [
  event("work-handed-over", undefined, { branch: "a", title: "A", by: "Ann" }),
  ...["a", "b", "c"].map(branch => event("work-checking", "1", { branch, title: branch.toUpperCase(), base: "base", among: 3 })),
  event("check-skipped", "1", { check: "vet", branch: "a", evidence: "0123456789" }),
  event("check-started", "1", { check: "test", branch: "a" }),
  event("check-started", "1", { check: "slow", branch: "a" }),
  event("check-failed", "1", { check: "test", branch: "a", seconds: 3 }),
  event("run-ended", "1", { branch: "a", state: "split", checks: ["test"], why: "test failed" }),
  event("work-checking", "2", { branch: "a", title: "A", from: "1", base: "base" }),
  event("check-failed", "2", { check: "test", branch: "a", seconds: 3 }),
  event("check-started", "2", { check: "test", branch: "a" }),
  event("check-passed", "2", { check: "test", branch: "a", seconds: 2 }),
  event("check-skipped", undefined, { check: "test", commit: "aa", evidence: "aa" }),
  event("work-landed", "2", { branch: "a", title: "A", commit: "aa" }),
  event("work-checking", "3", { branch: "b", title: "B", from: "1", base: "aa" }),
  event("work-returned", "3", { branch: "b", title: "B", why: "test failed" }),
  event("run-ended", "3", { branch: "b", title: "B", state: "failed", checks: ["test"] }),
  event("work-checking", "4", { branch: "c", title: "C", base: "aa" }),
].reverse();
const of = id => runOf(id, all.filter(e => e.run === id || id === "2" && e.commit === "aa" || id === "1" && !e.run && e.branch), all);

test("a run that failed says what was in it, what failed and where its work went", () => {
  const run = of("1");
  assert.equal(headlineOf(run), "3 together failed test, so trib tried fewer");
  assert.deepEqual(run.work.map(w => w.title), ["A", "B", "C"]);
  assert.deepEqual(run.work.map(w => outcomeOf(w, run)), ["tried again", "tried again", "tried again"]);
  assert.deepEqual(run.into, ["2", "3", "4"]);
  assert.equal(run.base, "base");
  assert.deepEqual(run.checks.map(c => `${c.name} ${noteOf(c)}`), ["vet skipped, evidence in 01234567", "test failed in 3.0s", "slow not finished"]);
});

test("a run that landed keeps how its checks went, whatever the stage says after that", () => {
  const run = of("2");
  assert.equal(headlineOf(run), "Landed A");
  assert.equal(run.from, "1");
  assert.deepEqual(run.checks.map(noteOf), ["failed, then passed in 2.0s"]);
});

test("a check that passed on the same files before didn't run again", () => {
  const steps = [
    event("work-checking", "5", { branch: "d", title: "D" }),
    event("check-skipped", "5", { check: "vet", branch: "d" }),
    event("check-started", "5", { check: "test", branch: "d" }),
    event("check-skipped", "5", { check: "test", branch: "d" }),
  ].reverse();
  assert.deepEqual(runOf("5", steps).checks.map(c => `${c.name} ${c.state}, ${noteOf(c)}`), ["vet passed, had passed already", "test passed, had passed already"]);
});

test("a run that is under way or handed work back says so", () => {
  assert.equal(headlineOf(of("4")), "Checking C");
  assert.equal(headlineOf(of("3")), "B: test failed");
  assert.equal(outcomeOf(of("3").work[0], of("3")), "handed back");
});

test("what happened to work is said apart from its title and branch", () => {
  const title = "Round totals", branch = "cart/total";
  assert.equal(aside("landed: Round totals (cart/total) as 00010001, after 2m", title, branch), "landed as 00010001, after 2m");
  assert.equal(aside("handed back: Round totals (cart/total): test failed", title, branch), "handed back: test failed");
  assert.equal(aside("started: Round totals (cart/total)", title, branch), "started");
  assert.equal(aside("Round totals passed, to land next", title), "passed, to land next");
  assert.equal(aside("soak: 00010001 passed", title, branch), "");
});
