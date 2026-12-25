import assert from "node:assert/strict";
import test from "node:test";

// Enough of a page for what the lists draw.
class Node {
  constructor(tag) { Object.assign(this, { tag, className: "", dataset: {}, style: {}, children: [] }); }
  append(...some) { this.children.push(...some); }
  setAttribute() {}
  matches(tag) { return this.tag === tag; }
  get firstElementChild() { return this.children.find(c => c instanceof Node); }
  get textContent() { return this.children.map(c => c.textContent ?? c).join(""); }
}
globalThis.document = { createElement: tag => new Node(tag) };
globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { groupsOf, listStretch, matcher } = await import("./web/lists.js");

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

const { piecesOf, stretches } = await import("./web/work.js");
const { states } = await import("./web/components/samples.js");

// titles lists the work that is drawn, and folded the lines that open the rest of a stack.
const all = (node, wanted) => !(node instanceof Node) ? [] : wanted(node) ? [node] : node.children.flatMap(c => all(c, wanted));
const isRest = n => n.dataset.key?.startsWith("stack ");
const titles = nodes => nodes.flatMap(n => all(n, c => isRest(c) || c.dataset.key?.startsWith("piece "))).filter(n => !isRest(n)).map(n => n.dataset.key.slice(6));
const folded = nodes => nodes.flatMap(n => all(n, isRest)).map(n => n.firstElementChild.textContent);
const work = (branch, state, more) => ({ branch, title: branch, author: "ann", state, time: new Date().toISOString(), since: new Date().toISOString(), ...more });

// A stack that is being checked, queued, held and handed back, with other work around it, on two runs.
const spread = { branch: "origin/main", stages: [], queue: { together: 2, worker: { checks: [] }, branches: [], requests: [
  work("a", "checking"), work("b", "checking", { on: "a" }), work("c", "waiting", { on: "b" }), work("alone", "waiting"), work("d", "waiting", { on: "c" }),
  work("e", "held", { on: "d", why: "waits" }), work("f", "returned", { on: "e", why: "conflicts with main" }), work("g", "held", { checks: ["vet"], why: "vet failed" })] } };

test("a stretch lists exactly the work that it counts, once", () => {
  for (const [name, data] of [["spread", spread], ...["busy", "urgent", "waiting"].map(n => [n, states[n]()])]) {
    const pieces = piecesOf(data);
    for (const s of stretches(data, pieces)) {
      const nodes = listStretch(data, s, pieces, "").filter(Boolean), closed = pieces.filter(p => p.state === "closed").map(p => p.name);
      assert.deepEqual(titles(nodes).filter(n => !closed.includes(n)).sort(), s.pieces.map(p => p.name).sort(), `${name}: ${s.name}`);
    }
  }
});

test("the rest of a stack is one line that says where it is", () => {
  const pieces = piecesOf(spread), of = key => folded(listStretch(spread, stretches(spread, pieces).find(s => s.key === key), pieces, "").filter(Boolean));
  assert.deepEqual(of("checking"), ["4 more of this stack: 2 queued, 1 held, 1 handed back"]);
  assert.deepEqual(of("aside"), []);
});
