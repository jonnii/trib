// Draws status.json. Everything in it came from someone's commit, so it only
// ever goes on the page as text.
import * as environments from "./environments.js";
import * as events from "./events.js";
import { listMatches, listStretch, matcher, overview } from "./lists.js";
import { act, offers, open as openPromotion, shownCommit, view as viewPromotion } from "./promote.js";
import { strandedFixes } from "./hotfixes.js";
import { logOf, shows } from "./log.js";
import * as output from "./output.js";
import * as away from "./away.js";
import * as behind from "./behind.js";
import * as releases from "./releases.js";
import * as groups from "./groups.js";
import { dialsOf } from "./dials.js";
import { dials as drawDials, explain } from "./parts/dials.js";
import { headline as drawHeadline } from "./parts/headline.js";
import { askedShort, asks, offered, offeredShort, put, releasesLine, row, times } from "./parts.js";
import { drawStream, tipOf, upperOf } from "./stream.js";
import { explain as explainPlace, view as viewWorkers, viewOne, workerOf } from "./workers.js";
import { colorLevels, drawRiver } from "./river.js";
import { headline, rows, troubled } from "./rows.js";
import { go, read, save, start, view } from "./view.js";
import { closedOf, needs, piecesOf } from "./work.js";
import { age, el, personOf, short, since } from "./words.js";

const $ = id => document.getElementById(id);
let data, reached = 0, drawn = [], plan, arrived = false;
let spotted = 0; // the number of the event that someone picked

