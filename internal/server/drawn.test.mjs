import assert from "node:assert/strict";
import test from "node:test";
import { Answer, drawn, until } from "./web/components/drawn.js";

// Advance frames by hand so a delayed reply doesn't depend on the machine's speed.
test("measurement waits for every reply and a turn for the resize observers", async () => {
  let frames = 0, finish;
  const body = new ReadableStream({ start(controller) { finish = () => controller.close(); } });
  const slow = new Answer(body).text();
  await new Answer("{}").json();
  globalThis.requestAnimationFrame = async done => {
    if (++frames === 4) {
      finish();
      await slow;
    }
    done();
  };
  await drawn();
  assert.equal(frames, 5);
});

test("a press waits until its effect is visible", async () => {
  let frames = 0;
  globalThis.requestAnimationFrame = done => { frames++; done(); };
  assert.ok(await until(() => frames === 3));
  assert.equal(frames, 3);
});
