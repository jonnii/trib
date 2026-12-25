import assert from "node:assert/strict";
import test from "node:test";

globalThis.matchMedia ??= () => ({ matches: false, addEventListener() {} });
const { headline } = await import("./web/rows.js");
const { piecesOf, stretches } = await import("./web/work.js");
const { states } = await import("./web/components/samples.js");

test("the page says first if trib watch has gone quiet", () => {
  const h = headline(states.silent());
  assert.equal(h.title, "Trib watch has gone quiet");
  assert.match(h.facts[0].text, /for 7m/);
  assert.ok(headline(states.busy()).title !== h.title);
});

test("work that trib gets no answer about is set aside, and says so", () => {
  const data = states.unanswered(), aside = stretches(data, piecesOf(data)).find(s => s.key === "aside");
  assert.deepEqual([aside.pieces.map(p => p.name), aside.note, aside.pieces[0].trouble], [["mail/queue"], "others go first", "no answer in 3 tries"]);
});