// pickedOf returns what the events are about, if that isn't everything.
function pickedOf(matches) {
  const piece = [...view.open].findLast(key => key.startsWith("piece "));
  if (piece) return { work: piece.slice(6) };
  if (matches) return {};
  if (view.show === "promote") return { stage: view.stage };
  const [, kind, name] = view.show.match(/^(stage|commit|run) (.*)/) ?? [];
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

const mobile = matchMedia("(max-width: 899px)");
let opener, cursor = "";

// On phones only the sheet takes input. Search results stay beside the search field.
function sheet(open) {
  const pane = $("pane");
  if (open === pane.classList.contains("sheet")) return;
  pane.classList.toggle("sheet", open);
  (open ? pane : $("work")).append($("events"));
  for (const n of document.querySelectorAll("header, main > :not(#work), #work > :not(#pane)")) n.inert = open;
  if (open) {
    opener = document.activeElement;
    pane.setAttribute("role", "dialog");
    pane.setAttribute("aria-modal", "true");
    $("close").focus({ preventScroll: true });
  } else {
    pane.removeAttribute("role");
    pane.removeAttribute("aria-modal");
    // What led here may have been drawn again since.
    const again = opener?.isConnected ? opener : [...document.querySelectorAll("[data-key]")].find(n => n.dataset.key === opener?.dataset.key);
    again?.focus({ preventScroll: true });
  }
}

// Keep a followed branch visible as it moves, even when another selection is open.
function tracking(upper) {
  if (!view.track) return [];
  const band = upper.find(b => b.pieces.some(p => p.name === view.track));
  const landed = data.queue?.landed?.find(l => l.branch === view.track);
  const note = band?.name ?? (landed ? `Landed · ${short(landed.commit)}` : "No recent activity");
  const link = el("button", "fold", `Following ${view.track} · ${note}`);
  link.type = "button";
  link.dataset.key = "following";
  if (band) {
    link.dataset.show = band.key;
    link.dataset.piece = view.track;
  } else if (landed) link.dataset.show = `commit ${landed.commit}`;
  else link.disabled = true;
  const stop = el("button", "fold", "Stop following");
  stop.type = "button";
  stop.dataset.key = "stop";
  stop.dataset.track = view.track;
  return [link, stop];
}

// drawNames lets people choose whose work stands out, from all who have some on the page.
function drawNames(pieces) {
  const names = [...new Set([...pieces, ...data.commits].map(personOf).filter(Boolean))].sort((a, b) => a.localeCompare(b));
  if (view.me && !names.includes(view.me)) names.unshift(view.me);
  const all = ["", ...names], select = $("me");
  if (document.activeElement !== select && all.join("\n") !== [...select.options].map(o => o.value).join("\n"))
    select.replaceChildren(new Option("Highlight my work", ""), ...names.map(n => new Option(`Highlight ${n}`, n)));
  select.value = view.me;
}

const stackOf = piece => p => p === piece || piece.group != null && p.group === piece.group;

// drawWork draws the river of all work and the list beside it.
function drawWork(bad, measured) {
  const at = cursor; // drawing the stretches again takes the focus from them for a moment
  const pieces = piecesOf(data);
  const upper = upperOf(data, pieces, view.show), checking = upper.find(s => s.key === "checking");
  // What people look at stays, whatever happens in it.
  // On a phone that would cover the headline.
  if (!view.show) start(bad && !mobile.matches ? "main" : "events");
  // What it is grouped by is a list of its own on a phone. Elsewhere it is there unless something is picked.
  if (view.show === "groups" && (!view.by || !mobile.matches)) view.show = "events";
  const by = view.by ? groups.groupsFor(data, pieces, view.by) : [], sorted = Boolean(view.by) && !view.find.trim() && view.show === (mobile.matches ? "groups" : "events");
  const group = sorted ? groups.openedOf(by) : null, log = logOf(data, view.me, group?.commits);
  if (view.show === "workers" && checking) view.show = "checking"; // older links
  follow(upper);
  away.follow(view.show, draw);
  if (view.show === "away" && !away.since()) view.show = "events"; // somebody else's link
  const running = view.show.startsWith("run "); // a landing run is one of the events
  if (view.show === "needs" && !mobile.matches) view.show = "events"; // all of it is there already
  const hasEnvironments = data.stages.some(s => s.environment);
  if (!hasEnvironments && view.show === "environments") view.show = "events";
  if (!["environments", "promote", "events", "needs", "away", "groups"].includes(view.show) && !running && !output.tapeOf(view.show) && !releases.stageOf(data, view.show) && !workerOf(view.show) && !measured.some(d => d.key === behind.dialOf(view.show)) && !upper.some(b => b.key === view.show) && !shows(log, view.show) && !data.commits.some(c => view.show === `commit ${c.sha}`) && !data.stages.some(s => view.show === `stage ${s.name}`)) view.show = "main";
  put($("tracking"), tracking(upper));
  $("work").hidden = false;
  const stranded = strandedFixes(data);
  const wanted = [...stranded, ...needs(data, pieces.filter(p => !stranded.some(f => f.branch === p.name)))];
  // Clear transient highlights before put compares the old rows to their replacements.
  const hovered = !$("tip").hidden && $("flow").matches(":hover") && pointed?.name;
  point();
  const matches = upper.length ? matcher(view.find) : null, stretch = upper.find(s => s.key === view.show);
  const showingEnvironments = view.show === "environments" && !matches;
  $("environments").hidden = !hasEnvironments;
  $("environments").setAttribute("aria-expanded", String(showingEnvironments));
  // On a phone both are lines to leave room for the river.
  put($("offers"), showingEnvironments ? [] : offers(data).map(mobile.matches ? offeredShort : offered));
  put($("released"), mobile.matches ? data.stages.filter(s => s.environment?.deploys).map(s => releasesLine(s.name)) : []);
  put($("asks"), mobile.matches ? askedShort(wanted) : asks(wanted));
  put($("away"), away.summary(data));

  const about = pickedOf(matches);
  events.look(about, draw);
  $("about").textContent = about.work ? `about “${pieces.find(p => p.name === about.work)?.title ?? about.work}”`
    : about.commit ? `about ${short(about.commit)}` : about.run ? "about one landing run" : about.stage ? `of ${about.stage}` : view.find.trim() ? `with “${view.find.trim()}”` : "";
  const spot = spotOf(log, pieces);
  const selected = pieces.find(p => p.name === about.work);
  plan = drawStream({ flow: $("flow"), dots: $("dots"), bands: $("bands"), log: $("log"), heads: $("heads") }, data, upper, log, { chosen: matches ? null : view.show, spotted: spot?.line,
    lit: spot?.piece ? p => p === spot.piece : selected ? stackOf(selected) : group ? p => group.pieces.includes(p) : matches, lanes: groups.lanesOf(by, view.by) });
  drawNames(pieces);

  const promoting = !matches && view.show === "promote", needing = !matches && view.show === "needs", missed = !matches && view.show === "away";
  const nothing = !matches && (view.show === "events" || running);
  $("work").classList.toggle("picked", !nothing);
  const all = sorted ? groups.listOf(by, view.by, data) : nothing && !running && !mobile.matches ? overview(upper, pieces, new Set(wanted.map(n => n.piece))) : [];
  $("pane").hidden = nothing && !all.length;
  $("close").hidden = nothing;
  sheet(mobile.matches && !nothing && !matches);
  put($("happened"), events.draw(spot));
  $("raise").textContent = view.open.has("events") ? "Show less" : "All events";
  document.documentElement.classList.toggle("raised", view.open.has("events"));
  const dial = matches ? "" : behind.dialOf(view.show);
  behind.follow(dial, data, draw);
  const released = matches ? "" : releases.stageOf(data, view.show);
  releases.follow(released, data, draw);
  const worker = matches ? "" : workerOf(view.show);
  const content = showingEnvironments ? environments.view(data) : released ? releases.view(released) : worker ? viewOne(data, worker) : dial ? behind.view(data, dial) : missed ? away.view(data) : promoting ? viewPromotion(data) : needing ? wanted.length ? asks(wanted, true) : [el("p", "none", "Nothing needs anybody right now.")] : matches ? listMatches([...upper, { key: "closed", name: "Closed pull requests", pieces: closedOf(pieces) }], matches, view.by)
    : stretch ? [...listStretch(data, stretch, pieces, view.by), ...stretch.places ? viewWorkers(data) : []] : all;
  put($("list"), content);
  cursor = at;
  if (cursor) tip(plan.dots.find(d => d.piece.name === cursor && d.band === document.activeElement.dataset.show));
  else if (hovered) tip(plan.dots.find(d => d.name === hovered));
  else pointFromList();
  output.follow(matches ? "" : output.tapeOf(view.show), draw);
  output.draw($("output"), data);
  const history = !showingEnvironments && !matches && !stretch && !promoting && !needing && !missed && !sorted && !nothing && !dial && !released && !worker && !output.tapeOf(view.show);
  $("river").hidden = !history;
  drawn = history ? rows(data, view.unfold) : [];
  if (!history) return;
  $("river").classList.toggle("beside", drawn.some(r => r.lane > 0 || r.shape === "quarantine"));
  put($("rows"), drawn.map(r => row(data, r)));
  drawRiver($("water"), $("rows"), drawn);
}

// pin keeps the river in sight while people read what is beside it, or its lower end if it
// is higher than the window. On a phone nothing is beside it.
function pin() {
  $("flow").style.top = mobile.matches ? "" : `${Math.min(16, innerHeight - $("flow").offsetHeight - 16)}px`;
}

// showProjects lists the other projects of a trib host, once.
let listed = false;
async function showProjects() {
  if (listed) return;
  listed = true;
  $("hosted").hidden = false;
  try {
    const reply = await fetch("../../projects.json");
    if (!reply.ok) throw new Error(reply.status);
    const here = decodeURIComponent(location.pathname.split("/").at(-2));
    $("project").replaceChildren(...(await reply.json()).map(p => new Option(p.name, p.name, false, p.name === here)));
  } catch (err) {
    $("project").hidden = true;
    console.warn("trib: no list of projects:", err);
  }
}
$("project").addEventListener("change", e => { location.href = `../${encodeURIComponent(e.target.value)}/`; });

function draw() {
  $("fresh").textContent = !reached ? "Loading"
    : since(reached) > 40 ? `Lost touch with trib serve ${age(since(reached))} ago` : "Live";
  if (!data) return;
  // The view is in the address, so a reload keeps it. People choose when, because they may
  // be in the middle of something.
  $("outdated").hidden = !data.page || data.page === document.documentElement.dataset.version;
  $("problem").hidden = !data.problem;
  $("problem").textContent = data.problem ?? "";
  if (data.hosted) showProjects();
  if (!data.stages) return;
  document.title = `${data.stages.some(troubled) || data.queue?.stopped ? "✕ " : ""}${data.repo} · trib`;
  $("repo").textContent = data.repo;
  const h = headline(data);
  $("state").className = h.bad ? "bad" : "";
  put($("state"), drawHeadline(h));
  const measured = dialsOf(data);
  colorLevels($("work"), data.stages);
  put($("dials"), drawDials(measured, behind.dialOf(view.show), h.dial));
  drawWork(h.bad && !h.dial, measured);
  explained();
  put($("times"), measured.length ? [] : times(data)); // it is behind the dials
  $("more").hidden = !$("times").children.length;
  if (arrived) return;
  arrived = true;
  const opened = [...view.open].find(key => key.startsWith("piece "));
  if (opened) reveal(opened.slice(6));
  revealRow();
}

$("rows").addEventListener("click", e => {
  const key = e.target.closest("[data-fold]")?.dataset.fold;
  if (key == null) {
    // The list stays where it is. Picking the same again closes it.
    const to = e.target.closest("[data-show]")?.dataset.show;
    if (!to) return;
    e.stopPropagation();
    spotted = 0;
    go(to === view.show ? "main" : to);
    return draw();
  }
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
  $("key").open = view.open.has("key");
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
  const at = drawn.findIndex(r => r.stages?.some(s => `stage ${s.name}` === view.show) || r.commits?.some(c => `commit ${c.sha}` === view.show));
  $("rows").children[at]?.scrollIntoView({ block: "nearest" });
}

// show lists another stretch, and one piece of work in it if that is given.
function show(key, name, stage) {
  spotted = 0;
  go(key, stage);
  if (key.startsWith("run ")) { // the rest of the events makes way for it
    view.open.add(`event ${key}`).add("events");
    save();
  }
  fill();
  draw();
  $("pane").scrollTop = 0;
  if (name && reveal(name)) { save(); draw(); }
  // Bring details into view if they start well below the top of the river.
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

// Dials and the squares of workers explain themselves to whoever points at one. So do dials to
// whoever gets there by keyboard. A finger opens them.
let explaining = "";
function explained(key = explaining) {
  const tip = $("explain"), d = key && dialsOf(data).find(o => `dial ${o.key}` === key);
  const node = d ? $("dials").querySelector(`[data-key="${key}"]`) : key && [...$("bands").querySelectorAll("[data-tip]")].find(n => n.dataset.tip === key);
  const says = !node ? null : d ? explain(d) : explainPlace(data, key);
  explaining = says ? key : "";
  tip.hidden = !says;
  if (!says) return;
  put(tip, says);
  // Beside the squares, so that the others stay in sight.
  const beside = d ? null : node.parentElement.getBoundingClientRect();
  const box = node.getBoundingClientRect(), end = $("dials").getBoundingClientRect().right;
  tip.style.left = `${scrollX + Math.max(16, Math.min(beside ? beside.right + 12 : box.left, end - tip.offsetWidth))}px`;
  tip.style.top = `${scrollY + (beside ? box.top - 8 : box.bottom + 8)}px`;
}
const placeAt = e => e.target.closest("[data-tip]")?.dataset.tip ?? "";
$("bands").addEventListener("pointerover", e => { if (e.pointerType === "mouse") explained(placeAt(e)); });
$("bands").addEventListener("pointerleave", () => explained(""));
const dialAt = e => e.target.closest(".dial")?.dataset.key ?? "";
$("dials").addEventListener("pointerover", e => { if (e.pointerType === "mouse") explained(dialAt(e)); });
$("dials").addEventListener("pointerleave", () => explained(""));
$("dials").addEventListener("focusin", e => { if (e.target.matches(":focus-visible")) explained(dialAt(e)); });
$("dials").addEventListener("focusout", () => explained(""));
addEventListener("keydown", e => { if (e.key === "Escape") explained(""); });

// Picking the same again lets go of it.
$("dials").addEventListener("click", e => {
  const to = e.target.closest("[data-show]")?.dataset.show;
  if (!to) return;
  explained("");
  show(to === view.show && !view.find ? "events" : to);
  if (view.show === to && !mobile.matches) $("pane").scrollIntoView({ block: "nearest" });
});
$("away").addEventListener("click", e => {
  const act = e.target.closest("[data-away]")?.dataset.away;
  if (act === "all") return show("away");
  if (act !== "hide") return;
  away.seen();
  draw();
});
document.addEventListener("visibilitychange", draw);
$("tracking").addEventListener("click", e => {
  const to = e.target.closest("[data-show]")?.dataset;
  if (to) { show(to.show, to.piece); revealRow(); }
});
document.addEventListener("click", e => {
  const track = e.target.closest("[data-track]")?.dataset.track;
  if (!track) return;
  view.track = view.track === track ? "" : track;
  save();
  draw();
});
$("work").addEventListener("click", e => {
  const { promote, commit } = e.target.closest("[data-promote]")?.dataset ?? {}, what = e.target.closest("[data-act]")?.dataset.act;
  if (what) return void act(what);
  const wanted = e.target.closest("[data-release]")?.dataset.release;
  if (wanted) return void releases.act(wanted, draw);
  if (promote) {
    openPromotion(promote, commit ?? null, drawPromotion);
    return show("promote", null, promote);
  }
  const to = e.target.closest("[data-show]")?.dataset;
  if (!to) return;
  // A square is too small for a finger, which gets the list of all workers instead.
  const place = matchMedia("(hover: hover)").matches && !mobile.matches ? workerOf(placeAt(e)) && placeAt(e) : "";
  explained("");
  if (place) return show(place === view.show && !view.find ? "events" : place);
  const name = to.piece ?? under(e)?.piece.name;
  tip();
  // Picking the same again lets go of it.
  const again = to.show === view.show && !view.find && ($("flow").contains(e.target) || to.show === "environments") && (!name || view.open.has(`piece ${name}`));
  if (again) show("events");
  else show(to.show, name);
  revealRow();
});
// A branch can appear in several lists. Pointing at it in either view finds it in the other.
let pointed;
function point(dot) {
  if (dot === pointed) return;
  pointed = dot;
  for (const n of $("work").querySelectorAll(".pointed")) n.classList.remove("pointed");
  if (!dot) return;
  dot.node.classList.add("pointed");
  const related = stackOf(dot.piece);
  for (const t of plan.ties) if (related(t.a)) t.node.classList.add("pointed");
  for (const row of $("work").querySelectorAll("[data-work]")) {
    if (row.dataset.work === dot.piece.name) row.classList.add("pointed");
  }
}

function pointFromList() {
  const row = $("work").querySelector("[data-work]:hover") ?? $("work").querySelector("[data-work]:focus-visible");
  $("tip").hidden = true;
  point(row ? plan.dots.find(d => d.name === row.dataset.work) : undefined);
}
for (const type of ["pointerover", "pointerout", "focusin", "focusout"]) {
  $("work").addEventListener(type, e => {
    if (e.target.closest("[data-work]") && e.pointerType !== "touch") pointFromList();
  });
}

function tip(dot) {
  const tip = $("tip");
  tip.hidden = !dot;
  point(dot);
  if (!dot) { cursor = ""; return; }
  tip.replaceChildren(...tipOf(dot, plan));
  tip.style.left = `${Math.max(0, Math.min(dot.x + 10, $("flow").clientWidth - tip.offsetWidth))}px`;
  tip.style.top = `${dot.y + 12}px`;
}
$("flow").addEventListener("pointermove", e => { cursor = ""; tip(under(e)); });
$("flow").addEventListener("pointerleave", () => { if (!cursor) tip(); });
// A lane leads to its group in the list. Picking the same again lets go of it.
$("heads").addEventListener("click", e => {
  const head = e.target.closest("[data-lane]"), key = head?.dataset.lane;
  if (!head) return;
  const was = key && view.open.has(key);
  show(mobile.matches ? "groups" : "events");
  for (const open of [...view.open]) if (open.startsWith(`${view.by} `)) view.open.delete(open);
  if (key && !was) view.open.add(key);
  save();
  draw();
  [...$("list").querySelectorAll("details")].find(d => d.dataset.key === key)?.scrollIntoView({ block: "nearest" });
});
$("bands").addEventListener("focusout", () => tip());
$("bands").addEventListener("keydown", e => {
  const key = e.target.dataset.show;
  const dots = plan.dots.filter(d => d.band === key && d.name === d.piece.name);
  if (!dots.length) return;
  if (cursor && ["Enter", " "].includes(e.key)) {
    e.preventDefault();
    const name = cursor;
    tip();
    show(key, name);
  } else if (["ArrowLeft", "ArrowRight"].includes(e.key)) {
    e.preventDefault();
    const i = dots.findIndex(d => d.piece.name === cursor);
    const dot = e.key === "ArrowLeft" ? dots.at(i <= 0 ? -1 : i - 1) : dots[(i + 1) % dots.length];
    cursor = dot.piece.name;
    tip(dot);
  }
});
document.addEventListener("keydown", e => {
  if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.target.matches("select, textarea")) return;
  if (e.key === "Escape") {
    if (cursor) tip();
    else if (view.find || view.show !== "events") show("events");
    else if ($("list").querySelector(".piece[open]")) {
      for (const d of $("list").querySelectorAll(".piece[open]")) d.open = false;
    } else if (view.open.has("events")) $("raise").click();
    else return;
    e.preventDefault();
  } else if (e.key === "/" && !e.target.matches("input")) {
    e.preventDefault();
    if ($("pane").classList.contains("sheet")) show("events");
    $("find").focus();
    $("find").select();
  } else if (["ArrowUp", "ArrowDown"].includes(e.key) && e.target.matches(".piece > summary, .band")) {
    const items = [...document.querySelectorAll(e.target.matches(".band") ? ".band" : ".piece > summary")].filter(n => n.getClientRects().length);
    const next = items[items.indexOf(e.target) + (e.key === "ArrowUp" ? -1 : 1)];
    if (next) { e.preventDefault(); next.focus(); }
  }
});
mobile.addEventListener("change", () => { pin(); draw(); });
$("find").addEventListener("input", () => {
  // The back button undoes a search, not each letter of it.
  const step = !view.find;
  view.find = $("find").value;
  save(step);
  draw();
});
$("me").addEventListener("change", () => {
  view.me = $("me").value;
  localStorage.setItem("me", view.me);
  save(true);
  draw();
});
$("by").addEventListener("change", () => {
  view.by = $("by").value;
  // The list beside the river is grouped too, unless people look at something else than work.
  if (view.by && !view.find && !plan?.bands.some(b => b.key === view.show)) return show("events");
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
  if (/^(piece|author|session|folder) /.test(key)) draw(); // the events are about that one, and the river shows it
}, true);
$("list").addEventListener("change", e => {
  if (e.target.id !== "choice") return;
  view.commit = e.target.value;
  save(true);
  openPromotion(view.stage, view.commit, drawPromotion);
});

$("reload").addEventListener("click", () => location.reload());
$("sign-in-again").addEventListener("click", () => location.reload());

// Whoever signed in is on the page itself, since the status is the same for everybody.
const { person } = document.documentElement.dataset;
$("person").hidden = !person;
$("person").firstElementChild.textContent = person;
$("sign-out").addEventListener("click", async () => {
  try {
    const reply = await fetch("sign-out", { method: "POST" });
    if (!reply.ok) throw new Error(reply.status);
    location.reload();
  } catch (err) {
    console.warn("trib: not signed out:", err);
  }
});
$("close").addEventListener("click", () => show("events"));
$("asks").addEventListener("click", e => {
  if (!e.target.closest("[data-fold]")) return;
  if (!view.open.delete("asks")) view.open.add("asks");
  save();
  draw();
});
$("raise").addEventListener("click", () => {
  if (!view.open.delete("events")) view.open.add("events");
  save();
  draw();
});
$("happened").addEventListener("click", e => {
  const act = e.target.closest("[data-events]")?.dataset.events, n = Number(e.target.closest("[data-event]")?.dataset.event);
  if (act) return void events[act](draw);
  if (!n || e.target.closest("ol, .what")) return;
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
    $("signed-out").hidden = !person || reply.status !== 401;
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
