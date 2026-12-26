// Shows what is behind a dial: how it was before, and what it comes from. The past comes from
// history.json, which is only asked for while somebody looks.
import { below } from "./address.js";
import { dialsOf, took } from "./dials.js";
import { dayStart, hours, kinds, landings, laterName, laterRuns, runs, saved, ticks, unproven } from "./history.js";
import { flakes, outages } from "./parts.js";
import { rangeOf } from "./parts/dials.js";
import { causes } from "./parts/causes.js";
import { chevron, dot, line } from "./parts/line.js";
import { columns, key, measure, scatter, small, strip } from "./parts/chart.js";
import { clock, day as dayTime, el, list, madeBy, plural } from "./words.js";

let known = null, head = "", asking = "", problem = "";

// dialOf returns which dial a view is about, or "".
export const dialOf = show => show.startsWith("dial ") ? show.slice(5) : "";

// follow gets the past if somebody looks at a dial, and again once something else landed or was checked.
export async function follow(dial, data, changed) {
  // The checks after landing end without anything else landing.
  const now = [data.commits[0]?.sha, ...data.stages.slice(1).map(s => s.timings?.[0]?.time)].join(" ");
  if (!dial || head === now || asking) return;
  asking = now;
  try {
    const reply = await fetch(below("history.json"), { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok) throw new Error((await reply.text()).trim() || reply.status);
    known = await reply.json();
    problem = "";
  } catch (err) {
    problem = `Can’t get what was before: ${err.message}`;
  }
  head = asking; // not over and over if it can't be had
  asking = "";
  changed();
}

// show uses a past that somebody has already.
export const show = past => { known = past; };

const hour = 3600e3;
const dayName = (day, now) => day === dayStart(now) ? "Today" : day === dayStart(dayStart(now) - 1) ? "Yesterday" : new Date(day).toLocaleDateString([], { weekday: "short" });
const hourName = at => new Date(at).toLocaleTimeString([], { hour: "numeric" }).replace(/\s?([ap])\.?m\.?$/i, (_, half) => half.toLowerCase());
const levelsOf = (most, text = took) => {
  const all = ticks(most), top = all.at(-1);
  return { top, levels: all.map(s => ({ y: s / top, text: text(s) })) };
};
const part = (title, text, ...what) => el("section", "behind", title ? el("h2", "", title) : null, text ? el("p", "detail", text) : null, ...what);

function everyLanding(past, now) {
  const c = landings(past.landings, now);
  if (!c) return part("Every landing", "Nothing landed in the last three days.");
  const { top, levels } = levelsOf(c.slowest.seconds), x = at => .012 + .976 * (at - c.from) / Math.max(1, c.to - c.from), y = s => s / top;
  const [today, ...before] = c.days.toReversed(), said = d => `${took(d.usual)} ${["today", "yesterday"][[now, dayStart(now) - 1].findIndex(t => dayStart(t) === d.day)] ?? `on ${new Date(d.day).toLocaleDateString([], { weekday: "long" })}`}`;
  // A day's name needs room, so one that just began or is almost over has none.
  const marks = c.days.map(d => ({ x: Math.max(0, x(d.day)), text: dayName(d.day, now) })).filter((m, i, all) => (all[i + 1]?.x ?? 1.05) - m.x > .16);
  const text = `Half of the work landed within ${said(today)}${before.length ? `. Before that it was ${list(before.map(said))}` : ""}.`;
  return part("Every landing", text,
    scatter({ says: text, levels, marks, dots: c.dots.map(d => ({ x: x(d.at), y: y(d.seconds), title: `${d.title}: ${took(d.seconds)}, ${clock(d.at)}` })),
      lines: c.lines.map(l => l.map(u => ({ x: x(u.at), y: y(u.seconds) }))), note: { x: x(c.slowest.at), y: y(c.slowest.seconds), text: `slowest, ${took(c.slowest.seconds)}` } }),
    key([["", "one piece of work"], ["usual", "usual"]]));
}

function whereItGoes(past) {
  const c = hours(past.landings);
  if (!c) return null;
  const { top, levels } = levelsOf(Math.max(1, ...c.hours.map(h => h.total)) * 1.12), there = kinds.filter(([k]) => c.whole[k] >= 1), whole = Math.max(.001, c.whole.total);
  const text = `${Math.round(100 * c.whole.queue / whole)}% is waiting in line. Work took ${took(c.whole.total)} on average in these hours, and the checks were ${took(c.whole.checks)} of that.`;
  return part("Where that time goes", text,
    columns({ says: text, levels, all: c.hours.map(h => ({ at: hourName(h.at), apart: h.apart, text: h.total < 60 ? took(h.total) : `${Math.round(h.total / 60)}m`, title: there.map(([k, name]) => `${took(h[k])} ${name}`).join(", "),
      parts: kinds.map(([k]) => ({ kind: k, size: h[k] / top })) })) }),
    key(there.toReversed().map(([k, name]) => [k, name])));
}

function eachHour(past, now) {
  const last = new Date(now).setMinutes(0, 0, 0), all = Array.from({ length: 10 }, (_, i) => last - (9 - i) * hour);
  const counts = all.map(at => past.landings.filter(l => new Date(l.time).setMinutes(0, 0, 0) === at).length), most = Math.max(4, ...counts) * 1.15;
  const text = `${plural(counts.reduce((a, b) => a + b, 0), "piece")} of work landed in the last ten hours.`;
  return part("Landed each hour", text, columns({ says: text, levels: [], all: all.map((at, i) => ({ at: hourName(at), text: counts[i] || "", parts: [{ kind: "", size: counts[i] / most }] })) }));
}

// trendOf puts into words where the time of a check goes.
function trendOf(c) {
  const t = c.trend;
  if (!t) return { way: "", text: "too few runs to tell" };
  if (t.way === "steady") return { way: t.way, text: "steady" };
  const slower = t.way === "slower", more = `It took ${took(t.was)} before the last ten runs.`;
  return { way: t.way, text: `${Math.round(100 * (slower ? t.by - 1 : 1 - t.by))}% ${t.way}`,
    more: t.shared == null ? more : t.shared ? `${more} Most other checks got ${t.way} too, so it is probably the workers.` : `${more} Most other checks didn’t get ${t.way}, so it is probably the check itself.` };
}

// trends sums that up.
function trends(all) {
  const of = way => all.filter(c => c.trend?.way === way).map(c => c.name), said = ["slower", "faster"].filter(way => of(way).length).map(way => `${list(of(way))} got ${way}.`);
  return said.length ? said.join(" ") : all.some(c => c.trend) ? "None got slower or faster." : "";
}

function beforeLanding(past) {
  const all = runs(past.landings, past.checks);
  if (!all.length) return part("Before landing", "Landing ran no checks in the last three days.");
  return everyRun("Before landing", `Work waits for these. ${trends(all)}${trends(all) && " "}Each dot is a time that landing ran it, oldest first. The number is the usual time of the last ten, and each has its own scale.`, all);
}

function afterLanding(past) {
  if (!past.later.length) return null;
  const all = laterRuns(past.later), not = past.later.filter(c => !c.runs.length).map(laterName);
  return everyRun("After landing", ["A version goes through these once its work has landed, so landing never waits for them and the dial leaves them out.", trends(all), not.length ? `${list(not)} didn’t run lately.` : ""].filter(Boolean).join(" "), all);
}

function everyRun(title, text, all) {
  if (!all.length) return part(title, text);
  return part(title, text,
    el("ul", "measures", ...all.map(c => {
      const x = i => (i + .5) / c.runs.length, y = s => .9 * s / c.slowest;
      return measure(c.name, took(c.usual), `slowest ${took(c.slowest)}`, small({ says: `${c.name} ran ${plural(c.runs.length, "time")}, the last in ${took(c.last)}`,
        dots: c.runs.map((r, i) => ({ x: x(i), y: y(r.seconds), odd: r.odd, title: `${took(r.seconds)}, ${clock(r.time)}` })), lines: [c.runs.map((r, i) => ({ x: x(i), y: y(r.usual) }))] }), trendOf(c));
    })),
    key([["", "one run"], ["usual", "usual"], ["odd", "far slower than usual"]]));
}

function whatEvidenceSaved(past) {
  const c = saved(past.landings, past.checks), all = c.ran + c.kept, most = Math.max(1, ...c.each.map(o => o.ran + o.kept));
  if (!c.runs || !all) return null;
  return part("What evidence saved", `Landing didn’t have to run ${took(c.kept)} of checks, ${Math.round(100 * c.kept / all)}% of them, because they had passed on the same files already. ${c.none} of ${plural(c.runs, "run")} had nothing left to check.`,
    el("ul", "measures", ...c.each.map(o => measure(o.name, took(o.kept), `of ${took(o.ran + o.kept)}`, strip(`${took(o.kept)} not run again, ${took(o.ran)} run`, [{ kind: "kept", size: o.kept / most }, { kind: "ran", size: o.ran / most }])))),
    key([["kept", "not run again"], ["ran", "had to run"]]));
}

// leading makes a line lead to a commit, if the page goes back that far.
const leading = (commits, sha, what) => {
  const leads = commits.some(c => c.sha === sha), node = line(leads ? "button" : "div", what);
  if (leads) Object.assign(node, { type: "button" }).dataset.show = node.dataset.key = `commit ${sha}`;
  return node;
};

function withoutEvidence(past, commits, now) {
  const c = unproven(past.landings), name = "Work without evidence", latest = 5;
  if (!c) return [];
  const most = 1.15 * Math.max(...c.days.map(d => d.of)), count = d => `${d.without} of ${d.of}`;
  const [last, ...before] = c.days.toReversed(), said = d => `${count(d)} ${{ Today: "today", Yesterday: "yesterday" }[dayName(d.day, now)] ?? `on ${new Date(d.day).toLocaleDateString([], { weekday: "long" })}`}`;
  const text = `${said(last)} came without evidence${before.length ? `. Before that it was ${list(before.map(said))}` : ""}. The checks it needed ran while landing. Work committed with trib commit has evidence. Changes that no check needs don’t count.`;
  return [part(name, text,
    columns({ says: text, levels: [], all: c.days.map(d => ({ at: dayName(d.day, now), text: count(d), title: `${count(d)} came without evidence`, parts: [{ kind: "without", size: d.without / most }, { kind: "", size: (d.of - d.without) / most }] })) }),
    key([["without", "without evidence"], ["", "with evidence"]])), c.work.length ? part("The latest without evidence", "", el("ul", "", ...c.work.slice(0, latest).map(l => el("li", "", leading(commits, l.commit, { sign: dot("landed"), title: l.title, by: madeBy(l), time: dayTime(l.time), loud: true }))))) : null];
}

function whatFailed(past) {
  if (!past.failed.length) return part("Runs that landed nothing", "None, as far as the events go back.");
  return part("Runs that landed nothing", "", el("ul", "", ...past.failed.map(f => {
    const b = line(f.run ? "button" : "div", { sign: dot("trouble"), title: f.among > 1 ? `${f.among} pieces of work together` : f.title, by: f.checks?.length ? `${list(f.checks)} failed` : "", time: clock(f.time), loud: true });
    if (f.run) Object.assign(b, { type: "button" }).dataset.show = b.dataset.key = `run ${f.run}`;
    return el("li", "", b);
  })));
}

// guidance says what to do before anything else, because that is what somebody opens a dial for.
function guidance(d) {
  if (d.causes.length) return part(d.off ? "Why, and what to do" : "What it comes from", "", causes(d.causes, d.level));
  if (d.off) return part("Why, and what to do", "trib found nothing that explains it. See below when it began, and what else changed then.");
  return d.none || !d.normal ? null : el("p", "none", "Nothing to do: this is as it should be.");
}

// onTheWay has what a version goes through before people can promote it. How long that takes is
// with all the other checks.
function onTheWay(stages) {
  if (!stages.length) return null;
  const says = { checking: "checking now", failed: "failed", stuck: "can’t get an answer" };
  const more = el("button", "fold", "How long each check takes");
  more.type = "button";
  more.dataset.show = more.dataset.key = "dial checks";
  return part("What a new version waits for", "", el("ul", "", ...stages.map(s => {
    const b = line("button", { sign: dot({ checking: "checking", failed: "trouble", stuck: "trouble" }[s.state] ?? "landed"), title: s.name, by: [says[s.state] ?? "", !s.tagged ? "nothing passed yet" : s.behind ? `the newest that passed is ${plural(s.behind)} behind` : "passed on the newest commit"].filter(Boolean).join(" · "), end: chevron(), loud: true });
    b.type = "button";
    b.dataset.show = b.dataset.key = `stage ${s.name}`;
    return el("li", "", b);
  })), more);
}

// view draws all that is behind a dial.
export function view(data, dial, now = Date.now()) {
  const d = dialsOf(data).find(o => o.key === dial), past = known, later = data.stages.slice(1);
  if (!d) return [el("p", "none", "trib doesn’t measure this here.")];
  const top = part(d.name, `Now: ${d.value}. ${rangeOf(d)}`), about = part("What this measures", d.about);
  const waits = past ? null : el("p", "none", problem || "Loading");
  const all = { landing: () => [past && eachHour(past, now), ...outages(data.stages.slice(0, 1))], wait: () => past ? [everyLanding(past, now), whereItGoes(past)] : [], checks: () => past ? [beforeLanding(past), afterLanding(past), whatEvidenceSaved(past), ...withoutEvidence(past, data.commits, now)] : [],
    first: () => [past && whatFailed(past), ...data.stages.map(flakes)], ready: () => [onTheWay(later.slice(0, later.findLastIndex(s => s.environment))), ...outages(later)] };
  return [top, guidance(d), dial === "ready" ? null : waits, ...all[dial](), about].filter(Boolean);
}

