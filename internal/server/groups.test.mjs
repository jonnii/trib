import assert from "node:assert/strict";
import test from "node:test";

// The names of the stretches are drawn before the dots are placed.
globalThis.document ??= { createElement: () => ({ style: { setProperty() {} }, classList: { add() {}, toggle() {} }, dataset: {}, append() {}, setAttribute() {} }) };
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { groupsFor, lanesOf, openedOf } = await import("./web/groups.js");
const { view } = await import("./web/view.js");

const at = minutes => new Date(Date.UTC(2026, 0, 1, 12, minutes)).toISOString();
const codex = { name: "codex", session: "A" }, claude = { name: "claude-code", session: "B" };
const piece = (title, author, minutes, more) => ({ title, name: title, author, at: at(minutes), state: "draft", ...more });
const commit = (title, author, minutes, more) => ({ title, sha: title, author, time: at(minutes), ...more });
const seen = groups => groups.map(g => [g.person ?? g.name, ...g.agent ? [g.agent.session] : [], g.pieces.map(o => o.title), g.commits.map(o => o.title)]);

test("a session has what is on its way and what landed, for the person it worked for", () => {
  const groups = groupsFor({ commits: [commit("old", "bot", 1, { person: "Ann", agents: [codex] }), commit("own", "Ann", 0)] },
    [piece("new", "Ann", 5, { agents: [codex] }), piece("gone", "Ann", 6, { state: "closed" })], "session");
  assert.deepEqual(seen(groups), [["Ann", "A", ["new"], ["old"]], ["Ann", "", [], ["own"]]]);
});

test("the same session is apart for each person, and shared work is in each session", () => {
  const groups = groupsFor({ commits: [commit("both", "Ann", 2, { agents: [codex, claude, codex] }), commit("his", "Sam", 1, { agents: [codex] })] }, [], "session");
  assert.deepEqual(seen(groups), [["Ann", "A", [], ["both"]], ["Ann", "B", [], ["both"]], ["Sam", "A", [], ["his"]]]);
});

test("lanes stay in place while people work, and what only landed is newest first", () => {
  const data = { commits: [commit("later", "Zoe", 9), commit("sooner", "Bob", 8)] };
  const order = (sam, ann) => groupsFor(data, [piece("s", "Sam", sam), piece("a", "Ann", ann)], "author").map(g => g.name);
  assert.deepEqual(order(1, 2), ["Ann", "Sam", "Zoe", "Bob"]);
  assert.deepEqual(order(3, 2), order(1, 2));
});

test("every piece of work is in one lane, and has the number that the list says", () => {
  const pieces = [piece("doc", "Ann", 1, { folders: [".", "doc"] }), piece("web", "Ann", 2, { folders: ["web"] }), piece("both", "Ann", 3, { folders: ["doc", "web"] }), piece("new", "Ann", 4)];
  const lanes = lanesOf(groupsFor({ commits: [commit("x", "Ann", 0)] }, pieces, "folder"), "folder");
  assert.deepEqual(lanes.map(l => [l.number, l.name, l.of.map(p => p.name)]), [[1, "doc/", ["doc"]], [2, "web/", ["web"]], [3, "No files yet", ["new"]], [undefined, "Several folders", ["both"]]]);
});

test("the group opened last is the one that stands out", () => {
  const groups = groupsFor({ commits: [commit("a", "Ann", 2, { agents: [codex] }), commit("b", "Ann", 1, { agents: [claude] })] }, [], "session"), [a, b] = groups;
  view.open = new Set([b.key, a.key, "piece x"]);
  assert.equal(openedOf(groups), a);
  view.open = new Set();
  assert.equal(openedOf(groups), undefined);
});

const { layout } = await import("./web/flow.js");
const { piecesOf } = await import("./web/work.js");
const { upperOf } = await import("./web/stream.js");
const { states } = await import("./web/components/samples.js");

const below = ["aside", "ahead", "recovery", "checking"];

test("each dot is within its lane down to what is queued, on a phone and with many lanes", () => {
  for (const state of ["busy", "batches", "recovery", "urgent", "manySessions"]) for (const by of ["author", "session", "folder"]) for (const width of [320, 432]) for (const many of [1, 4]) {
    const data = states[state](), some = piecesOf(data);
    if (many > 1) some.forEach((p, i) => { p.author = `${i}`; });
    const upper = upperOf(data, some, ""), lanes = lanesOf(groupsFor(data, some, by), by), plan = layout(width, upper, { lanes });
    assert.equal(new Set(plan.dots.map(d => d.name)).size, layout(width, upper).dots.length);
    for (const d of plan.dots) {
      const c = plan.columns.find(c => c.of.includes(d.piece));
      assert.equal(d.color, c.color);
      if (below.includes(d.band)) assert.ok(d.y > plan.ends, `${d.name} is above the end of the lanes`);
      else assert.ok(d.y < plan.ends && d.x - 9 >= c.left - 1 && d.x + 9 <= c.left + c.width + 1, `${state} by ${by}, ${width} wide: ${d.name}`);
      assert.equal(plan.dots.filter(o => o.x === d.x && o.y === d.y).length, 1, `${d.name} is under another`);
    }
  }
});

test("with many groups, four have a lane and a color, and the others share one", () => {
  const pieces = Array.from({ length: 9 }, (_, i) => piece(`p${i}`, `Ann ${i}`, i)), lanes = () => lanesOf(groupsFor({ commits: [] }, pieces, "author"), "author");
  pieces.push(piece("more", "Ann 7", 1), piece("broken", "Ann 8", 1, { trouble: "test failed" }));
  const names = lanes().map(l => l.name);
  assert.equal(names.length, 5);
  assert.ok(names.includes("Ann 7") && names.includes("Ann 8"));
  assert.equal(names[4], "5 other people");
  assert.deepEqual(lanes().slice(0, 4).map(l => l.color).sort(), [1, 2, 3, 4]);
  assert.equal(lanes().reduce((n, l) => n + l.of.length, 0), pieces.length);
});

test("a lane keeps its color when others come and go, and whoever is opened gets one", () => {
  const who = names => lanesOf(groupsFor({ commits: [] }, names.map(n => piece(n, n, 1)), "author"), "author");
  const color = (lanes, name) => lanes.find(l => l.name === name)?.color, before = who(["B", "C", "D"]);
  const after = who(["A", "C", "D"]);
  assert.equal(color(after, "C"), color(before, "C"));
  assert.equal(color(after, "D"), color(before, "D"));
  const all = ["A", "C", "D", "E", "F", "G", "H"], hidden = all.find(n => !color(who(all), n));
  view.open = new Set([groupsFor({ commits: [] }, [piece("x", hidden, 1)], "author")[0].key]);
  assert.ok(color(who(all), hidden));
  view.open = new Set();
});
