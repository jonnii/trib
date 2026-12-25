// Lists the projects. Their names and addresses, and all that their pages say, only ever go on
// the page as text.
import { headline } from "./page/rows.js";
import { el, plural } from "./page/words.js";

const $ = id => document.getElementById(id);
const image = "ghcr.io/jonnii/trib-worker:latest";
let projects = null;
const states = new Map(); // what each project's page last said, by name
const asked = new Set();  // projects that someone is about to remove

function say(problem) {
  $("problem").hidden = !problem;
  $("problem").textContent = problem;
}

// send changes something, and shows how things are then.
async function send(method, name, body) {
  try {
    const reply = await fetch(`projects/${encodeURIComponent(name)}`, { method, body: body && JSON.stringify(body) });
    say(reply.ok ? "" : await reply.text());
    if (reply.ok) await look();
    return reply.ok;
  } catch (err) {
    say(`trib didn't answer: ${err.message}`);
    return false;
  }
}

function button(label, className, act) {
  const b = el("button", className, label);
  b.type = "button";
  b.addEventListener("click", act);
  return b;
}

function workerCommand(p) {
  const at = new URL(p.work.path, location.href).href;
  return `docker run -d --restart unless-stopped --name trib-${p.name} \\\n  -e TRIB_WATCHER=${at} \\\n  -e TRIB_WORK_PASSWORD=${p.work.password} \\\n  ${image}`;
}

function setup(p) {
  const command = workerCommand(p);
  const copy = button("Copy", "", async () => {
    await navigator.clipboard.writeText(command);
    copy.textContent = "Copied";
  });
  return el("div", "setup",
    el("section", "", el("h3", "", "Worker"),
      el("p", "detail", "Checks only run on workers. Start one on any machine with Docker. It gets this project's code and nothing of the others. Treat the password like a key."),
      el("pre", "", command), copy),
    el("section", "", el("h3", "", "Landing"),
      el("p", "detail", p.landing ? "trib land merges finished work into main once it passes." : "trib only checks main. If you turn landing on, trib land merges finished work into main once it passes."),
      el("div", "presses", button(p.landing ? "Turn landing off" : "Turn landing on", "", () => send("PUT", p.name, { url: p.url, landing: !p.landing, connection: p.connection })))),
    el("section", "", el("h3", "", "Remove"),
      el("p", "detail", "trib stops looking after it. The repository stays as it is."),
      el("div", "presses", ...(asked.has(p.name)
        ? [button(`Remove ${p.name}`, "drop", async () => { asked.delete(p.name); await send("DELETE", p.name); }),
          button("Keep it", "", () => { asked.delete(p.name); draw(); })]
        : [button("Remove …", "drop", () => { asked.add(p.name); draw(); })]))));
}

// told is what people have to know about a project here. Its own page says the rest.
const told = h => h.text || [h.facts?.at(-1).first, h.facts?.at(-1).text].filter(Boolean).join(" ");

function about(p) {
  if (p.problem) return { title: p.problem === "starting" ? "Starting" : "Not running", text: p.problem === "starting" ? "" : p.problem, bad: p.problem !== "starting" };
  const s = states.get(p.name);
  if (!s) return { title: "Loading", text: "" };
  if (s.problem) return { title: "Can't check this project", text: s.problem, bad: true };
  return s.stages ? headline(s) : { title: "Nothing is known yet", text: "" };
}

function draw() {
  if (!projects) return;
  const open = new Set([...document.querySelectorAll("details[open]")].map(d => d.dataset.name));
  const at = document.activeElement?.dataset?.focus;
  $("fresh").textContent = plural(projects.length, "project");
  $("projects").replaceChildren(...projects.map(p => {
    const link = el("a", "", p.name), h = about(p), workers = states.get(p.name)?.queue?.worker?.pool?.workers;
    link.href = `p/${encodeURIComponent(p.name)}/`;
    link.dataset.focus = `link ${p.name}`;
    const summary = el("summary", "", "Set up"), more = el("details", "", summary, setup(p));
    summary.dataset.focus = `setup ${p.name}`;
    more.dataset.name = p.name;
    more.open = open.has(p.name);
    return el("li", "", el("h2", "", link), el("p", h.bad ? "bad" : "", h.title), told(h) ? el("p", "detail", told(h)) : null,
      el("p", "detail", [p.url, p.landing ? "lands work" : "only checks main", workers ? workers.length ? plural(workers.length, "worker") : "no workers yet" : ""].filter(Boolean).join(" · ")), more);
  }));
  if (at) document.querySelector(`[data-focus="${CSS.escape(at)}"]`)?.focus();
}

async function look() {
  try {
    const reply = await fetch("projects.json", { signal: AbortSignal.timeout(20_000) });
    if (!reply.ok) throw new Error(await reply.text());
    projects = await reply.json();
    await Promise.all(projects.filter(p => !p.problem).map(async p => {
      try {
        const reply = await fetch(`p/${encodeURIComponent(p.name)}/status.json`, { signal: AbortSignal.timeout(20_000) });
        if (reply.ok) states.set(p.name, await reply.json());
      } catch { /* the next look may work */ }
    }));
  } catch (err) {
    $("fresh").textContent = "Lost touch with trib host";
    console.warn("trib: no update:", err);
    return;
  }
  draw();
}

// nameOf makes a name out of an address: the last part, without .git.
const nameOf = url => url.replace(/\/+$/, "").replace(/\.git$/, "").split(/[/:]/).pop().toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^[-_]+/, "");

$("add").addEventListener("submit", async e => {
  e.preventDefault();
  const url = $("url").value.trim();
  if (await send("PUT", nameOf(url) || "project", { url, landing: false })) $("url").value = "";
});

// connections lists what the connected accounts have. Finding out takes a while, so it only
// happens when the page opens and when someone comes back to it.
async function connections() {
  let all;
  try {
    const reply = await fetch("connections.json");
    if (!reply.ok) throw new Error(await reply.text());
    all = await reply.json();
  } catch (err) {
    console.warn("trib: no connections:", err);
    return;
  }
  $("connect").hidden = !all.can;
  $("connections").replaceChildren(...all.connections.map(c => {
    const pick = el("select", ""), add = button("Add", "go", async () => {
      const r = c.repositories.find(r => r.url === pick.value);
      if (r) await send("PUT", nameOf(r.url) || "project", { url: r.url, landing: false, connection: c.id });
    });
    pick.id = `of-${c.id}`;
    pick.append(...c.repositories.map(r => new Option(r.name, r.url)));
    const label = el("label", "", `Repositories of ${c.name}`), manage = el("a", "", "Choose which ones trib can see");
    label.htmlFor = pick.id;
    manage.href = c.manage;
    const forget = button("Disconnect", "plain", async () => {
      try {
        const reply = await fetch(`connections/${encodeURIComponent(c.id)}`, { method: "DELETE" });
        say(reply.ok ? "" : await reply.text());
        await connections();
      } catch (err) {
        say(`trib didn't answer: ${err.message}`);
      }
    });
    return el("div", "", el("div", "presses", label, c.repositories.length ? pick : null, c.repositories.length ? add : null, forget),
      el("p", "detail", c.problem || (c.repositories.length ? "" : "It can't see any repositories yet. "), manage));
  }));
}
connections();
addEventListener("focus", connections);

async function keepLooking() {
  // Not while someone selects the command.
  if (getSelection().isCollapsed) await look();
  setTimeout(keepLooking, 10_000);
}
keepLooking();
