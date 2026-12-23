// Draws status.json. Everything in it came from someone's commit, so it only
// ever goes on the page as text.
import * as events from "./events.js";
import { drawFlow, layout } from "./flow.js";
import { isWeb, listMatches, listStretch, matcher, more } from "./lists.js";
import { act, open as openPromotion, ready, shownCommit, view as viewPromotion } from "./promote.js";
import { colorLevels, drawRiver } from "./river.js";
import { failing, gateOf, headline, openQuarantine, outage, quarantineOf, rows, troubled } from "./rows.js";
import { go, read, save, start, view } from "./view.js";
import { needs, piecesOf, stretches } from "./work.js";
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

function button(label, key) {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.key = b.dataset.fold = key;
  return b;
}

function promoteButton(stage) {
  const b = el("button", "fold", "What would change");
  b.type = "button";
  b.dataset.promote = stage;
  b.dataset.key = `look ${stage}`;
  return b;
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
      checks ? more(r.key, "Checks", checks, r.clean ? el("p", "detail", r.clean) : null) : null,
      r.promote ? promoteButton(r.promote) : null));
  }
  const items = r.items ? more(`${r.key} items`, `Show all ${r.items.length}`,
    el("ul", "items", ...r.items.map(([title, note]) => el("li", "", title, " ", el("span", "detail", note))))) : null;
  return el("div", r.bad ? "row bad" : "row", el("div", "body",
    el("div", "head", el("h3", "", r.title), r.time ? el("span", "time", r.time) : null),
    ...r.meta.filter(Boolean).map(m => el("p", "detail", m)),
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

// put replaces what is in a place, if that changed. It opens what the view says is open,
// and keeps the keyboard where it was.
function put(place, nodes) {
  const fresh = place.cloneNode(false);
  fresh.append(...nodes.filter(Boolean));
  for (const d of fresh.querySelectorAll("details")) d.open = view.open.has(d.dataset.key);
  if (fresh.isEqualNode(place)) return;
  const key = place.contains(document.activeElement) ? document.activeElement.closest("[data-key]")?.dataset.key : null;
  place.replaceChildren(...fresh.childNodes);
  if (key == null) return;
  const again = [...place.querySelectorAll("[data-key]")].find(n => n.dataset.key === key);
  (again?.matches("details") ? again.firstElementChild : again)?.focus({ preventScroll: true });
}

// asksAtFirst is how much of what needs a person shows before they ask for the rest. On a
// narrow screen the river is below that.
const asksAtFirst = () => innerWidth < 900 ? 2 : 3;

function ask(n) {
  let go;
  if (n.promote) {
    go = el("button", "go", n.go);
    go.type = "button";
    go.dataset.promote = n.promote;
  } else if (n.pull && isWeb(n.pull.url)) {
    go = el("a", "go", `Review #${n.pull.number}`);
    go.href = n.pull.url;
  } else {
    go = el("button", "go", "See why");
    go.type = "button";
    go.dataset.show = n.pull ? "review" : n.to;
    if (n.piece) go.dataset.piece = n.piece.name;
  }
  go.dataset.key = n.key;
  return el("li", "", el("div", "", el("h3", "", n.title), el("p", "detail", n.note)), go);
}

function asks(all, bad) {
  if (!all.length) return bad ? [] : [el("h2", "", "Nothing needs you")];
  const rest = all.slice(asksAtFirst());
  return [el("h2", "", `${plural(all.length, "thing")} ${all.length > 1 ? "need" : "needs"} you`,
    all.length > 1 && all.some(n => n.piece?.above.length) ? el("span", "detail", " biggest blocker first") : null),
  el("ul", "", ...all.slice(0, asksAtFirst()).map(ask)),
  rest.length ? more("asks", `Show ${rest.length} more`, el("ul", "", ...rest.map(ask))) : null];
}

// branchBands are the branch and its later stages, below the work that is on its way there.
function branchBands(data) {
  const gate = gateOf(data), name = data.branch.replace(/^origin\//, ""), broken = gate && (gate.state === "failed" || outage(gate) && gate.behind > 0);
  const note = !gate ? "" : broken ? `${(failing(gate).length ? failing(gate) : outage(gate)?.checks ?? []).join(", ") || gate.name} failed`
    : gate.state === "stuck" ? "can’t be checked" : gate.state === "quiet" ? "gone quiet" : !gate.tagged ? "nothing has passed yet"
      : gate.behind ? `${plural(gate.behind)} ${gate.state === "checking" ? "being checked" : "to check"}` : "all of it passes";
  const bands = [{ key: "main", name, note, level: 0, broken, bad: broken || gate && troubled(gate), moving: gate?.state === "checking" && !broken }];
  const q = quarantineOf(data), left = openQuarantine(data) ? openQuarantine(data).suspects : q?.out?.map(o => o.commit) ?? [];
  if (left.length) {
    const out = left.map(sha => ({ name: `commit ${sha}`, title: data.commits.find(c => c.sha === sha)?.title ?? short(sha), author: "in quarantine", state: "out" }));
    bands.push({ key: "quarantine", name: "Quarantine", count: out.length, note: openQuarantine(data) ? "being sorted out" : "to be fixed", side: true, below: true, bad: true, pieces: [], blocks: [out] });
  }
  data.stages.forEach((s, i) => {
    if (s.name === gate?.name) return;
    const behind = s.environment ? s.environment.behind : s.behind, known = s.environment ? s.environment.running : s.tagged;
    bands.push({ key: `stage ${s.name}`, name: s.name, level: i, bad: troubled(s), broken: s.state === "failed",
      note: s.state === "failed" ? `${failing(s).join(", ")} failed` : !known ? s.environment ? "not known to run" : "nothing has passed yet" : behind ? `${plural(behind)} behind` : "up to date" });
  });
  return bands;
}

function band(b) {
  const node = el("button", b.bad ? "band bad" : "band", el("b", "", b.name, b.pieces || b.count ? ` ${b.count ?? b.pieces.length}` : ""), b.note ? el("span", "detail", b.note) : null);
  node.type = "button";
  node.dataset.key = node.dataset.show = b.key;
  node.style.height = `${b.height}px`;
  node.setAttribute("aria-pressed", String(b.key === view.show && !matcher(view.find)));
  return node;
}

let data, reached = 0, drawn = [], plan, arrived = false;

// follow goes after the work that a link has open, if it has moved on since.
function follow(upper) {
  const has = s => s.pieces.some(p => view.open.has(`piece ${p.name}`)), here = upper.find(s => s.key === view.show);
  if (here && !view.find && !has(here)) view.show = upper.find(has)?.key ?? view.show;
}

// drawWork draws the river of all work and the list beside it.
function drawWork(bad) {
  const pieces = piecesOf(data);
  // Where work stops is only there if some did, or if people were looking at it.
  const upper = data.queue ? stretches(data, pieces).filter(s => !s.side || s.pieces.length || s.key === view.show) : [], bands = [...upper, ...branchBands(data)];
  // What people look at stays, whatever happens in it.
  if (!view.show) start(!bad && pieces.some(p => ["ready", "held", "checking"].includes(p.state)) ? "line" : "main");
  if (!arrived) follow(upper);
  if (!["promote", "events"].includes(view.show) && !bands.some(b => b.key === view.show)) view.show = "main";
  $("work").hidden = false;
  put($("asks"), asks([...needs(data, pieces), ...ready(data)], bad));

  const eventful = view.show === "events", matches = upper.length && !eventful ? matcher(view.find) : null, stretch = upper.find(s => s.key === view.show);
  plan = layout($("flow").clientWidth, bands);
  put($("bands"), plan.bands.map(band));
  drawFlow($("dots"), plan, matches);

  const promoting = !matches && view.show === "promote";
  $("tools").hidden = !pieces.length && !eventful || promoting;
  $("find").placeholder = eventful ? "Find events" : "Find work";
  $("events").setAttribute("aria-pressed", String(eventful));
  if (eventful) events.look(draw);
  $("by").hidden = !matches && !stretch;
  put($("list"), eventful ? events.draw() : promoting ? viewPromotion(data) : matches ? listMatches(upper, matches, view.by) : stretch ? listStretch(data, stretch, pieces, view.by) : []);
  const history = !matches && !stretch && !promoting && !eventful;
  $("river").hidden = !history;
  drawn = history ? rows(data, view.unfold) : [];
  if (!history) return;
  put($("rows"), drawn.map(row));
  drawRiver($("water"), $("rows"), drawn);
}

function draw() {
  $("fresh").textContent = !reached ? "Loading"
    : since(reached) > 40 ? `Lost touch with trib serve ${age(since(reached))} ago` : "Live";
  if (!data) return;
  $("problem").hidden = !data.problem;
  $("problem").textContent = data.problem ?? "";
  if (!data.stages) return;
  document.title = `${data.stages.some(troubled) || data.queue?.stopped ? "✕ " : ""}${data.repo} · trib`;
  $("repo").textContent = data.repo;
  const h = headline(data);
  $("state").className = h.bad ? "bad" : "";
  put($("state"), [el("h2", "", h.title), h.text ? el("p", "", h.text) : null]);
  colorLevels($("work"), data.stages);
  drawWork(h.bad);
  put($("times"), times(data));
  $("more").hidden = !$("times").children.length;
  if (arrived) return;
  arrived = true;
  const opened = [...view.open].find(key => key.startsWith("piece "));
  if (opened) reveal(opened.slice(6));
  revealStage();
}

$("rows").addEventListener("click", e => {
  const key = e.target.closest("[data-fold]")?.dataset.fold;
  if (key == null) return;
  if (!view.unfold.delete(key)) view.unfold.add(key);
  save();
  draw();
});
new ResizeObserver(() => { if (drawn.length) drawRiver($("water"), $("rows"), drawn); }).observe($("rows"));
let width = 0;
new ResizeObserver(() => {
  if (width !== $("flow").clientWidth && plan) draw();
  width = $("flow").clientWidth;
}).observe($("flow"));

// fill puts the view in the fields.
function fill() {
  $("find").value = view.find;
  $("by").value = view.by;
  if ($("by").selectedIndex < 0) $("by").value = view.by = "";
  $("more").open = view.open.has("times");
}

// reveal opens a piece of work in the list, and all that it is in. It says whether it is there.
function reveal(name) {
  const piece = [...$("list").querySelectorAll("details")].find(d => d.dataset.key === `piece ${name}`);
  for (let d = piece; d && d !== $("list"); d = d.parentElement) {
    if (!d.matches("details")) continue;
    d.open = true;
    view.open.add(d.dataset.key);
  }
  piece?.scrollIntoView({ block: "nearest" });
  return piece != null;
}

function revealStage() {
  if (view.show.startsWith("stage ")) [...$("rows").children][drawn.findIndex(r => r.stage === view.show.slice(6))]?.scrollIntoView({ block: "nearest" });
}

// show lists another stretch, and one piece of work in it if that is given.
function show(key, name, stage) {
  go(key, stage);
  fill();
  draw();
  if (name && reveal(name)) save();
  // On a narrow screen the list is below the river.
  else if ($("pane").offsetTop > $("flow").offsetTop + $("flow").offsetHeight / 2) $("pane").scrollIntoView({ block: "start" });
}

// under returns the dot that a mouse is on.
function under(e) {
  if (!plan || e.pointerType !== "mouse") return null;
  const box = $("flow").getBoundingClientRect(), x = e.clientX - box.left, y = e.clientY - box.top;
  return plan.dots.find(d => Math.hypot(d.x - x, d.y - y) < 7);
}

// drawPromotion also puts the commit in the address, so that a link stays about that one.
function drawPromotion() {
  if (view.show === "promote" && shownCommit()) {
    view.commit = shownCommit();
    save();
  }
  draw();
}

$("work").addEventListener("click", e => {
  const promote = e.target.closest("[data-promote]")?.dataset.promote, what = e.target.closest("[data-act]")?.dataset.act;
  if (what) return void act(what);
  if (promote) {
    openPromotion(promote, null, drawPromotion);
    return show("promote", null, promote);
  }
  const to = e.target.closest("[data-show]")?.dataset;
  if (!to) return;
  const dot = under(e);
  show(to.show, to.piece ?? (dot && dot.piece.state !== "out" ? dot.piece.name : null));
  revealStage();
});
$("flow").addEventListener("pointermove", e => {
  const dot = under(e), tip = $("tip");
  tip.hidden = !dot;
  if (!dot) return;
  tip.textContent = `${dot.piece.title}, ${dot.piece.author}`;
  tip.style.left = `${Math.max(0, Math.min(dot.x + 10, $("flow").clientWidth - tip.offsetWidth))}px`;
  tip.style.top = `${dot.y + 12}px`;
});
$("flow").addEventListener("pointerleave", () => { $("tip").hidden = true; });
$("find").addEventListener("input", () => {
  // The back button undoes a search, not each letter of it.
  const step = !view.find;
  view.find = $("find").value;
  save(step);
  draw();
});
$("by").addEventListener("change", () => {
  view.by = $("by").value;
  save(true);
  draw();
});
// This event doesn't bubble.
document.addEventListener("toggle", e => {
  const key = e.target.dataset?.key;
  if (key == null) return;
  if (e.target.open) view.open.add(key);
  else view.open.delete(key);
  save();
}, true);
$("list").addEventListener("change", e => {
  if (e.target.id !== "choice") return;
  view.commit = e.target.value;
  save(true);
  openPromotion(view.stage, view.commit, drawPromotion);
});

$("events").addEventListener("click", () => show(view.show === "events" ? "main" : "events"));
$("list").addEventListener("click", e => {
  const act = e.target.closest("[data-events]")?.dataset.events;
  if (act) events[act](draw);
});

// listen lets trib serve say when there is something new. The browser connects again by
// itself, unless it was told not to.
let told = 0;
function listen() {
  const live = new EventSource("live");
  const on = (kind, act) => live.addEventListener(kind, e => {
    told = reached = Date.now();
    act?.(e.data);
    draw();
  });
  on("status", text => { data = JSON.parse(text); });
  on("happened", text => events.happened(JSON.parse(text)));
  on("ping");
  live.addEventListener("open", () => events.fresh(draw));
  live.addEventListener("error", () => {
    if (live.readyState === EventSource.CLOSED) setTimeout(listen, 30_000);
  });
}

// poll asks for news, but only while nobody says when there is some.
async function poll() {
  if (since(told) < 40) {
    draw();
    return void setTimeout(poll, 3000);
  }
  if (told) events.fresh(draw);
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

// arrive shows what the address says.
function arrive() {
  read();
  fill();
  if (view.show === "promote") openPromotion(view.stage, view.commit || null, drawPromotion);
  draw();
}

addEventListener("popstate", arrive);
arrive();
poll();
listen();
