// Draws status.json. Everything in it came from someone's commit, so it only
// ever goes on the page as text.
import * as events from "./events.js";
import { checksText, drawFlow, layout } from "./flow.js";
import { isWeb, listMatches, listStretch, matcher, more } from "./lists.js";
import { act, open as openPromotion, ready, shownCommit, underWay, view as viewPromotion } from "./promote.js";
import { logLine, logOf, shows } from "./log.js";
import { colorLevels, drawRiver } from "./river.js";
import { gateOf, headline, rows, troubled } from "./rows.js";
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
  const env = data.stages.find(s => s.name === stage).environment;
  const b = el("button", "fold", env.ready ? `Review ${plural(env.newer, "change")}` : "Review releases");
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
  const picked = r.commits?.some(c => `commit ${c.sha}` === view.show);
  return el("div", `row${r.bad ? " bad" : ""}${picked ? " picked" : ""}`, el("div", "body",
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

function asks(all) {
  if (!all.length) return [];
  const rest = all.slice(asksAtFirst());
  return [el("h2", "", `Needs attention · ${all.length}`,
    all.length > 1 && all.some(n => n.piece?.above.length) ? el("span", "detail", " biggest blocker first") : null),
  el("ul", "", ...all.slice(0, asksAtFirst()).map(ask)),
  rest.length ? more("asks", `Show ${rest.length} more`, el("ul", "", ...rest.map(ask))) : null];
}

// A running deployment can be ahead of the last verified commit.
function stageButton(s, gate) {
  const env = s.environment, active = env && underWay(data, s);
  const sha = env ? env.running : s.tagged, behind = env ? env.behind : s.behind;
  const failed = troubled(s), passed = s.state === "passed" && sha && sha === s.tagged;
  const tone = failed ? "failure" : active || s.state === "checking" ? "moving" : passed ? "verified" : "waiting";
  const status = failed ? ({ stuck: "Blocked", quiet: "Quiet" }[s.state] ?? "Failed")
    : active ? "Deploying" : s.state === "checking" ? "Checking" : passed ? "Passed" : "Waiting";
  const target = active?.commit || (s.state === "checking" && s.target);
  const ref = sha ? short(sha) : env ? "Unknown" : "Unverified";
  const b = el("button", tone, el("b", "", s.name),
    el("span", "status", status), el("span", "sha", ref, target && target !== sha ? ` → ${short(target)}` : ""),
    el("span", "detail", sha && behind ? `${behind} behind` : env && sha ? "Running" : ""));
  b.type = "button";
  b.dataset.key = `summary ${s.name}`;
  b.dataset.show = gate ? "main" : `stage ${s.name}`;
  b.setAttribute("aria-pressed", String(!view.find && view.show === b.dataset.show));
  return b;
}

function band(b) {
  const node = el("button", b.bad ? "band bad" : "band", el("b", "", b.name, ` ${b.pieces.length}`), b.note ? el("span", "detail", b.note) : null);
  node.type = "button";
  node.dataset.key = node.dataset.show = b.key;
  node.style.height = `${b.height}px`;
  node.setAttribute("aria-pressed", String(b.key === view.show && !matcher(view.find)));
  return node;
}

let data, reached = 0, drawn = [], plan, arrived = false;
let spotted = 0; // the number of the event that someone picked

// pickedOf returns what the events are about, if that isn't everything.
function pickedOf(matches) {
  const piece = [...view.open].findLast(key => key.startsWith("piece "));
  if (piece) return { work: piece.slice(6) };
  if (matches) return {};
  if (view.show === "promote") return { stage: view.stage };
  const [, kind, name] = view.show.match(/^(stage|commit) (.*)/) ?? [];
  return kind ? { [kind]: name } : {};
}

// spotOf says where in the river the event is that someone picked: on a line of the
// branch, or on a piece of work that hasn't landed.
function spotOf(log, pieces) {
  const e = events.numbered(spotted);
  if (!e) return null;
  const lineOf = sha => {
    const i = sha ? data.commits.findIndex(c => c.sha === sha) : -1;
    return i < 0 ? null : log.find(l => i >= l.from && i <= l.to);
  };
  const line = lineOf(e.commit) ?? lineOf(events.landing(e)), piece = line ? null : pieces.find(p => p.name === e.branch);
  return { n: e.n, line, piece, found: Boolean(line || piece) };
}

// follow goes after the work that a link has open, if it has moved on since.
function follow(upper) {
  const has = s => s.pieces.some(p => view.open.has(`piece ${p.name}`)), here = upper.find(s => s.key === view.show);
  if (here && !view.find && !has(here)) view.show = upper.find(has)?.key ?? view.show;
}

// drawWork draws the river of all work and the list beside it.
function drawWork(bad) {
  const pieces = piecesOf(data);
  // Where work stops is only there if some did, or if people were looking at it.
  const upper = data.queue ? stretches(data, pieces).filter(s => !s.side || s.pieces.length || s.key === view.show) : [], log = logOf(data);
  // What people look at stays, whatever happens in it.
  if (!view.show) start(bad ? "main" : "events");
  if (!arrived) follow(upper);
  if (!["promote", "events"].includes(view.show) && !upper.some(b => b.key === view.show) && !shows(log, view.show)) view.show = "main";
  const counts = upper.filter(b => b.pieces.length).map(b => `${b.pieces.length} ${b.name.toLowerCase()}`);
  $("counts").textContent = counts.join(" · ");
  const gate = gateOf(data);
  put($("stages"), data.stages.map(s => s.name === gate?.name ? stageButton(gate, true) : stageButton(s, false)));
  $("work").hidden = false;
  put($("asks"), asks([...needs(data, pieces), ...ready(data)]));

  const matches = upper.length ? matcher(view.find) : null, stretch = upper.find(s => s.key === view.show);
  const about = pickedOf(matches);
  events.look(about, draw);
  $("about").textContent = about.work ? `about “${pieces.find(p => p.name === about.work)?.title ?? about.work}”`
    : about.commit ? `about ${short(about.commit)}` : about.stage ? `of ${about.stage}` : view.find.trim() ? `with “${view.find.trim()}”` : "";
  const spot = spotOf(log, pieces);
  plan = layout($("flow").clientWidth, upper);
  put($("bands"), plan.bands.map(band));
  put($("log"), log.map(line => logLine(line, matches ? null : view.show, line === spot?.line)));
  // How high a line is depends on its text.
  plan.log = log.map((line, i) => ({ ...line, y: $("log").offsetTop + $("log").children[i].offsetTop, height: $("log").children[i].offsetHeight }));
  drawFlow($("dots"), $("names"), plan, spot?.piece ? p => p === spot.piece : matches, p => view.open.has(`piece ${p.name}`));

  const promoting = !matches && view.show === "promote";
  const nothing = !matches && view.show === "events";
  $("work").classList.toggle("picked", !nothing);
  $("pane").hidden = nothing;
  $("by").hidden = !matches && !stretch;
  put($("happened"), events.draw(spot));
  $("raise").textContent = view.open.has("events") ? "Show less" : "Show more";
  document.documentElement.classList.toggle("raised", view.open.has("events"));
  put($("list"), nothing ? [] : promoting ? viewPromotion(data) : matches ? listMatches(upper, matches, view.by) : stretch ? listStretch(data, stretch, pieces, view.by) : []);
  const history = !matches && !stretch && !promoting && !nothing;
  $("river").hidden = !history;
  drawn = history ? rows(data, view.unfold) : [];
  if (!history) return;
  put($("rows"), drawn.map(row));
  drawRiver($("water"), $("rows"), drawn);
}

// pin keeps the river in sight while people read what is beside it, or its lower end if it
// is higher than the window.
function pin() {
  $("flow").style.top = `${Math.min(16, innerHeight - $("flow").offsetHeight - 16)}px`;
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
  revealRow();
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
  pin();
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

function revealRow() {
  const at = drawn.findIndex(r => r.stage ? `stage ${r.stage}` === view.show : r.commits?.some(c => `commit ${c.sha}` === view.show));
  $("rows").children[at]?.scrollIntoView({ block: "nearest" });
}

// show lists another stretch, and one piece of work in it if that is given.
function show(key, name, stage) {
  spotted = 0;
  go(key, stage);
  fill();
  draw();
  if (name && reveal(name)) {
    save();
    draw(); // the events are about that one now
  }
  // On a narrow screen the list is below the river.
  else if (key !== "events" && $("pane").offsetTop > $("flow").offsetTop + $("flow").offsetHeight / 2) $("pane").scrollIntoView({ block: "start" });
}

// under returns the dot that a mouse is on.
function under(e) {
  if (!plan || e.pointerType !== "mouse") return null;
  const box = $("flow").getBoundingClientRect(), x = e.clientX - box.left, y = e.clientY - box.top;
  return plan.dots.find(d => Math.hypot(d.x - x, d.y - y) < 9);
}

// drawPromotion also puts the commit in the address, so that a link stays about that one.
function drawPromotion() {
  if (view.show === "promote" && shownCommit()) {
    view.commit = shownCommit();
    save();
  }
  draw();
}

$("stages").addEventListener("click", e => {
  const key = e.target.closest("button")?.dataset.show;
  if (!key) return;
  show(key === view.show && !view.find ? "events" : key);
  revealRow();
});
$("work").addEventListener("click", e => {
  const promote = e.target.closest("[data-promote]")?.dataset.promote, what = e.target.closest("[data-act]")?.dataset.act;
  if (what) return void act(what);
  if (promote) {
    openPromotion(promote, null, drawPromotion);
    return show("promote", null, promote);
  }
  const to = e.target.closest("[data-show]")?.dataset;
  if (!to) return;
  const name = to.piece ?? under(e)?.piece.name;
  // Picking the same again lets go of it.
  const again = to.show === view.show && !view.find && $("flow").contains(e.target) && (!name || view.open.has(`piece ${name}`));
  if (again) show("events");
  else show(to.show, name);
  revealRow();
});
$("flow").addEventListener("pointermove", e => {
  const dot = under(e), tip = $("tip");
  tip.hidden = !dot;
  if (!dot) return;
  const p = dot.piece;
  tip.replaceChildren(el("b", "", p.title), el("span", "", [`${p.author}, ${age(since(p.at))} ago`, p.trouble, checksText(p), p.lines ? `${plural(p.lines, "line")} changed` : ""].filter(Boolean).join(" · ")));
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
  if (e.target.open === view.open.has(key)) return;
  if (e.target.open) view.open.add(key);
  else view.open.delete(key);
  save();
  if (key.startsWith("piece ")) draw(); // the events are about that one
}, true);
$("list").addEventListener("change", e => {
  if (e.target.id !== "choice") return;
  view.commit = e.target.value;
  save(true);
  openPromotion(view.stage, view.commit, drawPromotion);
});

$("close").addEventListener("click", () => show("events"));
$("raise").addEventListener("click", () => {
  if (!view.open.delete("events")) view.open.add("events");
  save();
  draw();
});
$("happened").addEventListener("click", e => {
  const act = e.target.closest("[data-events]")?.dataset.events, n = Number(e.target.closest("[data-event]")?.dataset.event);
  if (act) return void events[act](draw);
  if (!n || e.target.closest("ol")) return;
  // Something with steps opens and closes with it.
  const entry = e.target.closest("details");
  spotted = entry ? entry.open ? 0 : n : spotted === n ? 0 : n;
  draw();
  const at = $("log").querySelector(".spotted") ?? $("dots").querySelector(".pip:not(.dim)");
  if (spotted) at?.scrollIntoView({ block: "nearest" });
});
addEventListener("resize", pin);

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
