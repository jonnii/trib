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

test("a consolidated review stays separate from individual stacked reviews", () => {
  const member = { branch: "pinned", pr: 3, sha: "abc" };
  const data = { stages: [], queue: {
    requests: [{ branch: "combined", state: "held", why: "pull request #4 waits for approval",
      pull: { number: 4, state: "review" }, stack: { approval: "pending", members: [member] } }],
    branches: [
      { name: "top", on: "base", pull: { number: 2, state: "review" } },
      { name: "pinned", sha: member.sha, pull: { number: 3, state: "review" } },
      { name: "base", pull: { number: 1, state: "review" } },
    ],
  } };
  const review = stretches(data, piecesOf(data)).find(s => s.key === "review");
  assert.deepEqual(review.blocks.map(group => group.map(p => p.pull.number)), [[1, 2], [4]]);
  assert.deepEqual(review.singles[0].stack.members, [member]);
});
