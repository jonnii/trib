// Shows the whole page in one of the states of samples.js, such as whole.html?state=busy&away. It
// is the page itself, only what it asks trib serve for is made up. With at=releases/production it is
// at that address.
import { calmFaults, faultsOf, pageFaults, report } from "./design.js";
import { pressed } from "./taps.js";
import { diff, events, landedBefore, manifest, missed, released, states } from "./samples.js";

const asked = new URLSearchParams(location.search), broken = [];
addEventListener("error", e => broken.push(`Broken: ${e.message}`));
addEventListener("unhandledrejection", e => broken.push(`Broken: ${e.reason}`));

const html = await (await fetch("../index.html")).text(), page = new DOMParser().parseFromString(html, "text/html");
for (const image of page.images) image.setAttribute("src", new URL(image.getAttribute("src"), new URL("../", location)));
document.body.replaceChildren(...page.body.childNodes);
document.documentElement.style.colorScheme = asked.get("theme") ?? "";

const data = (states[asked.get("state")] ?? states.busy)();
const answers = { "status.json": data, "events.json": { events: [...events.single, ...events.steps, ...events.runs].toSorted((a, b) => b.n - a.n), more: true }, "manifest.json": manifest(data), "releases.json": released(data), "diff.txt": diff, "history.json": landedBefore(), "away.json": missed() };
// With away, somebody looks who wasn't here for three hours.
localStorage.setItem(`seen ${new URL("../", location).pathname}`, JSON.stringify(asked.has("away") ? { last: Date.now() - 3 * 3600e3 } : null));
globalThis.fetch = async path => {
  const answer = answers[String(path).split("?")[0].split("/").at(-1)];
  return answer == null ? new Response("not here", { status: 404 }) : new Response(typeof answer === "string" ? answer : JSON.stringify(answer));
};
globalThis.EventSource = class extends EventTarget {};

if (asked.has("at")) history.replaceState(null, "", `../${asked.get("at")}${location.search}`);
await import("../page.js");
if (asked.has("check")) {
  // It draws again once the events are there and it knows how wide it is.
  await new Promise(done => setTimeout(done, 500));
  const faults = asked.has("press") ? await pressed() : [...faultsOf(document.body), ...pageFaults(), ...asked.get("state") === "healthy" ? calmFaults(document.body) : []];
  report([...broken, ...faults]);
}
