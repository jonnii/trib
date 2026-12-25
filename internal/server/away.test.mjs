import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
globalThis.location ??= { pathname: "/" };
const { factsOf, showing, visit } = await import("./web/away.js");
const { states } = await import("./web/components/samples.js");
const minute = 60e3, start = Date.now() - 600 * minute, at = n => start + n * minute, time = n => new Date(at(n)).toISOString();

test("only half an hour without a look is an absence", () => {
  assert.deepEqual(visit(null, at(0)), { last: at(0) });
  assert.deepEqual(visit({ last: at(0) }, at(29)), { last: at(29) });
  assert.deepEqual(visit({ last: at(0) }, at(30)), { from: at(0), back: at(30), last: at(30) });
});

test("the summary goes once it was seen, or after a while", () => {
  const v = visit({ last: at(0) }, at(60));
  assert.ok(showing(v, at(60)) && showing(visit(v, at(69)), at(69)));
  assert.ok(!showing(v, at(70)) && !showing({ ...v, done: true }, at(61)) && !showing({ last: at(0) }, at(0)));
});

test("a glance doesn’t end an absence", () => {
  const glance = visit(visit({ last: at(0) }, at(60)), at(60) + 5e3);
  assert.equal(visit(glance, at(120)).from, at(0));
  assert.equal(visit({ ...glance, done: true }, at(120)).from, glance.last);
  const read = visit(glance, at(61));
  assert.equal(visit(read, at(120)).from, at(61));
});

const missed = more => ({ from: time(0), to: time(100), landed: [], fixed: [], paused: [], hotfixes: [], ...more });
const agent = (session, more) => ({ title: "Change", author: "ann", agents: [{ name: "codex", session }], ...more });
const said = (a, data = states.nothingReady()) => factsOf(missed(a), data)?.map(f => [f.about, f.first ?? "", f.text]);

test("it says nothing if nothing happened", () => {
  assert.equal(said({}), undefined);
});

test("it counts who landed something by agent session, or else by person", () => {
  const landed = [agent("a"), agent("a"), agent("b"), { title: "Change", author: "ann" }, { title: "Change", author: "ann" }];
  assert.deepEqual(said({ landed }), [["Landed", "5 changes", "from 2 agents and 1 person."]]);
  assert.deepEqual(said({ landed: landed.slice(0, 1) })[0], ["Landed", "1 change", "from 1 agent."]);
});

test("the worst that was fixed comes first, and conflicts are called that only if it was nothing else", () => {
  const fixed = [{ title: "One", times: 1, conflict: true }, { title: "Two", times: 2, conflict: true }], back = { ...fixed[0], conflict: false };
  const text = more => said(more)[1][2], pause = (from, to) => ({ from: time(from), to: time(to) });
  assert.equal(text({ fixed }), "2 conflicts.");
  assert.equal(text({ fixed: [back] }), "1 change handed back.");
  assert.equal(text({ fixed: [...fixed, back], paused: [pause(5, 33)], hotfixes: [{ stage: "production" }] }), "28m without a landing, a hotfix to production and 3 changes handed back.");
  assert.equal(text({ paused: [pause(5, 25), pause(40, 60)] }), "2 times without a landing, 40m in all.");
});

test("a stage counts if it works again since, and not if it still doesn’t", () => {
  const data = states.nothingReady(), stage = data.stages[0];
  stage.outages = [{ began: time(90) }, { began: time(10), ended: time(30) }, { began: time(-30), ended: time(-10) }];
  assert.equal(said({}, data)[1][2], `${stage.name[0].toUpperCase()}${stage.name.slice(1)} broken for 20m.`);
});
