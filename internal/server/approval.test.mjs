import assert from "node:assert/strict";
import test from "node:test";
import { piecesOf, stretches } from "./web/work.js";

function approvals(branches) {
  const data = { stages: [], queue: { branches: branches.map(([name, on, state = "review"]) =>
    ({ name, on, pull: { state, title: name } })) } };
  return stretches(data, piecesOf(data)).find(s => s.key === "review");
}

test("approvals stay together in dependency order across an approved parent", () => {
  const review = approvals([["top", "middle"], ["other"], ["middle", "base", "approved"], ["base"], ["child", "base", "changed"]]);
  assert.deepEqual(review.stacks.map(group => group.map(p => p.name)), [["base", "top", "child"]]);
  assert.deepEqual(review.pieces.map(p => p.name), ["base", "top", "child", "other"]);
});

test("missing parents and cycles never lose or repeat a review", () => {
  const review = approvals([["a", "b"], ["b", "a"], ["solo", "missing"]]);
  assert.deepEqual(review.pieces.map(p => p.name).sort(), ["a", "b", "solo"]);
});
