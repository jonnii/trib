// Draws status.json. Everything in it came from someone's commit, so it only
// ever goes on the page as text.
import { colorLevels, drawRiver } from "./river.js";
import { headline, rows, troubled } from "./rows.js";
import { age, el, length, plural, short, since } from "./words.js";

const $ = id => document.getElementById(id);
const marks = { passed: "✓", failed: "✕", running: "●", waiting: "○" };

function check(c) {
  let note = c.state;
  if (c.evidence) note = `skipped, evidence in ${short(c.evidence)}`;
  else if (c.state === "running") note = `running for ${length(since(c.started))}`;
  else if (c.seconds) note = `${c.state} in ${length(c.seconds)}`;
  const mark = el("span", "mark", marks[c.state] ?? "?");
  mark.setAttribute("aria-hidden", "true");
  return el("li", c.state, mark, c.name, el("span", "detail", note));
}

// more hides something until people ask for it. Its key keeps it open from then on.
function more(key, label, ...content) {
  const d = el("details", "", el("summary", "", label), ...content);
  d.dataset.key = key;
  return d;
}

function button(label, key) {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.key = b.dataset.fold = key;
  return b;
}

// linked draws a pull request. Its address comes from an adapter, so it has to be a web one.
function linked(l) {
  if (!l) return null;
  const name = /^https?:\/\//.test(l.url) ? el("a", "", l.text) : el("span", "", l.text);
  if (name.matches("a")) name.href = l.url;
  return el("p", "detail", name, ` ${l.note}`);
}

function row(r) {
  if (r.group) return el("h2", "group", r.group, r.note ? el("span", "detail", ` ${r.note}`) : null);
  const checks = r.checks?.length ? el("ul", "checks", ...r.checks.map(check)) : null;
  if (r.stage) {
    const name = el("b", "", r.stage);
    name.style.setProperty("--level", `var(--level-${r.level})`);
    return el("div", r.bad ? "row tag bad" : "row tag", el("div", "body",
      el("p", "", name, el("span", "detail", ` ${r.text}`)),
      ...(r.notes ?? []).filter(Boolean).map(n => el("p", "why", n)),
      checks ? more(r.key, "Checks", checks, r.clean ? el("p", "detail", r.clean) : null) : null));
  }
  const items = r.items ? more(`${r.key} items`, `Show all ${r.items.length}`,
    el("ul", "items", ...r.items.map(([title, note, link]) => el("li", "", title, " ", el("span", "detail", note), linked(link))))) : null;
  return el("div", r.bad ? "row bad" : "row", el("div", "body",
    el("div", "head", el("h3", "", r.title), r.time ? el("span", "time", r.time) : null),
    ...r.meta.filter(Boolean).map(m => el("p", "detail", m)),
    linked(r.link),
    r.why ? el("p", "why", r.why) : null,
    checks, items,
    r.output ? more(`${r.key} output`, "Output", el("pre", "", r.output)) : null,
    r.unfold ? button("Show what happened", r.unfold) : null,
    r.fold ? button("Fold this up", r.fold) : null));
}

const doers = { commit: "before committing", land: "before landing", run: "after landing", clean: "from nothing" };

// bars draws a list of times. Each has a commit, a text, how long it took, and notes.
function bars(title, className, times) {
  if (!times?.length) return null;
  const longest = Math.max(1, ...times.map(t => t.seconds));
  return el("section", `timings ${className}`, el("h2", "", title), el("ul", "", ...times.map(t => {
    const bar = el("span", "bar");
    bar.style.width = `${100 * t.seconds / longest}%`;
    return el("li", "", el("span", "", el("span", "sha", short(t.commit)), t.text),
      ...t.notes.filter(Boolean).map(n => el("span", "detail", n)), el("span", "track", bar));
  })));
}

function ending(o) {
  if (!o.ended) return "still broken";
  if (o.quarantine) return `trib quarantined ${plural(o.among)}${o.back ? ` and put ${o.among - (o.out?.length ?? 0)} back` : ""}${o.out?.length ? `, kept ${o.out.map(short).join(", ")}` : ""}`;
  if (o.reverted) return `trib reverted ${short(o.culprit)}`;
  if (o.fixed === o.commit) return "passed when tried again";
  return `fixed by ${short(o.fixed)}`;
}

