import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { dialsOf, took, verdict } = await import("./web/dials.js");
const { headline } = await import("./web/rows.js");
const { states } = await import("./web/components/samples.js");
const named = (data, name) => dialsOf(data).find(d => d.name === name);

test("times are as exact as somebody needs them", () => {
  assert.deepEqual([0, 42, 60, 287, 1053, 3600, 5000, 187200].map(took), ["0s", "42s", "1m", "4m 47s", "17m", "1h", "1h 23m", "2d"]);
});

test("a dial has its normal range, and says more only if it is off", () => {
  const d = named(states.healthy(), "Time to land");
  assert.deepEqual([d.value, d.off, d.normal, d.from, d.to, d.why], ["4m 47s", false, "up to 11m", 0, .4, ""]);
  assert.ok(d.at < d.to);
  const slow = named(states.slow(), "Time to land");
  assert.ok(slow.off && slow.at > slow.to);
  assert.match(slow.why, /^Normal is up to 11m\. Likely why: 5 runs/);
});

test("it says where the end of the range comes from", () => {
  const says = set => dialsOf({ dials: [{ name: "wait", value: 60, limit: 600, set }] })[0].because;
  assert.match(says(false), /^three times/);
  assert.equal(says(true), "as trib.yaml says");
  assert.equal(named(states.young(), "Time to land").because, "");
});

test("a count has its normal range at the upper end", () => {
  const d = named(states.healthy(), "Landed on the first try");
  assert.deepEqual([d.value, d.normal, d.from, d.to, d.at], ["9 of 10", "7 of 10 or more", .7, 1, .9]);
});

test("what wasn’t measured has no needle, and what isn’t known yet no range", () => {
  const idle = named(states.idle(), "Time to land"), young = named(states.young(), "Time to land");
  assert.deepEqual([idle.value, idle.at], ["nothing lately", null]);
  assert.deepEqual([young.value, young.at, young.to, young.normal], ["1m 35s", null, 0, ""]);
});

test("the headline names the worst of them, unless main is broken", () => {
  assert.equal(headline(states.healthy()).title, "Everything is running as it should");
  const slow = headline(states.slow()), out = headline(states.outage());
  assert.deepEqual([slow.title, slow.bad, slow.dial], ["Work takes longer than usual to land", false, "wait"]);
  assert.match(slow.text, /^Since .*\. 5 runs are being checked side by side/);
  assert.match(slow.next, /^If nothing more is handed over/);
  assert.deepEqual([out.title, out.bad, out.dial], ["Nothing is landing", true, "landing"]);
  const both = { ...states.healthy(), dials: [{ name: "ready", value: 1900, limit: 1800, off: true }, { name: "wait", value: 1300, limit: 600, off: true }] };
  assert.equal(headline(both).dial, "wait");
  const broken = states.broken();
  broken.dials = states.outage().dials;
  assert.equal(headline(broken).title, "test failed on main");
});

test("a dial is late, or bad if it is off by far or something is broken", () => {
  const level = d => dialsOf({ dials: [{ limit: 600, off: true, ...d }] })[0].level;
  assert.equal(level({ name: "wait", value: 700 }), "late");
  assert.equal(level({ name: "wait", value: 1200 }), "bad");
  assert.equal(level({ name: "wait", value: 700, causes: [{ kind: "workers", what: "No worker is connected." }] }), "bad");
  assert.equal(level({ name: "wait", value: 700, causes: [{ kind: "busy", what: "All workers are busy." }] }), "late");
  assert.deepEqual([6, 3].map(value => level({ name: "first", value, of: 10, limit: 7 })), ["late", "bad"]);
  assert.equal(level({ name: "wait", value: 60, off: false }), "");
});

test("without measures the page is as before", () => {
  const data = { ...states.healthy(), dials: undefined };
  assert.equal(verdict(data), null);
  assert.deepEqual(dialsOf(data), []);
  assert.equal(headline(data).title, "main is healthy");
  assert.deepEqual(dialsOf({ dials: [{ name: "newer", value: 1 }] }), []);
});

test("on a phone each has a short name and value, and the newest version is on time and not promoted", () => {
  assert.deepEqual(dialsOf(states.healthy()).map(d => `${d.short} ${d.brief}`), ["Waiting 3m 14s", "To land 4m 47s", "Checks 3m 26s", "First try 9 of 10", "Version on time"]);
  assert.deepEqual(dialsOf(states.idle()).map(d => d.brief).slice(0, 2), ["none", "–"]);
});
