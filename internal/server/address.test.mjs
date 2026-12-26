import assert from "node:assert/strict";
import test from "node:test";
const { below, parse, root, write } = await import("./web/address.js");

const sha = "74d9a485df147ac2412d91cc924878a8a2941018";
const looking = change => ({ show: "", track: "", stage: "", commit: "", find: "", by: "", me: "", open: new Set(), unfold: new Set(), ...change });

test("the path says what people look at", () => {
  for (const [change, address] of [
    [{}, ""],
    [{ show: "main" }, "history"],
    [{ show: "checking" }, "landing"],
    [{ show: "recovery" }, "finding-the-cause"],
    [{ show: "workers" }, "workers"],
    [{ show: "stage production" }, "stages/production"],
    [{ show: "releases production" }, "releases/production"],
    [{ show: "worker rep 1/b?" }, "workers/rep%201/b%3F"],
    [{ show: "promote", stage: "production" }, "promote/production"],
    [{ show: "line", find: "a b", by: "author", me: "Ann" }, "queued?find=a+b&by=author&me=Ann"],
    [{ show: "line", open: new Set(["piece feat/x", "checks production"]), unfold: new Set(["quiet 1"]) }, "queued?work=feat/x&open=checks+production&unfold=quiet+1"],
  ]) {
    assert.equal(write(looking(change)), address);
    assert.deepEqual(parse(below(address)), looking(change));
  }
});

test("old links to parallel checks open failure isolation", () => {
  assert.equal(parse(below("checking-in-parallel")).show, "recovery");
});

test("a commit is there with the start of its hash", () => {
  assert.equal(write(looking({ show: "promote", stage: "production", commit: sha })), "promote/production/74d9a485df14");
  assert.equal(parse(below("promote/production/74d9a485df14")).commit, "74d9a485df14");
  assert.equal(write(looking({ show: `commit ${sha}` })), "commits/74d9a485df14");
});

test("how the page is laid out is not in the address", () => {
  assert.equal(write(looking({ show: "promote", stage: "production", open: new Set(["times", "key", "events", "asks", "labels"]) })), "promote/production");
});

test("a landing run is open where its address leads", () => {
  assert.deepEqual([...parse(below("runs/r2")).open], ["event run r2", "events"]);
  assert.equal(write(parse(below("runs/r2"))), "runs/r2");
});

test("an address that says nothing known leaves it to the page", () => {
  for (const path of ["", "components/whole.html?state=busy", "stages", "promote", "constructor"]) assert.equal(parse(below(path)).show, "");
  assert.ok(root.href.endsWith("/web/"));
});
