import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { openedOf, peopleOf } = await import("./web/sessions.js");
const { view } = await import("./web/view.js");

const at = minutes => new Date(Date.UTC(2026, 0, 1, 12, minutes)).toISOString();
const codex = { name: "codex", session: "A" }, claude = { name: "claude-code", session: "B" };
const piece = (title, author, minutes, more) => ({ title, name: title, author, at: at(minutes), state: "draft", ...more });
const commit = (title, author, minutes, more) => ({ title, sha: title, author, time: at(minutes), ...more });
const seen = people => people.map(p => [p.name, ...p.sessions.map(s => [s.agent.session, s.pieces.map(o => o.title), s.commits.map(o => o.title)])]);

test("a session has what is on its way and what landed, for the person it worked for", () => {
  const people = peopleOf({ commits: [commit("old", "bot", 1, { person: "Ann", agents: [codex] }), commit("own", "Ann", 0)] },
    [piece("new", "Ann", 5, { agents: [codex] }), piece("gone", "Ann", 6, { state: "closed" })]);
  assert.deepEqual(seen(people), [["Ann", ["A", ["new"], ["old"]], ["", [], ["own"]]]]);
});

test("the same session is apart for each person, and shared work is in each session", () => {
  const people = peopleOf({ commits: [commit("both", "Ann", 2, { agents: [codex, claude, codex] }), commit("his", "Sam", 1, { agents: [codex] })] }, []);
  assert.deepEqual(seen(people), [["Ann", ["A", [], ["both"]], ["B", [], ["both"]]], ["Sam", ["A", [], ["his"]]]]);
});

test("work on its way comes before what is newer, but not if nobody touched it for a day", () => {
  const people = peopleOf({ commits: [commit("landed", "Ann", 9, { agents: [claude] })] },
    [piece("active", "Sam", 3), piece("asleep", "Ann", 1, { agents: [codex], dormant: true })]);
  assert.deepEqual(seen(people), [["Sam", ["", ["active"], []]], ["Ann", ["B", [], ["landed"]], ["A", ["asleep"], []]]]);
});

test("the session opened last is the one that stands out", () => {
  const people = peopleOf({ commits: [commit("a", "Ann", 2, { agents: [codex] }), commit("b", "Ann", 1, { agents: [claude] })] }, []);
  const [a, b] = people[0].sessions;
  view.open = new Set([b.key, a.key, "piece x"]);
  assert.equal(openedOf(people), a);
  view.open = new Set();
  assert.equal(openedOf(people), undefined);
});
