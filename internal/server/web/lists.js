// Lists the work in a stretch of the river, or what a search finds.
import { checksText } from "./flow.js";
import { checksOf } from "./parts.js";
import { icon } from "./parts/icon.js";
import { dot, line } from "./parts/line.js";
import { view } from "./view.js";
import { closedOf, holder, linkOf, others, runsOf, sizeOf, standing } from "./work.js";
import { age, el, length, personOf, plural, short, since } from "./words.js";

// A list shows this many at first.
const atFirst = 12;

// more hides something until people ask for it. Its key keeps it open from then on. The label is
// a text or a line.
export function more(key, label, ...content) {
  const d = el("details", "", typeof label === "string" ? el("summary", "", label) : label, ...content);
  d.dataset.key = key;
  return d;
}

// releasesButton opens what went to a stage's environment so far.
export function releasesButton(stage, label = "Releases") {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.show = `releases ${stage}`;
  b.dataset.key = `releases of ${stage}`;
  return b;
}

// linked draws a pull request. Its address comes from an adapter, so it has to be a web one.
export function linked(l) {
  if (!l) return null;
  return el("p", "detail", nameOf(l), ` ${l.note}`);
}

function nameOf(l) {
  const name = el(isWeb(l.url) ? "a" : "span", "", l.text);
  if (name.matches("a")) {
    name.href = l.url;
    name.append(" ", icon("leaves"));
  }
  return name;
}

export const isWeb = url => /^https?:\/\//.test(url);

// apart says that no piece of a stack was handed over or is up for review, so there is nothing
// to say about each.
const apart = group => group.every(p => p.state === "draft" && !p.pull);

// brief is what a line says beside the title. Of a step it leaves out what its section says.
function brief(p, step) {
  if (p.madeWay || p.putFirst) return [p.mends, p.madeWay || p.putFirst, p.madeWay ? "" : p.trouble].filter(Boolean).join(" · ");
  if (p.mends) return [p.mends, p.trouble || p.why || (p.state === "draft" ? p.commits ? plural(p.commits) : "no commits yet" : "")].filter(Boolean).join(" · ");
  if (p.state === "aside") return p.tries ? `${p.trouble}, so other work goes first` : `finding out why ${p.trouble}`;
  if (p.state === "checking" && p.trouble) return p.trouble;
  if (p.restack) return "needs restacking";
  if (p.group && !p.trouble && !apart(p.group)) return [p.pull ? `#${p.pull.number}` : "", step && standing(p) === places[p.state] ? "" : standing(p)].filter(Boolean).join(" · ");
  if (p.blockedBy) return `waits for ${p.blockedBy}`;
  if (p.why) return p.state === "held" && p.below ? `waits for ${p.below.pull ? `#${p.below.pull.number}` : `“${p.below.title}”`}` : p.why;
  if (p.stack) return `#${p.pull.number} · ${approvalOf(p.stack)}`;
  if (p.pull) return `#${p.pull.number}${p.state === "closed" ? ` ${p.pull.state}` : ""}`;
  if (p.state === "draft") return `${p.commits ? plural(p.commits) : "no commits yet"}${p.on && !p.group ? ", stacked" : ""}`;
  return "";
}

// runLink opens a landing run among the events. Older versions of trib don't say which it was.
export function runLink(run, from) {
  const b = el("button", "fold", "See this run of the checks");
  b.type = "button";
  b.dataset.show = `run ${run}`;
  b.dataset.key = `run ${run} of ${from}`;
  return b;
}

function progress(p) {
  if (p.state === "closed") return p.handed ? "handed over, but doesn’t land" : "its branch is still there";
  if (p.handed) return { back: `handed back ${age(since(p.at))} ago`, held: `held for ${age(since(p.at))}`, aside: `${p.tries ? "set aside" : "failed"} ${age(since(p.at))} ago`, checking: `being checked for ${length(Math.max(1, Math.floor(since(p.at))))}`,
    review: "lands once it is approved" }[p.state] ?? `waiting for ${age(since(p.at))}`;
  return [p.started ? `started ${age(since(p.started))} ago` : "", p.commits ? plural(p.commits) : "no commits yet",
    p.quiet || p.dormant ? `no activity for ${age(since(p.at))}` : p.commits || !p.started ? `last active ${age(since(p.at))} ago` : ""].filter(Boolean).join(" · ");
}

export const folderName = f => f === "." ? "top of the repository" : `${f}/`;

