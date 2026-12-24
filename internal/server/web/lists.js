// Lists the work in a stretch of the river, or what a search finds.
import { checksText } from "./flow.js";
import { view } from "./view.js";
import { closedOf, linkOf, runsOf } from "./work.js";
import { age, el, length, plural, short, since } from "./words.js";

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

// brief is what a line says beside the title.
function brief(p) {
  if (p.restack) return "needs restacking";
  if (p.blockedBy) return `waits for ${p.blockedBy}`;
  if (p.why) return p.state === "held" && p.below ? `waits for ${p.below.pull ? `#${p.below.pull.number}` : `“${p.below.title}”`}` : p.why;
  if (p.stack) return `#${p.pull.number} · ${p.stack.members.length} PRs · ${approvalOf(p.stack)}`;
  if (p.state === "review" && p.below?.pull) return `#${p.pull.number} on #${p.below.pull.number}`;
  if (p.pull) return `#${p.pull.number}${p.state === "closed" ? ` ${p.pull.state}` : ""}`;
  if (p.state === "draft") return `${p.commits ? plural(p.commits) : "no commits yet"}${p.on ? ", stacked" : ""}`;
  return "";
}

function progress(p) {
  if (p.state === "closed") return p.handed ? "handed over, but doesn’t land" : "its branch is still there";
  if (p.handed) return { back: `handed back ${age(since(p.at))} ago`, held: `held for ${age(since(p.at))}`, checking: `being checked for ${length(Math.max(1, Math.floor(since(p.at))))}`,
    review: "lands once it is approved" }[p.state] ?? `waiting for ${age(since(p.at))}`;
  return [p.started ? `started ${age(since(p.started))} ago` : "", p.commits ? plural(p.commits) : "no commits yet",
    p.quiet || p.dormant ? `no activity for ${age(since(p.at))}` : p.commits || !p.started ? `last active ${age(since(p.at))} ago` : ""].filter(Boolean).join(" · ");
}

const folderName = f => f === "." ? "top of the repository" : `${f}/`;

const approvalOf = stack => ({
  pending: "awaiting approval", consolidated: "approved together", individual: "approved individually",
})[stack.approval];

function line(p) {
  const note = brief(p), dot = el("i", `dot ${p.state}${p.dormant ? " dormant" : ""}${p.trouble ? " trouble" : ""}`);
  dot.setAttribute("aria-hidden", "true");
  const track = el("button", "fold", view.track === p.name ? "Stop following" : "Follow branch");
  track.type = "button";
  track.dataset.track = p.name;
  track.dataset.key = `track ${p.name}`;
  const d = more(`piece ${p.name}`, "",
    el("p", "detail", `${p.name} · ${p.author} · ${progress(p)}`),
    p.folders?.length ? el("p", "detail", `changes ${p.lines ? `${plural(p.lines, "line")} in ` : ""}${p.folders.map(folderName).join(", ")}`) : null,
    p.ring ? el("p", "detail", checksText(p)) : null,
    p.evidence ? el("p", "detail", "Evidence for this tip · ", p.passed.map(name => `${name} @ ${short(p.evidence[name])}`).join(", ")) : null,
    p.unproven?.length ? el("p", "detail", `No matching evidence · ${p.unproven.join(", ")}`) : null,
    p.on ? el("p", "detail", `Builds on ${p.on}${p.onSource ? ` (${p.onSource})` : ""}`) : null,
    p.above.length ? el("p", "detail", `${p.above.length} more ${p.above.length > 1 ? "build" : "builds"} on it`) : null,
    p.stack ? linked({ ...linkOf(p.pull), note: approvalOf(p.stack) }) : linked(linkOf(p.pull)), p.state === "closed" ? null : track,
    ...(p.stack?.members ?? []).map(m => linked({ text: `#${m.pr}`, url: m.url,
      note: [m.title || m.branch, short(m.sha), m.approved ? "approved" : p.stack.approval === "pending" ? "awaiting review" : "covered by stack approval"].join(" · ") })),
    p.why ? el("p", "why", p.why) : null,
    p.next ? el("p", "detail", p.next) : null,
    p.output ? more(`output ${p.name}`, "Output", el("pre", "", p.output)) : null);
  d.className = `piece${p.trouble ? " bad" : ""}`;
  d.firstElementChild.append(dot, el("span", "title", p.title), el("span", "detail by", [p.author, note].filter(Boolean).join(" · ")), el("span", "time", age(since(p.at)).replace("under ", "<")));
  return d;
}

