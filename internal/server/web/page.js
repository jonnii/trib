// Draws status.json. Everything in it came from someone's commit, so it only
// ever goes on the page as text.
import * as events from "./events.js";
import { checksText, drawFlow, inOrder, layout, reach } from "./flow.js";
import { isWeb, listMatches, listStretch, matcher, more, overview } from "./lists.js";
import { act, offers, open as openPromotion, shownCommit, view as viewPromotion } from "./promote.js";
import { strandedFixes } from "./hotfixes.js";
import { lanesOf } from "./lanes.js";
import { logLine, logOf, shows } from "./log.js";
import { places, view as viewWorkers } from "./workers.js";
import { colorLevels, drawRiver } from "./river.js";
import { headline, rows, troubled } from "./rows.js";
import { go, read, save, start, view } from "./view.js";
import { closedOf, holder, needs, piecesOf, sizeOf, stretches } from "./work.js";
import { age, clock, el, length, personOf, plural, short, since } from "./words.js";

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

// offered draws what can be promoted to a stage now. It is always there, so that people know
// where to look, and says why if nothing can.
function offered(o) {
  const press = (className, label, commit, key) => {
    const b = el("button", className, label);
    b.type = "button";
    b.dataset.promote = o.stage;
    if (commit) b.dataset.commit = commit;
    b.dataset.key = `promote ${o.stage} ${key}`;
    return b;
  };
  const other = press("fold", "Other versions", o.runs, "other");
  return el("section", "offer",
    el("div", "top", el("h2", "", `Promote to ${o.stage}`, el("span", "detail", o.runs ? ` now ${short(o.runs)}` : "")), other),
    o.caution ? el("p", "caution", o.caution) : null,
    o.news ? el("p", o.bad ? "why trouble" : "detail", o.news) : null,
    o.from.length ? el("ul", "", ...o.from.map(f => {
      const go = press("go", `Promote ${f.name}`, f.commit, f.name), label = el("span", `label${f.hotfix ? " hotfix" : ""}`, el("b", "", f.name));
      label.style.setProperty("--level", "var(--level-0)");
      return el("li", "", el("div", "", el("div", "from", label, el("span", "title", f.title)), el("p", "detail", f.note)), go);
    })) : null,
    o.rest ? el("p", "detail", o.rest) : null);
}

function promoteButton(stage) {
  const env = data.stages.find(s => s.name === stage).environment;
  const b = el("button", "fold", env.ready ? `Review ${plural(env.newer, "change")}` : "Review releases");
  b.type = "button";
  b.dataset.promote = stage;
  b.dataset.key = `look ${stage}`;
  return b;
}

// checksOf draws checks beside each other, because most of them only passed.
const checksOf = checks => checks?.length ? el("ul", "checks", ...checks.map(check)) : null;

// pick is something in the history that people can pick, to see more of it.
function pick(tag, className, key, ...children) {
  const b = el(tag, className, ...children);
  b.type = "button";
  b.dataset.show = b.dataset.key = key;
  b.setAttribute("aria-expanded", String(key === view.show));
  return b;
}

function stageLabel(s) {
  const b = pick("button", `label${s.bad ? " bad" : ""}`, `stage ${s.name}`, el("b", "", s.name));
  b.style.setProperty("--level", `var(--level-${s.level})`);
  return b;
}

// about says who made a commit and how it landed.
const about = (c, said) => el("p", "detail", el("span", "sha", short(c.sha)), [` · ${c.author}`, clock(c.time), c.waited != null ? `waited ${length(c.waited)} to land` : "", c.together > 1 ? `with ${c.together - 1} more` : "", said].filter(Boolean).join(" · "));

