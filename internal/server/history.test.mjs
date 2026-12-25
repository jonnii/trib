import assert from "node:assert/strict";
import test from "node:test";

const { hours, landings, median, runs, saved, ticks } = await import("./web/history.js");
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