const approvalOf = stack => ({
  pending: "awaiting approval", consolidated: "approved together", individual: "approved individually",
})[stack.approval];

export const sessionName = a => a.session ? `${a.name} · ${a.session}` : `${a.name} (session unknown)`;

// work draws a piece of work. As a step of a stack it has its number for a sign and says at the end
// where it is, and its key is another one if it is listed as work elsewhere.
export function work(p, { step, end, elsewhere, holds, by } = {}) {
  const track = el("button", "fold", view.track === p.name ? "Stop following" : "Follow branch");
  track.type = "button";
  track.dataset.track = p.name;
  track.dataset.key = `track ${p.name}`;
  const d = more(`${elsewhere ? "step" : "piece"} ${p.name}`, line("summary", {
    sign: step ? el("span", "step", `${step}`) : dot(`${p.state}${p.dormant ? " dormant" : ""}${p.trouble ? " trouble" : ""}`), title: p.title, by: step ? p.trouble || "" : [p.author, by, brief(p, by)].filter(Boolean).join(" · "),
    time: end ?? age(since(p.at)).replace("under ", "<"), loud: Boolean(p.trouble || p.mends || p.first || step) }),
    el("p", "detail", `${p.name} · ${p.author} · ${progress(p)}`),
    p.person && p.person !== p.author ? el("p", "detail", `For ${p.person}`) : null,
    ...(p.agents ?? []).map(a => el("p", "detail", sessionName(a))),
    p.first?.why ? el("p", "why", `Put first: ${p.first.why}`) : null,
    p.folders?.length ? el("p", "detail", `changes ${p.lines ? `${plural(p.lines, "line")} in ` : ""}${p.folders.map(folderName).join(", ")}`) : null,
    p.running?.length ? checksOf(p.running) : p.ring ? el("p", "detail", checksText(p)) : null,
    p.run ? runLink(p.run, p.name) : null,
    p.evidence ? el("p", "detail", "Evidence for this tip · ", p.passed.map(name => `${name} @ ${short(p.evidence[name])}`).join(", ")) : null,
    p.unproven?.length ? el("p", "detail", `No matching evidence · ${p.unproven.join(", ")}`) : null,
    p.on ? el("p", "detail", `Builds on ${p.on}${p.onSource ? ` (${p.onSource})` : ""}`) : null,
    p.above.length ? el("p", "detail", `${p.above.length} more ${p.above.length > 1 ? "build" : "builds"} on it`) : null,
    p.stack ? linked({ ...linkOf(p.pull), note: approvalOf(p.stack) }) : linked(linkOf(p.pull)), p.state === "closed" ? null : track,
    p.risk ? el("p", "detail", `Risk: ${[p.risk.level, p.risk.reason, p.risk.alone ? "tested by itself" : ""].filter(Boolean).join(" · ")}`) : null,
    p.why ? el("p", "why", p.why) : null,
    p.next ? el("p", "detail", p.next) : null,
    p.output ? more(`output ${p.name}`, "Output", el("pre", "", p.output)) : null);
  d.firstElementChild.dataset.work = p.name;
  d.className = `piece${p.trouble ? " bad" : `${p.mends ? " hotfix" : ""}${p.first ? " first" : ""}`}${view.me && personOf(p) === view.me ? " mine" : ""}${elsewhere && !holds ? " later" : ""}`;
  return d;
}

const placeOf = p => p.ahead ? "checking ahead" : p.among ? "finding the cause" : places[p.state];
export const places = { draft: "in progress", back: "handed back", review: "to approve", held: "held", ready: "queued", aside: "set aside", checking: "being checked" };

// elsewhere says where the rest of a stack is.
export function elsewhere(rest) {
  const n = sizeOf(rest), counts = countsOf(rest);
  return `${n} more of this stack${counts.includes(",") ? `: ${counts}` : ` ${n > 1 ? "are" : "is"} ${placeOf(rest[0])}`}`;
}

// countsOf says how many of these are where.
function countsOf(pieces) {
  const counts = new Map();
  for (const p of pieces) counts.set(placeOf(p), (counts.get(placeOf(p)) ?? 0) + sizeOf([p]));
  return [...counts].map(([where, m]) => `${m} ${where}`).join(", ");
}

// A longer stack folds up what of it is in other stretches.
const longStack = 8;

