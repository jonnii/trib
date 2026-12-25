// Lists the work in a stretch of the river, or what a search finds.
import { checksText } from "./flow.js";
import { checksOf } from "./parts.js";
import { view } from "./view.js";
import { closedOf, holder, linkOf, others, runsOf, sizeOf, standing } from "./work.js";
import { age, el, length, personOf, plural, short, since } from "./words.js";

// A list shows this many at first.
const atFirst = 12;

// more hides something until people ask for it. Its key keeps it open from then on.
export function more(key, label, ...content) {
  const d = el("details", "", el("summary", "", label), ...content);
  d.dataset.key = key;
  return d;
}

// linked draws a pull request. Its address comes from an adapter, so it has to be a web one.
export function linked(l) {
  if (!l) return null;
  const name = isWeb(l.url) ? el("a", "", l.text) : el("span", "", l.text);
  if (name.matches("a")) name.href = l.url;
  return el("p", "detail", name, ` ${l.note}`);
}

export const isWeb = url => /^https?:\/\//.test(url);

// apart says that no piece of a stack was handed over or is up for review, so there is nothing
// to say about each.
const apart = group => group.every(p => p.state === "draft" && !p.pull);

// brief is what a line says beside the title.
function brief(p) {
  if (p.madeWay || p.putFirst) return [p.mends, p.madeWay || p.putFirst, p.madeWay ? "" : p.trouble].filter(Boolean).join(" · ");
  if (p.mends) return [p.mends, p.trouble || p.why || (p.state === "draft" ? p.commits ? plural(p.commits) : "no commits yet" : "")].filter(Boolean).join(" · ");
  if (p.state === "aside") return `finding out why ${p.trouble}`;
  if (p.state === "checking" && p.trouble) return p.trouble;
  if (p.restack) return "needs restacking";
  if (p.group && !p.trouble && !apart(p.group)) return [p.pull ? `#${p.pull.number}` : "", standing(p)].filter(Boolean).join(" · ");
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
  if (p.handed) return { back: `handed back ${age(since(p.at))} ago`, held: `held for ${age(since(p.at))}`, aside: `failed ${age(since(p.at))} ago`, checking: `being checked for ${length(Math.max(1, Math.floor(since(p.at))))}`,
    review: "lands once it is approved" }[p.state] ?? `waiting for ${age(since(p.at))}`;
  return [p.started ? `started ${age(since(p.started))} ago` : "", p.commits ? plural(p.commits) : "no commits yet",
    p.quiet || p.dormant ? `no activity for ${age(since(p.at))}` : p.commits || !p.started ? `last active ${age(since(p.at))} ago` : ""].filter(Boolean).join(" · ");
}

const folderName = f => f === "." ? "top of the repository" : `${f}/`;

const approvalOf = stack => ({
  pending: "awaiting approval", consolidated: "approved together", individual: "approved individually",
})[stack.approval];

const sessionName = a => a.session ? `${a.name} · ${a.session}` : `${a.name} (session unknown)`;

function line(p) {
  const note = brief(p), dot = el("i", `dot ${p.state}${p.dormant ? " dormant" : ""}${p.trouble ? " trouble" : ""}`);
  dot.setAttribute("aria-hidden", "true");
  const track = el("button", "fold", view.track === p.name ? "Stop following" : "Follow branch");
  track.type = "button";
  track.dataset.track = p.name;
  track.dataset.key = `track ${p.name}`;
  const d = more(`piece ${p.name}`, "",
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
  d.className = `piece${p.trouble ? " bad" : `${p.mends ? " hotfix" : ""}${p.first ? " first" : ""}`}${view.me && personOf(p) === view.me ? " mine" : ""}`;
  d.firstElementChild.append(dot, el("span", "title", p.title), el("span", "detail by", [p.author, note].filter(Boolean).join(" · ")), el("span", "time", age(since(p.at)).replace("under ", "<")));
  return d;
}

const places = { draft: "in progress", back: "handed back", review: "to approve", held: "held", ready: "queued", aside: "set aside", checking: "being checked" };

// elsewhere says where the rest of a stack is.
export function elsewhere(rest) {
  const counts = new Map();
  for (const p of rest) counts.set(places[p.state], (counts.get(places[p.state]) ?? 0) + sizeOf([p]));
  const n = sizeOf(rest), [[place]] = counts;
  return `${n} more of this stack ${counts.size > 1 ? `: ${[...counts].map(([where, m]) => `${m} ${where}`).join(", ")}` : `${n > 1 ? "are" : "is"} ${place}`}`.replace(" :", ":");
}

// stack draws the work that builds on each other as one, from its base up. What of it isn't
// listed here is in another stretch, so it is folded and doesn't count here.
function stack(key, group, here) {
  const held = holder(group), why = apart(group) ? "not handed over" : held ? held.why : "on its way";
  const draw = pieces => pieces.flatMap(p => [...others(p).map(m => member(p, m)), line(p)]), rest = group.filter(p => !here.includes(p));
  return el("section", "stack", el("h4", "", `Stack of ${sizeOf(group)}`, el("span", "detail", ` ${why}`)), ...draw(group.filter(p => here.includes(p))),
    rest.length ? more(`stack ${key} ${group[0].name}`, elsewhere(rest), ...draw(rest)) : null);
}

// member draws a pull request that lands as a part of other work.
function member(p, m) {
  const dot = el("i", `dot ${p.state}`), link = linked({ text: `#${m.pr}`, url: m.url, note: `· ${m.approved ? "approved" : p.stack.approval === "pending" ? "to approve" : "covered by the stack’s approval"}` });
  dot.setAttribute("aria-hidden", "true");
  return el("div", "piece member", dot, el("span", "title", m.title || m.branch), link);
}

// lines lists exactly these pieces, and those of one stack together.
function lines(key, pieces, first = atFirst) {
  const parts = [], seen = new Set();
  let shown = 0, left = 0;
  for (const p of pieces) {
    if (seen.has(p)) continue;
    const group = p.group ?? [p], here = group.filter(o => pieces.includes(o));
    for (const o of here) seen.add(o);
    parts.push([p.group || p.stack ? stack(key, group, here) : line(p), shown >= first]);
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
    return more(`${by} ${name}`, `${label} · ${plural(of.length, "piece")}`, ...of.map(p => line(p)));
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
  if (view.by && pieces.length) return [el("h2", "", "Work"), ...grouped(pieces, view.by)];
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