function lines(key, pieces, first = atFirst) {
  const rest = pieces.slice(first);
  return [...pieces.slice(0, first).map(line), rest.length ? more(`rest ${key}`, `Show ${rest.length} more`, ...rest.map(line)) : null];
}

const heading = (text, note) => el("h3", "part", text, note ? el("span", "detail", ` ${note}`) : null);
const none = text => el("p", "none", text);

// grouped lists who or what has the most first. Work in two folders is in both.
function grouped(pieces, by) {
  const groups = new Map();
  for (const p of pieces) for (const name of by === "folder" ? p.folders?.length ? p.folders : [""] : [p.author]) groups.set(name, [...groups.get(name) ?? [], p]);
  return [...groups].sort((a, b) => b[1].length - a[1].length || a[0].localeCompare(b[0]))
    .map(([name, of]) => more(`${by} ${name}`, `${by === "folder" ? name ? folderName(name) : "no files yet" : name} · ${plural(of.length, "piece")}`, ...of.map(line)));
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
      asleep.length ? more("dormant", `${asleep.length === 1 ? "1 branch" : `${asleep.length} branches`} with nothing new for over a day`, ...asleep.map(line)) : null, ...left];
  }
  const forge = data.queue.forge;
  const warning = stretch.key === "review" && forge?.error ? el("p", "why", `can’t ask ${forge.from}: ${forge.error}`) : null;
  if (stretch.stacks?.length) {
    const groups = stretch.stacks.map(group => el("section", "review-stack",
      heading(`Stack · #${group[0].pull.number}`, `· ${group.length} to approve`),
      ...lines(`stack ${group[0].name}`, group)));
    return [title, warning, ...groups, ...(stretch.singles.length ?
      [heading("Other pull requests"), ...lines("review", stretch.singles)] : [])];
  }
  return [title, warning, ...lines(stretch.key, of)];
}

// matcher returns what tells whether work matches a search, or null without one.
export function matcher(text) {
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  return words.length ? p => {
    const all = [p.title, p.name, p.author, p.on, p.blockedBy, p.next,
      ...((p.stack?.members ?? []).flatMap(m => [m.branch, m.title, m.sha, `#${m.pr}`])), ...Object.values(p.evidence ?? {}), ...(p.passed ?? []), ...(p.unproven ?? []), p.pull ? `#${p.pull.number}` : "", ...(p.folders ?? []).map(folderName)].join(" ").toLowerCase();
    return words.every(w => all.includes(w));
  } : null;
}

// overview lists some of all work that is on its way, the closest to landing first. Asked is
// the work that is listed under what needs a person.
export function overview(upper, pieces, asked) {
  const of = closedOf(pieces), rest = upper.map(s => ({ ...s, pieces: s.pieces.filter(p => !asked.has(p)) })).filter(s => s.pieces.length).reverse();
  if (!of.length && !rest.length) return [];
  return [el("h2", "", "Work"),
    ...rest.flatMap(s => [heading(s.name, s.note), ...lines(s.key, s.pieces, 3)]),
    of.length ? more("closed", plural(of.length, "closed pull request"), ...lines("closed", of)) : null];
}

export function listMatches(stretches, matches, by) {
  const found = stretches.flatMap(s => s.pieces).filter(matches);
  const title = el("h2", "", found.length === 1 ? "1 match" : `${found.length} matches`, found.length ? el("span", "detail", " lit up in the river") : null);
  if (!found.length) return [title, none("Nothing that is on its way matches. Try part of a title, a name or a folder.")];
  if (by) return [title, ...grouped(found, by)];
  return [title, ...stretches.flatMap(s => {
    const here = s.pieces.filter(matches);
    return here.length ? [heading(s.name), ...lines(`found ${s.key}`, here)] : [];
  })];
}
