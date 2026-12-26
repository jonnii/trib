// Draws the parts of the page that are lines of text, labels and buttons. Each takes what it
// is about and returns nodes, so that components/ can show them on their own.
import { isWeb, more, releasesButton, runLink } from "./lists.js";
import { icon, mark } from "./parts/icon.js";
import { chevron, dot, line } from "./parts/line.js";
import { view } from "./view.js";
import { age, clock, el, length, personOf, plural, short, since } from "./words.js";

function check(c) {
  let note = c.state;
  if (c.evidence) note = `skipped, evidence in ${short(c.evidence)}`;
  else if (c.state === "running") note = `running for ${length(since(c.started))}`;
  else if (c.seconds) note = `${c.state} in ${length(c.seconds)}`;
  return el("li", c.state, mark(c.state), printedBy(c.name, c.tape), el("span", "detail", note));
}

// printedBy names a check. If trib watch has what it prints, picking the name shows that.
export function printedBy(name, tape) {
  if (!tape) return name;
  const b = el("button", "fold printed", name);
  b.type = "button";
  b.dataset.show = b.dataset.key = `output ${tape}`;
  b.title = `See what ${name} prints`;
  return b;
}

function button(label, key) {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.key = b.dataset.fold = key;
  return b;
}

// promotes makes a button lead to the promotion of a commit to a stage.
export function promotes(b, o, commit, key) {
  b.type = "button";
  b.dataset.promote = o.stage;
  if (commit) b.dataset.commit = commit;
  b.dataset.key = `promote ${o.stage} ${key}`;
  return b;
}

// The branch may have moved past the commit that passed. Name the same target as the preview.
const promotion = (o, f) => promotes(el("button", "go", f.hotfix ? "Promote hotfix" : `Promote ${short(f.commit)}`), o, f.commit, f.name);

// A stage already at the tip needs only a status line. Its open version picker
// has the same information and links.
export function offered(o) {
  if (o.current && view.show === "promote" && view.stage === o.stage && !view.find.trim()) return null;
  const other = promotes(el("button", "fold", "Other versions"), o, o.runs, "other");
  const title = o.current ? el("h2", "current", o.stage, el("span", "detail", ` ${short(o.runs)} · Up to date`))
    : el("h2", "", `Promote to ${o.stage}`, el("span", "detail", o.runs ? ` now ${short(o.runs)}` : ""));
  return el("section", "offer",
    el("div", "top", title, el("div", "acts", releasesButton(o.stage), other)),
    o.caution ? el("p", "caution", o.caution) : null,
    o.news ? el("p", o.bad ? "why trouble" : "detail", o.news) : null,
    o.from.length ? el("ul", "", ...o.from.map(f => {
      const go = promotion(o, f), label = el("span", `label${f.hotfix ? " hotfix" : ""}`, el("b", "", f.name));
      return el("li", "", el("div", "", el("div", "from", label, el("span", "title", f.title)), el("p", "detail", f.note)), go);
    })) : null,
    o.rest && !o.current ? el("p", "detail", o.rest) : null);
}

// releasesLine leads to what went out before. A phone has it below the river, where that ends in
// what people use, because what is above has to leave room for the river.
export function releasesLine(stage) {
  const b = line("button", { sign: dot("landed"), title: `Releases to ${stage}`, end: chevron() });
  b.type = "button";
  b.dataset.show = b.dataset.key = `releases ${stage}`;
  return b;
}

// shortOf says how much would go out, since that takes less room than what the newest of it is.
const shortOf = (f, stage) => f.newer ? { title: `${plural(f.newer, "commit")} to promote`, by: `to ${stage} · ${f.passed}` } : { title: f.title, by: `to ${stage} · ${f.note}` };

// offeredShort is a line for each thing that can be promoted, with its button, or one that says
// why nothing can and leads to the other versions.
export function offeredShort(o) {
  if (o.current) return el("section", "offer", promotes(line("button", { sign: dot("runs"), title: o.stage,
    by: `${short(o.runs)} · Up to date`, end: chevron(), loud: true }), o, o.runs, "other"));
  const why = o.news || o.rest, cut = why.search(/: /), title = cut < 0 ? why.replace(/\.$/, "") : why.slice(0, cut), more = cut < 0 ? "" : why.slice(cut + 2).replace(/\.$/, "");
  return el("section", "offer",
    o.caution ? el("p", "caution", o.caution) : null,
    ...o.from.map(f => line("div", { sign: dot(f.hotfix ? "hotfix" : "landed"), ...shortOf(f, o.stage), end: promotion(o, f), loud: true })),
    o.from.length ? null : promotes(line("button", { sign: dot(o.moving ? "ready" : o.bad ? "trouble" : "closed"), title, by: [`to ${o.stage}`, more].filter(Boolean).join(" · "), end: chevron(), loud: true }), o, o.runs, "other"),
    o.from.length && o.news ? el("p", o.bad ? "why trouble" : "detail", o.news) : null,
    o.from.length && o.rest ? el("p", "detail newer", o.rest) : null);
}

