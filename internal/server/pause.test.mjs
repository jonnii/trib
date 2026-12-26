import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { states } = await import("./web/components/samples.js");
const { dialsOf } = await import("./web/dials.js");
const { headline } = await import("./web/rows.js");
const { piecesOf, stretches } = await import("./web/work.js");

const note = (data, key) => stretches(data, piecesOf(data)).find(s => s.key === key).note;

test("a pause says who and why, and isn't a fault", () => {
  const data = states.paused(), h = headline(data);
  assert.equal(h.title, "Landing is paused");
  assert.equal(h.bad, false);
  assert.ok(h.facts[0].text.startsWith("by Ann for ") && h.facts[0].text.endsWith(": moving the database"), h.facts[0].text);
  assert.equal(note(data, "checking"), "paused by Ann");
  assert.equal(note(data, "line"), "until the pause ends");
  assert.equal(dialsOf(data).find(d => d.key === "landing").value, "paused");
});

test("work that is refused leaves the queue as it is", () => {
  const data = states.pausedNew();
  assert.equal(headline(data).title, "New work is paused");
  assert.equal(note(data, "drafts"), "new work is paused");
  assert.equal(headline(states.pausedAll()).title, "The queue is paused");
});

test("what is broken comes before a pause", () => {
  const data = states.stopped();
  data.queue.pause = states.paused().queue.pause;
  assert.equal(headline(data).title, "The line is stopped");
});
