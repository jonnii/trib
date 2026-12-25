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
const said = (a, data = states.nothingReady(), wanted = []) => factsOf(missed(a), data, wanted)?.map(f => [f.about, f.first ?? "", f.text]);

test("it says nothing if nothing happened", () => {
  assert.equal(said({}), undefined);
});

test("it counts who landed something by agent session, or else by person", () => {
  const landed = [agent("a"), agent("a"), agent("b"), { title: "Change", author: "ann" }, { title: "Change", author: "ann" }];
  assert.deepEqual(said({ landed }), [["Landed", "5 changes", "from 2 agents and 1 person."], ["You", "", "Nothing needs you."]]);
  assert.deepEqual(said({ landed: landed.slice(0, 1) })[0], ["Landed", "1 change", "from 1 agent."]);
});

test("the worst that was fixed comes first, and conflicts are called that only if it was nothing else", () => {
  const fixed = [{ title: "One", times: 1, conflict: true }, { title: "Two", times: 2, conflict: true }];
  assert.deepEqual(said({ fixed })[1], ["Fixed", "2 changes conflicted with other work", "and have landed since."]);
  assert.deepEqual(said({ fixed: [{ ...fixed[0], conflict: false }] })[1], ["Fixed", "1 change was handed back", "and has landed since."]);
  assert.equal(said({ fixed: [...fixed, { ...fixed[0], conflict: false }] })[1][2], "and have landed since, 2 after a conflict.");
  const [, [, first, rest]] = said({ fixed, paused: [{ from: time(5), to: time(33) }] });
  assert.equal(first, "Nothing landed for 28m");
  assert.match(rest, /^from .*\. 2 changes conflicted with other work and have landed since\.$/);
});

test("a stage counts if it works again since, and not if it still doesn’t", () => {
  const data = states.nothingReady(), stage = data.stages[0];
  stage.outages = [{ began: time(90) }, { began: time(10), ended: time(30) }, { began: time(-30), ended: time(-10) }];
  assert.match(said({}, data)[1].join(" "), new RegExp(`^Fixed ${stage.name} was broken for 20m from [^.]*\\.$`));
});

test("it says what needs a person", () => {
  const wanted = [{ key: "ask a", piece: {} }, { key: "ask b", piece: {}, pull: {} }, { key: "out c" }];
  assert.deepEqual(said({ landed: [agent("a")] }, states.healthy(), wanted)[1],
    ["You", "1 change was handed back and nobody picked it up.", "1 commit is still in quarantine. 1 pull request to look at. 1 version to promote."]);
});