// stack draws the work that builds on each other. The whole stack is where the first of it is,
// with a bar that says how far it has got and every step from its base up. Everywhere else are
// only the pieces that are there, since each says which step it is.
function stack(key, group, here) {
  const far = ["checking", "ready", "aside", "review", "held", "back", "draft"], n = sizeOf(group);
  const first = group.reduce((a, b) => far.indexOf(b.state) < far.indexOf(a.state) ? b : a);
  if (!here.includes(first)) return el("section", "", ...here.map(p => work(p, { by: `step ${stepOf(p)} of ${n}` })));
  const held = holder(group)?.piece, rest = group.filter(p => !here.includes(p)), folds = n > longStack && rest.length;
  const parts = group.flatMap(p => p.stack?.members.length ? p.stack.members.map(() => p) : [p]);
  const bar = el("span", "progress", ...parts.map(p => el("i", `${p.state}${p === held ? " holds" : ""}${p.trouble ? " trouble" : ""}`)));
  bar.setAttribute("aria-hidden", "true");
  const draw = p => [...others(p).map(m => member(p, m)), work(p, { step: stepOf(p) + others(p).length, end: whereIs(p, p === held), elsewhere: !here.includes(p), holds: p === held })];
  return el("section", "stack", line("div", { sign: dot(first.state), title: `Stack of ${n}`, by: [...new Set(group.map(p => p.author)), apart(group) ? "not handed over" : countsOf(group)].join(" · "), loud: true }), bar,
    ...group.filter(p => !folds || here.includes(p)).flatMap(draw), folds ? more(`stack ${key} ${group[0].name}`, elsewhere(rest), ...rest.flatMap(draw)) : null);
}

// stepOf is which step of its stack this is, counted from the base.
const stepOf = p => p.group ? sizeOf(p.group.slice(0, p.group.indexOf(p))) + 1 : 1;

// whereIs says at the end of a step where that is. The one that everything waits for has a link
// if a person can approve it.
function whereIs(p, holds) {
  if (!holds || p.state !== "review" || !isWeb(p.pull?.url)) return el("span", "time", p.state === "draft" && p.pull ? "a draft" : placeOf(p) ?? standing(p));
  const a = el("a", "time", `approve #${p.pull.number}`);
  a.href = p.pull.url;
  return a;
}

// member draws a pull request that lands as a part of other work.
function member(p, m) {
  const note = m.approved ? "approved" : p.stack.approval === "pending" ? "to approve" : "covered by the stack’s approval";
  return line("div", { sign: dot(p.state), title: m.title || m.branch, by: [nameOf({ text: `#${m.pr}`, url: m.url }), ` · ${note}`] }, "piece member");
}

// lines lists exactly these pieces, and those of one stack together.
function lines(key, pieces, first = atFirst) {
  const parts = [], seen = new Set();
  let shown = 0, left = 0;
  for (const p of pieces) {
    if (seen.has(p)) continue;
    const group = p.group ?? [p], here = group.filter(o => pieces.includes(o));
    for (const o of here) seen.add(o);
    parts.push([p.group || p.stack ? stack(key, group, here) : work(p), shown >= first]);
    if (shown >= first) left += here.length;
    shown += here.length;
  }
  const rest = parts.filter(([, later]) => later).map(([part]) => part);
  return [...parts.filter(([, later]) => !later).map(([part]) => part), rest.length ? more(`rest ${key}`, `Show ${left} more`, ...rest) : null];
}

const heading = (text, note) => el("h3", "part", text, note ? el("span", "detail", ` ${note}`) : null);
const none = text => el("p", "none", text);

function groupNames(p, by) {
  if (by === "folder") return p.folders?.length ? p.folders : [""];
  if (by === "session") return p.agents?.length ? p.agents.map(sessionName) : ["No agent recorded"];
  return [personOf(p) || "Unknown person"];
}

// Count a piece once in each folder or session it belongs to.
export function groupsOf(pieces, by) {
  const groups = new Map();
  for (const p of pieces) for (const name of new Set(groupNames(p, by))) {
    if (!groups.has(name)) groups.set(name, []);
    groups.get(name).push(p);
  }
  return [...groups].sort((a, b) => b[1].length - a[1].length || a[0].localeCompare(b[0]));
}

function grouped(pieces, by) {
  return groupsOf(pieces, by).map(([name, of]) => {
    const label = by === "folder" ? name ? folderName(name) : "no files yet" : name;
    return more(`${by} ${name}`, `${label} · ${plural(of.length, "piece")}`, ...of.map(p => work(p)));
  });
}

const closed = pieces => {
  const of = closedOf(pieces);
  return of.length ? [heading("Closed pull requests"), ...lines("closed", of)] : [];
};

