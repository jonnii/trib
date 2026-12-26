import assert from "node:assert/strict";
import test from "node:test";
const { below, parse, write } = await import("./web/address.js");
const { select } = await import("./web/view.js");

test("choosing a run and following its link open the same events", () => {
  const view = parse(below("queued?work=topic&find=fix"));
  assert.equal(select(view, "run r1"), true);
  assert.equal(write(view), "runs/r1");
  assert.deepEqual(view, parse(below("runs/r1")));
});

test("history shares expanded rows between stages and commits", () => {
  const view = parse(below("stages/fast?unfold=older"));
  view.open.add("times");
  assert.equal(select(view, "commit abc"), true);
  assert.deepEqual([...view.unfold], ["older"]);
  assert.equal(select(view, "events"), true);
  assert.deepEqual([...view.unfold], []);
  assert.deepEqual([...view.open], ["times"]);
});

test("a lane replaces the previous group without adding a history step", () => {
  const view = parse(below("events?by=session&open=session+one"));
  assert.equal(select(view, "events", { lane: "session two" }), false);
  assert.deepEqual([...view.open], ["session two"]);
  assert.equal(select(view, "events", { lane: "session two" }), false);
  assert.deepEqual([...view.open], []);
});