function promoteButton(data, stage) {
  const env = data.stages.find(s => s.name === stage).environment;
  const b = el("button", "fold", env.ready ? `Review ${plural(env.newer, "change")}` : "Other versions");
  b.type = "button";
  b.dataset.promote = stage;
  b.dataset.key = `look ${stage}`;
  return b;
}

// checksOf draws checks beside each other, because most of them only passed.
export const checksOf = checks => checks?.length ? el("ul", "checks", ...checks.map(check)) : null;

// pick is something in the history that people can pick, to see more of it.
function pick(tag, className, key, ...children) {
  const b = el(tag, className, ...children);
  b.type = "button";
  b.dataset.show = b.dataset.key = key;
  b.setAttribute("aria-expanded", String(key === view.show));
  return b;
}

function stageLabel(s) {
  const b = pick("button", `label${s.live ? " live" : ""}${s.bad ? " bad" : ""}`, `stage ${s.name}`, el("b", "", s.name));
  return b;
}

// about says who made a commit and how it landed.
const about = (c, said) => el("p", "detail", el("span", "sha", short(c.sha)), [` · ${c.author}`, clock(c.time), c.waited != null ? `waited ${length(c.waited)} to land` : "", c.together > 1 ? `with ${c.together - 1} more` : "", said].filter(Boolean).join(" · "));