// row draws a line for something that happened, and what there is to know about it if people
// picked it or a stage that is there.
function row(r) {
  if (r.group) return el("h2", "group", r.group);
  const commits = r.commits ?? [], stages = r.stages ?? [];
  const commit = commits.find(c => `commit ${c.sha}` === view.show), stage = stages.find(s => `stage ${s.name}` === view.show);
  const several = commits.length > 1, first = commits[0], picked = Boolean(commit || stage);
  const title = first && r.lane != null ? pick("button", "title", `commit ${(commit ?? first).sha}`, r.title) : el("span", "title", r.title);
  if (first) title.dataset.key = `row ${r.key}`;
  return el("div", `row${r.bad ? " bad" : ""}${picked ? " picked" : ""}${several ? " several" : ""}${view.me && !several && first && personOf(first) === view.me ? " mine" : ""}`,
    el("div", "head", stages.length ? el("span", "labels", ...stages.map(stageLabel)) : null, title,
      r.note || first && !several ? el("span", "by detail", r.note ?? first.author) : null, r.time ? el("span", "time", r.time) : null),
    ...r.meta.filter(Boolean).map(m => el("p", "detail", m)),
    r.why ? el("p", "why", r.why) : null,
    ...stages.flatMap(s => (s.notes ?? []).filter(Boolean).map(n => el("p", s.bad ? "why trouble" : "why", n))),
    commit && !several ? about(commit, r.said) : null,
    ...stages.filter(s => s === stage || commit && !several).map(s => el("div", "stage", el("p", "", el("b", "", s.name), el("span", "detail", ` ${s.text}`)), checksOf(s.checks),
      ...[s.clean, ...s.more ?? []].filter(Boolean).map(n => el("p", "detail", n)), s.promote ? promoteButton(s.promote) : null)),
    several && commit ? el("ul", "items", ...commits.map(c => el("li", "", pick("button", "title", `commit ${c.sha}`, c.title), el("span", "by detail", c.author), c === commit ? about(c) : null))) : null,
    checksOf(r.checks),
    r.output ? more(`${r.key} output`, "Output", el("pre", "", r.output)) : null,
    r.unfold ? button("Show what happened", r.unfold) : null,
    r.fold ? button("Fold this up", r.fold) : null);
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

// flakes lists the checks of a stage that failed and then passed on the same files, the ones
// that do that most first.
function flakes(s) {
  if (!s.flaky?.length) return null;
  const by = Object.values(Object.groupBy(s.flaky, f => f.check)).sort((a, b) => b.length - a.length);
  const where = f => ({ land: `landing ${f.branch}`, commit: `before ${short(f.commit)} was committed`, clean: `${short(f.commit)} from nothing` })[f.by] ?? short(f.commit);
  return el("section", "timings", el("h2", "", `What failed in ${s.name}, then passed`), el("ul", "", ...by.map(all => el("li", "",
    el("span", "", `${all[0].check} · ${all.length === 1 ? "once" : `${all.length} times`}`),
    el("span", "detail", `last ${age(since(all[0].time))} ago, ${where(all[0])}`)))));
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
    ...data.stages.map(s => flakes(s)),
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
  if (n.pull && isWeb(n.pull.url)) {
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
  const rest = all.length - asksAtFirst(), open = view.open.has("asks");
  const fold = rest > 0 ? button(open ? "Show fewer" : `Show ${rest} more`, "asks") : null;
  return [el("h2", "", `Needs attention · ${all.length}`,
    all.length > 1 && all.some(n => n.piece?.above.length) ? el("span", "detail", " biggest blocker first") : null),
  el("ul", "", ...(open ? all : all.slice(0, asksAtFirst())).map(ask)), fold];
}

function band(b) {
  const node = el("button", b.bad ? "band bad" : "band", el("b", "", b.name, ` ${b.pieces.length}`, b.elapsed ? ` · ${b.elapsed}` : ""), b.note ? el("span", "detail", b.note) : null, ...b.places ?? []);
  node.type = "button";
  node.dataset.key = node.dataset.show = b.key;
  if (b.pieces.length) node.setAttribute("aria-label", `${node.textContent}. Use left and right arrows to choose a branch.`);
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
    opener?.focus({ preventScroll: true });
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
function drawWork(bad) {
  const pieces = piecesOf(data);
  // Where work stops is only there if some did, or if people were looking at it.
  const upper = data.queue ? stretches(data, pieces).filter(s => !s.side || s.pieces.length || s.key === view.show) : [], log = logOf(data, view.me);
  // The workers run the checks, so they are shown with them.
  const checking = upper.find(s => s.key === "checking"), machines = checking && places(data);
  if (machines) Object.assign(checking, { places: machines, least: 46 + 18 * (machines.filter(Boolean).length + (checking.note ? 1 : 0)) });
  if (view.show === "workers" && checking) view.show = "checking"; // older links
  // What people look at stays, whatever happens in it.
  if (!view.show) start(bad ? "main" : "events");
  follow(upper);
  const running = view.show.startsWith("run "); // a landing run is one of the events
  if (!["promote", "events"].includes(view.show) && !running && !upper.some(b => b.key === view.show) && !shows(log, view.show) && !data.commits.some(c => view.show === `commit ${c.sha}`) && !data.stages.some(s => view.show === `stage ${s.name}`)) view.show = "main";
  put($("tracking"), tracking(upper));
  $("work").hidden = false;
  const stranded = strandedFixes(data);
  const wanted = [...stranded, ...needs(data, pieces.filter(p => !stranded.some(f => f.branch === p.name)))];
  put($("offers"), offers(data).map(offered));
  put($("asks"), asks(wanted));

  const matches = upper.length ? matcher(view.find) : null, stretch = upper.find(s => s.key === view.show);
  const about = pickedOf(matches);
  events.look(about, draw);
  $("about").textContent = about.work ? `about “${pieces.find(p => p.name === about.work)?.title ?? about.work}”`
    : about.commit ? `about ${short(about.commit)}` : about.run ? "about one landing run" : about.stage ? `of ${about.stage}` : view.find.trim() ? `with “${view.find.trim()}”` : "";
  const spot = spotOf(log, pieces);
  plan = layout($("flow").clientWidth, upper);
  put($("bands"), plan.bands.map(band));
  plan.lanes = inOrder(lanesOf(data).filter(l => log.some(line => line.labels?.some(o => o.key === `next ${l.name}`))));
  $("log").style.setProperty("--more", Math.max(0, plan.lanes.length - 1) + (log.some(l => l.side) ? 1 : 0));
  put($("log"), log.map(line => logLine(line, matches ? null : view.show, line === spot?.line, plan.lanes)));
  // The labels of what is under way are left of the lines, so the longest says where those run.
  plan.gutter = Math.max(0, ...[...$("log").querySelectorAll(".coming .label")].map(b => b.offsetWidth - reach(plan.lanes[b.dataset.lane])));
  $("log").style.setProperty("--gutter", `${plan.gutter}px`);
  // How high a line is depends on its text.
  plan.log = log.map((line, i) => ({ ...line, y: $("log").offsetTop + $("log").children[i].offsetTop, height: $("log").children[i].offsetHeight }));
  const selected = pieces.find(p => p.name === about.work);
  drawFlow($("dots"), plan, spot?.piece ? p => p === spot.piece : selected ? stackOf(selected) : matches, view.track, view.me);
  drawNames(pieces);
  if (cursor) tip(plan.dots.find(d => d.piece.name === cursor && d.band === document.activeElement.dataset.show));
  else if (!$("tip").hidden && !$("flow").matches(":hover")) tip();

  const promoting = !matches && view.show === "promote";
  const nothing = !matches && (view.show === "events" || running);
  $("work").classList.toggle("picked", !nothing);
  const all = nothing && !running && !mobile.matches ? overview(upper, pieces, new Set(wanted.map(n => n.piece))) : [];
  $("pane").hidden = nothing && !all.length;
  $("tools").hidden = nothing;
  sheet(mobile.matches && !nothing && !matches);
  $("by").hidden = !matches && !stretch;
  put($("happened"), events.draw(spot));
  $("raise").textContent = view.open.has("events") ? "Show less" : "All events";
  document.documentElement.classList.toggle("raised", view.open.has("events"));
  const content = promoting ? viewPromotion(data) : matches ? listMatches([...upper, { key: "closed", name: "Closed pull requests", pieces: closedOf(pieces) }], matches, view.by)
    : stretch ? [...listStretch(data, stretch, pieces, view.by), ...stretch.places ? viewWorkers(data) : []] : all;
  put($("list"), content);
  const history = !matches && !stretch && !promoting && !nothing;
  $("river").hidden = !history;
  drawn = history ? rows(data, view.unfold) : [];
  if (!history) return;
  $("river").classList.toggle("beside", drawn.some(r => r.lane > 0 || r.shape === "quarantine"));
  put($("rows"), drawn.map(row));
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
  if (promote) {
    openPromotion(promote, commit ?? null, drawPromotion);
    return show("promote", null, promote);
  }
  const to = e.target.closest("[data-show]")?.dataset;
  if (!to) return;
  const name = to.piece ?? under(e)?.piece.name;
  tip();
  // Picking the same again lets go of it.
  const again = to.show === view.show && !view.find && $("flow").contains(e.target) && (!name || view.open.has(`piece ${name}`));
  if (again) show("events");
  else show(to.show, name);
  revealRow();
});
function tip(dot) {
  const tip = $("tip");
  tip.hidden = !dot;
  for (const n of $("dots").querySelectorAll(".pointed")) n.classList.remove("pointed");
  if (!dot) { cursor = ""; return; }
  dot.node?.classList.add("pointed");
  for (const t of plan.ties) if (t.a === dot.piece || t.a.group && t.a.group === dot.piece.group) t.node?.classList.add("pointed");
  const p = dot.piece, held = holder(p.group ?? [p]), band = plan.bands.find(b => b.key === dot.band);
  tip.replaceChildren(el("b", "", p.title), el("span", "", [`${p.author}, ${age(since(p.at))} ago`, p.mends, p.putFirst, p.madeWay, p.trouble, p.group || p.stack ? `stack of ${sizeOf(p.group ?? [p])}${held ? `, ${held.why}` : ""}` : "", checksText(p), p.lines ? `${plural(p.lines, "line")} changed` : "", band.name, band.note].filter(Boolean).join(" · ")));
  tip.style.left = `${Math.max(0, Math.min(dot.x + 10, $("flow").clientWidth - tip.offsetWidth))}px`;
  tip.style.top = `${dot.y + 12}px`;
}
$("flow").addEventListener("pointermove", e => { cursor = ""; tip(under(e)); });
$("flow").addEventListener("pointerleave", () => { if (!cursor) tip(); });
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

$("reload").addEventListener("click", () => location.reload());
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
