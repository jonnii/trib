import assert from "node:assert/strict";
import test from "node:test";

const { hours, landings, laterRuns, median, runs, saved, ticks, unproven } = await import("./web/history.js");
const at = (hour, minute = 0) => new Date(2026, 11, 25, hour, minute).toISOString();
const landing = (time, seconds, more) => ({ time, seconds, title: "Work", ...more });

test("the median is the middle, or between the two there", () => {
  assert.deepEqual([[], [3], [5, 1, 3], [4, 1, 2, 9]].map(median), [null, 3, 3, 3]);
});

test("an axis goes past the most in a few steps that people know", () => {
  assert.deepEqual(ticks(74 * 60), [1200, 2400, 3600, 4800]);
  assert.deepEqual(ticks(3), [1, 2, 3]);
  assert.ok(ticks(40 * 86400).length <= 4);
});

test("landings have a usual time for each day, and a line that breaks where nothing landed", () => {
  const c = landings([landing(new Date(2026, 11, 24, 23).toISOString(), 10), landing(at(1), 20), landing(at(2), 40), landing(at(4), 60), landing(at(13), 90)], +new Date(at(14)));
  assert.deepEqual(c.days.map(d => [d.usual, d.landed]), [[10, 1], [50, 4]]);
  assert.equal(c.lines.flat().reduce((n, u) => Math.max(n, u.seconds), 0), 90);
  assert.ok(c.lines.length >= 2);
  assert.equal(c.slowest.seconds, 90);
  assert.equal(landings([], 0), null);
});

test("an hour has what its landings took on average, and says if hours are missing before it", () => {
  const phases = (line, checks) => ({ phases: { approval: 0, queue: line, again: 0, checks } });
  const c = hours([landing(at(9, 5), 0, phases(10, 20)), landing(at(9, 50), 0, phases(30, 20)), landing(at(12), 0, phases(0, 5)), landing(at(12), 7)]);
  assert.deepEqual(c.hours.map(h => [h.queue, h.checks, h.total, h.apart]), [[20, 20, 40, false], [0, 5, 5, true]]);
  assert.equal(c.whole.checks, 15);
  assert.equal(hours([landing(at(9), 5)]), null);
});

test("checks come slowest first, and a run that took far longer stands out", () => {
  const all = [10, 11, 9, 10, 30].map((test, i) => landing(at(9, i), 0, { ran: { vet: 2, test } }));
  const [first, second] = runs(all, ["vet", "test", "gone"]);
  assert.deepEqual([first.name, first.usual, first.slowest, first.runs.map(r => r.odd)], ["test", 10, 30, [false, false, false, false, true]]);
  assert.equal(second.name, "vet");
});

test("what a run didn’t have to check counts as long as that usually takes", () => {
  const c = saved([landing(at(8), 0, { run: "before" }), landing(at(9), 0, { run: "a" }), landing(at(9), 0, { run: "a", ran: { test: 100 } }), landing(at(10), 0, { run: "b" }), landing(at(11), 0, { run: "c", ran: { test: 60 } }), landing(at(11), 0)], ["test", "new"]);
  assert.deepEqual([c.ran, c.kept, c.runs, c.none, c.each.length], [160, 80, 4, 2, 1]);
});

test("work without evidence is counted by day, without what no check needs", () => {
  const came = (time, title, evidence) => landing(time, 0, { title, evidence });
  const c = unproven([came(new Date(2026, 11, 24, 23).toISOString(), "a", "none"), came(at(1), "b", "some"), came(at(2), "docs"), came(at(3), "c", "none"), came(at(4), "d", "some")]);
  assert.deepEqual(c.days.map(d => [d.without, d.of]), [[1, 1], [1, 3]]);
  assert.deepEqual(c.work.map(l => l.title), ["c", "a"]);
  assert.equal(unproven([came(at(2), "docs")]), null);
  assert.deepEqual(unproven([came(at(2), "b", "some")]).days.map(d => d.without), [0]);
});

// ranBefore has 30 landings, whose times go up and down a little.
const ranBefore = change => Array.from({ length: 30 }, (_, i) => ({ time: new Date(Date.UTC(2026, 11, 25, 0, i)).toISOString(),
  ran: Object.fromEntries(["test", "vet", "lint", "docs"].map(name => [name, (50 + (i * 7) % 11) * (change[name]?.(i) ?? 1)])) }));
const trends = change => Object.fromEntries(runs(ranBefore(change), ["test", "vet", "lint", "docs"]).map(c => [c.name, c.trend]));
const late = i => i >= 20 ? 1.5 : 1;

test("a check that goes up and down is steady", () => {
  const all = trends({ vet: i => i % 3 ? 1 : 3 });
  assert.deepEqual(Object.values(all).map(t => t.way), ["steady", "steady", "steady", "steady"]);
});

test("a check that gets slower or faster by itself", () => {
  const all = trends({ test: late, vet: i => 1 / late(i) });
  assert.deepEqual([all.test.way, all.test.shared, all.vet.way, all.vet.shared, all.lint.way], ["slower", false, "faster", false, "steady"]);
  assert.ok(Math.abs(all.test.by - 1.5) < .1);
});

test("if most checks get slower, it is the workers", () => {
  const all = trends({ test: late, vet: late, lint: late, docs: late });
  assert.deepEqual([all.test.way, all.test.shared], ["slower", true]);
});

test("a few runs don’t make a trend", () => {
  assert.equal(runs(ranBefore({ test: late }).slice(-19), ["test"])[0].trend, null);
  assert.equal(runs(ranBefore({ test: late }), ["test"])[0].trend.shared, null);
});

test("checks after landing are shown the same way, and say which stage they are of", () => {
  const some = (n, seconds) => Array.from({ length: n }, (_, i) => ({ time: at(1, i), seconds: seconds(i) }));
  const all = laterRuns([{ stage: "soak", name: "soak", runs: some(30, i => i < 20 ? 80 : 120) }, { stage: "staging", name: "opens", runs: some(3, () => 2) }, { stage: "production", name: "opens", runs: some(1, () => 1) }, { stage: "qa", name: "qa-page", runs: some(1, () => .5) }, { stage: "last", name: "never", runs: [] }]);
  assert.deepEqual(all.map(c => [c.name, c.usual, c.trend?.way]), [["soak", 120, "slower"], ["opens in staging", 2, undefined], ["opens in production", 1, undefined], ["qa-page", .5, undefined]]);
});