// row draws a line for something that happened, and what there is to know about it if people
// picked it or a stage that is there.
export function row(data, r) {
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
    ...commit && !several ? [about(commit, r.said), commit.run ? runLink(commit.run, commit.sha) : null] : [],
    ...stages.filter(s => s === stage || commit && !several).map(s => el("div", "stage", el("p", "", el("b", "", s.name), el("span", "detail", ` ${s.text}`)), checksOf(s.checks),
      ...[s.clean, ...s.more ?? []].filter(Boolean).map(n => el("p", "detail", n)), s.promote ? el("p", "acts", promoteButton(data, s.promote), releasesButton(s.promote)) : null)),
    several && commit ? el("ul", "items", ...commits.map(c => el("li", "", pick("button", "title", `commit ${c.sha}`, c.title), el("span", "by detail", c.author), ...c === commit ? [about(c), c.run ? runLink(c.run, c.sha) : null] : []))) : null,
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

// printed is what a flaky check said when it failed, as far as trib still knows.
function printed(s, all) {
  const f = all.find(f => f.output);
  return f ? more(`flaky ${s.name} ${f.check}`, `What it printed ${age(since(f.time))} ago`, el("pre", "", f.output)) : null;
}

// flakes lists the checks of a stage that failed and then passed on the same files, the ones
// that do that most first.
export function flakes(s) {
  if (!s.flaky?.length) return null;
  const by = Object.values(Object.groupBy(s.flaky, f => f.check)).sort((a, b) => b.length - a.length);
  const where = f => ({ land: `landing ${f.branch}`, commit: `before ${short(f.commit)} was committed`, clean: `${short(f.commit)} from nothing` })[f.by] ?? short(f.commit);
  return el("section", "timings", el("h2", "", `What failed in ${s.name}, then passed`), el("ul", "", ...by.map(all => el("li", "",
    el("span", "", `${all[0].check} · ${all.length === 1 ? "once" : `${all.length} times`}`),
    el("span", "detail", `last ${age(since(all[0].time))} ago, ${where(all[0])}`), printed(s, all)))));
}

function ending(o) {
  if (!o.ended) return "still broken";
  if (o.quarantine) return `trib quarantined ${plural(o.among)}${o.back ? ` and put ${o.among - (o.out?.length ?? 0)} back` : ""}${o.out?.length ? `, kept ${o.out.map(short).join(", ")}` : ""}`;
  if (o.reverted) return `trib reverted ${short(o.culprit)}`;
  if (o.fixed === o.commit) return "passed when tried again";
  return `fixed by ${short(o.fixed)}`;
}

const lasted = o => o.ended ? (new Date(o.ended) - new Date(o.began)) / 1000 : since(o.began);

export const outages = stages => stages.map(s => bars(`How long ${s.name} was broken`, "outages", s.outages?.map(o => ({
  commit: o.commit, seconds: lasted(o), text: `${length(lasted(o))} · ${o.checks.join(", ")} · ${ending(o)}`,
  notes: [`${age(since(o.began))} ago`, o.why] }))));

// The checks all run at once, so the bar is the slowest one.
export const timings = (stages, most) => stages.map(s => bars(`How long ${s.name} took`, "", s.timings?.slice(0, most).map(t => ({
  commit: t.commit, seconds: Math.max(...t.checks.map(c => c.seconds)),
  text: [...t.checks].sort((a, b) => b.seconds - a.seconds)
    .map(c => `${c.name} ${length(c.seconds)}${c.state === "failed" ? " (failed)" : ""}`).join(" · "),
  notes: [`${doers[t.by] ?? t.by}, ${age(since(t.time))} ago`] }))));

// times is all of that without the dials, for a branch where nothing lands.
export function times(data) {
  return [
    ...outages(data.stages),
    ...timings(data.stages),
    ...data.stages.map(s => flakes(s)),
    bars("How long work waited to land", "", data.queue?.landed?.map(l => ({
      commit: l.commit, seconds: l.waited, text: `${length(l.waited)}${l.together > 1 ? `, with ${l.together - 1} more` : ""} · ${l.title}`,
      notes: [`${age(since(l.time))} ago`] }))),
  ];
}

// put replaces what is in a place, if that changed. It opens what the view says is open,
// and keeps the keyboard where it was, and what somebody typed.
export function put(place, nodes) {
  const fresh = place.cloneNode(false);
  fresh.append(...nodes.filter(Boolean));
  for (const d of fresh.querySelectorAll("details")) d.open = view.open.has(d.dataset.key);
  if (fresh.isEqualNode(place)) return;
  const key = place.contains(document.activeElement) ? document.activeElement.closest("[data-key]")?.dataset.key : null;
  const typed = [...place.querySelectorAll("input[data-key]")].map(n => [n.dataset.key, n.value, n.selectionStart, n.selectionEnd]);
  place.replaceChildren(...fresh.childNodes);
  for (const n of place.querySelectorAll("input[data-key]")) {
    const [, value, from, to] = typed.find(([was]) => was === n.dataset.key) ?? [];
    if (value === undefined) continue;
    n.value = value;
    n.setSelectionRange(from, to);
  }
  if (key == null) return;
  const again = [...place.querySelectorAll("[data-key]")].find(n => n.dataset.key === key);
  (again?.matches("details") ? again.firstElementChild : again)?.focus({ preventScroll: true });
}

// asksAtFirst is how much of what needs a person shows before they ask for the rest. On a
// narrow screen the river is below that.
const asksAtFirst = () => innerWidth < 900 ? 2 : 3;

const away = n => n.pull && isWeb(n.pull.url);

// leads makes a link or a button lead to what a person has to look at.
function leads(n, node) {
  node.dataset.key = n.key;
  if (n.piece) node.dataset.work = n.piece.name;
  if (away(n)) node.href = n.pull.url;
  else {
    node.type = "button";
    node.dataset.show = n.pull ? "review" : n.to;
    if (n.piece) node.dataset.piece = n.piece.name;
  }
  return node;
}

// next draws what should be looked at first, with all that there is to say.
const next = n => el("li", "next", el("div", "", el("h3", "", n.title), el("p", "detail", n.note), n.why ? el("p", "why", n.why) : null),
  leads(n, el(away(n) ? "a" : "button", "go", n.pull ? `Review #${n.pull.number}` : "See why", away(n) ? icon("leaves") : null)));

const ask = n => el("li", "", leads(n, line(away(n) ? "a" : "button", { sign: dot(n.pull ? "review" : "trouble"), title: n.title, by: n.note, end: chevron(), loud: true })));

// askedShort is one line for all that needs attention, which leads to it. A phone has the river
// on its first screen because of that.
export function askedShort(all) {
  if (all.length < 2) return all.length ? [el("ul", "", ask(all[0]))] : [];
  const [n] = all, above = n.piece?.above.length;
  const b = line("button", { sign: dot(n.pull ? "review" : "trouble"), title: n.title, by: `first of ${all.length} that need you · ${above ? `holds up ${above} more` : n.note}`, end: chevron(), loud: true });
  b.type = "button";
  b.dataset.show = b.dataset.key = "needs";
  return [b];
}

export function asks(all, whole) {
  if (!all.length) return [];
  const rest = whole ? 0 : all.length - asksAtFirst(), open = whole || view.open.has("asks");
  const fold = rest > 0 ? button(open ? "Show fewer" : `Show ${rest} more`, "asks") : null;
  const [first, ...others] = open ? all : all.slice(0, asksAtFirst());
  const count = all.length > 1 ? el("span", "number", ` ${all.length}`) : null;
  return [el("h2", "", "Needs attention", count), el("ul", "", first.key === "flaky" ? ask(first) : next(first), ...others.map(ask)), fold];
}