function times(data) {
  const lasted = o => o.ended ? (new Date(o.ended) - new Date(o.began)) / 1000 : since(o.began);
  return [
    ...data.stages.map(s => bars(`How long ${s.name} was broken`, "outages", s.outages?.map(o => ({
      commit: o.commit, seconds: lasted(o), text: `${length(lasted(o))} · ${o.checks.join(", ")} · ${ending(o)}`,
      notes: [`${age(since(o.began))} ago`, o.why] })))),
    // The checks all run at once, so the bar is the slowest one.
    ...data.stages.map(s => bars(`How long ${s.name} took`, "", s.timings?.map(t => ({
      commit: t.commit, seconds: Math.max(...t.checks.map(c => c.seconds)),
      text: [...t.checks].sort((a, b) => b.seconds - a.seconds)
        .map(c => `${c.name} ${length(c.seconds)}${c.state === "failed" ? " (failed)" : ""}`).join(" · "),
      notes: [`${doers[t.by] ?? t.by}, ${age(since(t.time))} ago`] })))),
    bars("How long work waited to land", "", data.queue?.landed?.map(l => ({
      commit: l.commit, seconds: l.waited, text: `${length(l.waited)}${l.together > 1 ? `, with ${l.together - 1} more` : ""} · ${l.title}`,
      notes: [`${age(since(l.time))} ago`] }))),
  ];
}

// put replaces what is in a place, if that changed. It keeps open what someone opened,
// and the keyboard where it was.
function put(place, nodes) {
  const fresh = place.cloneNode(false);
  fresh.append(...nodes.filter(Boolean));
  const open = new Set([...place.querySelectorAll("details[open]")].map(d => d.dataset.key));
  for (const d of fresh.querySelectorAll("details")) d.open = open.has(d.dataset.key);
  if (fresh.isEqualNode(place)) return;
  const key = place.contains(document.activeElement) ? document.activeElement.closest("[data-key]")?.dataset.key : null;
  place.replaceChildren(...fresh.childNodes);
  if (key == null) return;
  const again = [...place.querySelectorAll("[data-key]")].find(n => n.dataset.key === key);
  (again?.matches("details") ? again.firstElementChild : again)?.focus({ preventScroll: true });
}

const unfolded = new Set();
let data, reached = 0, drawn = [];

function draw() {
  $("fresh").textContent = !reached ? "Loading"
    : since(reached) > 15 ? `Lost touch with trib serve ${age(since(reached))} ago` : "Live";
  if (!data) return;
  $("problem").hidden = !data.problem;
  $("problem").textContent = data.problem ?? "";
  if (!data.stages) return;
  document.title = `${data.stages.some(troubled) || data.queue?.stopped ? "✕ " : ""}${data.repo} · trib`;
  $("repo").textContent = data.repo;
  const h = headline(data);
  $("state").className = h.bad ? "bad" : "";
  put($("state"), [el("h2", "", h.title), h.text ? el("p", "", h.text) : null]);
  colorLevels($("river"), data.stages);
  drawn = rows(data, unfolded);
  put($("rows"), drawn.map(row));
  $("river").hidden = false;
  drawRiver($("water"), $("rows"), drawn);
  put($("times"), times(data));
  $("more").hidden = !$("times").children.length;
}

$("rows").addEventListener("click", e => {
  const key = e.target.closest("[data-fold]")?.dataset.fold;
  if (key == null) return;
  if (!unfolded.delete(key)) unfolded.add(key);
  draw();
});
new ResizeObserver(() => { if (drawn.length) drawRiver($("water"), $("rows"), drawn); }).observe($("rows"));

async function poll() {
  try {
    const reply = await fetch("status.json", { signal: AbortSignal.timeout(150_000) });
    if (!reply.ok) throw new Error(reply.status);
    data = await reply.json();
    reached = Date.now();
  } catch (err) {
    console.warn("trib: no update:", err);
  }
  draw();
  setTimeout(poll, 3000);
}

poll();
