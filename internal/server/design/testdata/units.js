// Runs one file of the page's tests and lists what failed. That is in a worker, because one has
// no document, as in Node, so the tests can bring their own.
import { report } from "/web/components/design.js";

const worker = new Worker("worker.js?" + new URLSearchParams(location.search), { type: "module" });
worker.onmessage = e => report(e.data);
worker.onerror = e => report([`It can’t run: ${e.message ?? "a file is missing"}`]);
