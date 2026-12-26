// Opens the page of trib host with made-up projects and measures it, as whole.js does for the
// page of one project. It is only here for the test, so trib host doesn't serve it.
import { faultsOf, report } from "./page/components/design.js";
import { Answer, drawn } from "./page/components/drawn.js";
import { states } from "./page/components/samples.js";

const asked = new URLSearchParams(location.search), broken = [];
addEventListener("error", e => broken.push(`Broken: ${e.message}`));
addEventListener("unhandledrejection", e => broken.push(`Broken: ${e.reason}`));

const page = new DOMParser().parseFromString(await (await fetch("index.html")).text(), "text/html");
document.body.replaceChildren(...page.body.childNodes);
document.documentElement.style.colorScheme = asked.get("theme") ?? "";

const project = (name, more) => ({ name, url: `https://forge.example/shop/${name}.git`, landing: true, work: { path: `p/${name}`, password: "made-up" }, ...more });
const answers = {
  "projects.json": [project("shop"), project("stock"), project("mail", { landing: false, problem: "can’t read the repository" }), project("new", { landing: false, problem: "starting" })],
  "p/shop/status.json": states.busy(),
  "p/stock/status.json": states.broken(),
  "connections.json": { can: true, connections: [
    { id: "one", name: "shop", manage: "https://forge.example/apps/one", repositories: [{ name: "shop/returns", url: "https://forge.example/shop/returns.git" }] },
    { id: "two", name: "ann", manage: "https://forge.example/apps/two", repositories: [] }] },
};
globalThis.fetch = async path => path in answers ? new Answer(JSON.stringify(answers[path])) : new Answer("not here", { status: 404 });

await import("./host.js");
await drawn();
if (!document.querySelectorAll("#projects > li").length) broken.push("Broken: it lists no projects");
for (const more of document.querySelectorAll("#projects details")) more.open = true;
report([...broken, ...faultsOf(document.body)]);
