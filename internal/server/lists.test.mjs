import assert from "node:assert/strict";
import test from "node:test";
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { groupsOf, matcher } = await import("./web/lists.js");

const first = { name: "codex", session: "thread-A" };
const second = { name: "codex", session: "thread-B" };
const shared = { author: "bot", person: "Ann", agents: [first, second] };
const own = { author: "Ann", agents: [second] };

test("group by person uses the named person or the Git author", () => {
  assert.deepEqual(groupsOf([shared, own], "author"), [["Ann", [shared, own]]]);
});

test("each contributing session gets the work once, with the busiest first", () => {
  const other = { agents: [{ name: "amp", session: first.session }, first, first] };
  assert.deepEqual(groupsOf([shared, own, other], "session"), [
    ["codex · thread-A", [shared, other]],
    ["codex · thread-B", [shared, own]],
    ["amp · thread-A", [other]],
  ]);
});

test("distinguish missing session IDs from missing agent information", () => {
  const unknown = { agents: [{ name: "cursor" }] };
  const groups = new Map(groupsOf([own, unknown, {}], "session"));
  assert.deepEqual(groups.get("cursor (session unknown)"), [unknown]);
  assert.deepEqual(groups.get("No agent recorded"), [{}]);
});

test("find a person's work by tool and partial session ID", () => {
  assert.deepEqual([shared, own, {}].filter(matcher("ann Codex ad-a")), [shared]);
});