export function listStretch(data, stretch, pieces, by) {
  const title = el("h2", "", stretch.name, el("span", "detail", ` ${plural(stretch.pieces.length, "piece")} of work`)), of = stretch.pieces;
  const left = stretch.key === "drafts" ? closed(pieces) : [];
  if (!of.length) return [title, none("Nothing here right now."), ...left];
  if (by) return [title, ...grouped(of, by)];
  if (stretch.batches) {
    const ahead = of[0].ahead;
    const why = ahead ? `Tested on top of ${plural(ahead, "change")} still waiting to land. If the result on the branch differs, these checks start over.`
      : "A batch failed. TRIB is checking smaller parts to find the cause. Each landing still needs all required checks.";
    return [title, el("p", "detail", why), ...stretch.blocks.flatMap((block, i) => [
      heading(ahead ? "Next batch" : `Part ${i + 1}`, stretch.batches[i].text), ...lines(`batch ${block[0].run}`, block)])];
  }
  if (stretch.key === "line") {
    const held = of.filter(p => p.state === "held");
    return [title, ...runsOf(data, pieces).runs.flatMap((r, i) => [
      heading(["Next run", "The run after that"][i] ?? `Run ${i + 1}`, [r.note, r.pieces.length > 1 ? `${r.pieces.length} together` : ""].filter(Boolean).join(", ")), ...lines(`run ${i}`, r.pieces)]),
    ...(held.length ? [heading("Held", "until something else happens"), ...lines("held", held)] : [])];
  }
  if (stretch.key === "drafts") {
    const asleep = of.filter(p => p.dormant), stacks = data.queue.stacks;
    const source = stacks && (stacks.error ? `can’t ask ${stacks.from} about stacks: ${stacks.error}` : `stacks from ${stacks.from}`);
    return [title, source ? el("p", "detail", source) : null, ...lines("drafts", of.filter(p => !p.dormant)),
      asleep.length ? more("dormant", `${asleep.length === 1 ? "1 branch" : `${asleep.length} branches`} with nothing new for over a day`, ...lines("asleep", asleep, asleep.length)) : null, ...left];
  }
  const forge = data.queue.forge;
  const warning = stretch.key === "review" && forge?.error ? el("p", "why", `can’t ask ${forge.from}: ${forge.error}`) : null;
  return [title, warning, ...lines(stretch.key, of)];
}

// matcher returns what tells whether work matches a search, or null without one.
export function matcher(text) {
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  return words.length ? p => {
    const all = [p.title, p.name, p.author, p.person, p.on, p.blockedBy, p.next,
      ...(p.agents ?? []).flatMap(a => [a.name, a.session]),
      ...((p.stack?.members ?? []).flatMap(m => [m.branch, m.title, m.sha, `#${m.pr}`])), ...Object.values(p.evidence ?? {}), ...(p.passed ?? []), ...(p.unproven ?? []), p.pull ? `#${p.pull.number}` : "", ...(p.folders ?? []).map(folderName)].join(" ").toLowerCase();
    return words.every(w => all.includes(w));
  } : null;
}

// overview lists some of all work that is on its way, the closest to landing first. Asked is
// the work that is listed under what needs a person.
export function overview(upper, pieces, asked) {
  const of = closedOf(pieces);
  const rest = upper.toReversed().map(s => [s, lines(s.key, s.pieces.filter(p => p.group || !asked.has(p)), 3).filter(Boolean)]).filter(([, listed]) => listed.length);
  if (!of.length && !rest.length) return [];
  return [el("h2", "", "Work"),
    ...rest.flatMap(([s, listed]) => [heading(s.name, s.note), ...listed]),
    of.length ? more("closed", plural(of.length, "closed pull request"), ...lines("closed", of)) : null];
}

export function listMatches(stretches, matches, by) {
  const found = stretches.flatMap(s => s.pieces).filter(matches);
  const title = el("h2", "", found.length === 1 ? "1 match" : `${found.length} matches`, found.length ? el("span", "detail", " lit up in the river") : null);
  if (!found.length) return [title, none("Nothing that is on its way matches. Try part of a title, a name, an agent session or a folder.")];
  if (by) return [title, ...grouped(found, by)];
  return [title, ...stretches.flatMap(s => {
    const here = s.pieces.filter(matches);
    return here.length ? [heading(s.name), ...lines(`found ${s.key}`, here)] : [];
  })];
}
