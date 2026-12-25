import { run } from "./node.js";

const faults = [];
try {
  await import("/" + new URLSearchParams(location.search).get("file"));
  faults.push(...await run());
} catch (e) {
  faults.push(`It can’t be loaded: ${e.message}`);
}
postMessage(faults);
