import assert from "node:assert/strict";
import test from "node:test";
import { holder, needs, piecesOf, standing, stretches } from "./web/work.js";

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

test("a stack knows all of its work and what holds it up, wherever that is", () => {
  const pull = (number, state) => ({ number, state });
  const data = { stages: [], queue: {
    requests: [
      { branch: "base", state: "waiting", title: "Base", pull: pull(1, "approved") },
      { branch: "middle", on: "base", state: "held", why: "pull request #2 waits for approval", title: "Middle", pull: pull(2, "review") },
    ],
    branches: [{ name: "top", on: "middle", title: "Top" }, { name: "other", title: "Other" }],
  } };
  const [base, middle, top, other] = piecesOf(data);
  assert.deepEqual(base.group, [base, middle, top]);
  assert.equal(other.group, undefined);
  assert.equal(holder(base.group).why, "#2 waits for an approval");
  assert.deepEqual([base, middle, top].map(standing), ["in line", "to approve", "not handed over"]);
  assert.deepEqual(needs(data, [base, middle, top]).map(n => n.piece), [middle]);
});

test("what a handed over branch builds on lands with it", () => {
  const data = { stages: [], queue: { requests: [{ branch: "top", on: "base", state: "waiting", title: "Top" }], branches: [{ name: "base", title: "Base" }] } };
  const top = piecesOf(data).find(p => p.name === "top");
  assert.equal(holder(top.group), undefined);
  assert.equal(standing(top.below), "lands with “Top”");
});
