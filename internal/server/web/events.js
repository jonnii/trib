// Lists what happened, newest first. trib says it in the same words as trib events does.
import { below } from "./address.js";
import { view } from "./view.js";
import { mark } from "./parts/icon.js";
import { dot, kind, line } from "./parts/line.js";
import { around, aside, failedRun, headlineOf, noteOf, outcomeOf, runOf } from "./runs.js";
import { clock as when, el, length, list, short } from "./words.js";

// What is here is about the search in find, and about one piece of work, commit, stage or run if
// one is picked. It is empty until the first ones are there.
let events = null, more = false, asked = 0, problem = "", complete = false;
let find = "", about = {};

const wordsOf = text => text.toLowerCase().split(/\s+/).filter(Boolean);

// things says the same as wanted.about in live.go: what the work, commit or run was a step of.
function things(all) {
  if (about.run) return new Set(around(about.run, all).map(id => `run ${id}`));
  if (!about.work && !about.commit) return new Set();
  return new Set(all.filter(e => about.work ? e.branch === about.work : e.commit === about.commit && e.kind === "work-landed").flatMap(e => e.of ?? []));
}

// matching says the same as wanted.has there. It goes by all events that this page knows.
function matching(all) {
  const of = things(all), words = wordsOf(find);
  return e => words.every(w => `${e.text} ${e.by ?? ""} ${e.commit ?? ""}`.toLowerCase().includes(w)) && ((e.of ?? []).some(thing => of.has(thing))
    || !about.run && (!about.work || e.branch === about.work) && (!about.stage || e.stage === about.stage)
      && (!about.commit || e.commit === about.commit || (e.commits ?? []).includes(about.commit)));
}
const query = before => new URLSearchParams({ find, ...about, ...(before ? { before } : {}) });

async function fetchSome(changed, before = 0) {
  const mine = ++asked;
  try {
    const reply = await fetch(below(`events.json?${query(before)}`), { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok) throw new Error(`trib serve answered ${reply.status}`);
    const some = await reply.json();
    if (mine !== asked) return; // people look at something else by now
    // Some may have happened since it was asked.
    const newer = before ? events : (events ?? []).filter(e => e.n > (some.events[0]?.n ?? 0));
    events = [...newer, ...some.events];
    more = some.more;
    complete = true;
    problem = "";
  } catch (err) {
    if (mine !== asked) return;
    problem = err.message;
  }
  changed();
}

// look makes sure that there is something to show about what people picked. Until all of
// that is there, it shows what it has.
export function look(picked, changed) {
  if (asked && find === view.find && JSON.stringify(about) === JSON.stringify(picked)) return;
  find = view.find;
  about = picked;
  events = events?.filter(matching(events)) ?? null;
  more = complete = false;
  fetchSome(changed);
}

export const older = changed => fetchSome(changed, events.at(-1)?.n);
export const again = changed => fetchSome(changed);

// happened takes in new events, newest first. Some that are here may be among them, because
// it turned out what they are a step of.
export function happened(some) {
  if (!events) return;
  const last = events[0]?.n ?? 0, again = new Map(some.map(e => [e.n, e])), matches = matching([...some, ...events]);
  events = [...some.filter(e => e.n > last && matches(e)), ...events.map(e => again.get(e.n) ?? e)];
}

// fresh looks for events that this page wasn't told about.
export async function fresh(changed) {
  if (!complete) return;
  const mine = asked;
  try {
    const reply = await fetch(below(`events.json?${query()}`), { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok || mine !== asked) return;
    happened((await reply.json()).events);
    changed();
  } catch { /* it is asked again soon */ }
}

export const numbered = n => events?.find(e => e.n === n);

// landing returns the commit that work landed as after an event about it. A branch can land
// more than once, so it is the first after that.
export const landing = e => e.branch && events.findLast(l => l.kind === "work-landed" && l.branch === e.branch && l.n >= e.n)?.commit;

const bad = new Set(["work-returned", "run-ended", "check-failed", "stage-failed", "stage-stuck", "landing-stuck", "line-stopped", "commit-reverted", "commits-quarantined", "evidence-disproved"]);
const good = new Set(["work-landed", "stage-passed", "environment-changed", "line-started", "landing-unstuck", "stage-unstuck"]);

const isBad = e => bad.has(e.kind) && !["postponed", "interrupted", "passed"].includes(e.state) || e.kind === "promotion-changed" && ["failed", "refused"].includes(e.state);
const isGood = e => good.has(e.kind) || e.kind === "promotion-changed" && e.state === "done";
const colorOf = e => isBad(e) ? "event bad" : isGood(e) ? `event good${e.kind === "stage-passed" ? " routine" : ""}` : "event";

// What sort of thing happened. One that isn't here has a plain dot.
const signs = {
  "work-started": "branch", "work-pushed": "pushed", "work-handed-over": "queued", "work-dropped": "removed", "work-gone": "removed", "work-checking": "started", "work-held": "held",
  "work-released": "started", "work-returned": "returned", "work-prioritized": "first", "work-landed": "merged", "run-ended": "failed", "pull-opened": "pull", "pull-reviewed": "pull", "pull-closed": "pull",
  "commit-pushed": "commit", "commit-reverted": "returned", "commits-quarantined": "aside", "commits-put-back": "merged", "quarantine-ended": "passed", "branches-deleted": "removed",
  "line-stopped": "alert", "line-started": "started", "landing-stuck": "alert", "landing-unstuck": "started", "stage-stuck": "alert", "stage-unstuck": "started", "evidence-disproved": "alert",
  "stage-checking": "started", "stage-passed": "passed", "stage-failed": "failed", "check-started": "started", "check-passed": "passed", "check-failed": "failed", "check-skipped": "passed",
  "search-started": "search", "search-answered": "search", "environment-changed": "environments", "promotion-changed": "promoted", "hotfix-landed": "hotfix", "settings-skipped": "settings", "settings-known": "settings",
};
const iconOf = e => e.kind === "run-ended" && !isBad(e) ? "passed" : signs[e.kind];
const isCheck = e => e.kind.startsWith("check-");

function clock(e) {
  const at = new Date(e.time);
  const time = el("time", "time", at.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }));
  time.dateTime = e.time;
  time.title = at.toLocaleTimeString();
  return time;
}

// said draws what happened like a line of work: what it is about, who made it, what became of
// it, and how much there is to see. If that isn't about work, the text says all.
function said(tag, { text, title, branch, by }, sign, color, time, count) {
  const became = title && aside(text, title, branch);
  return line(tag, { sign: sign ? kind(sign) : dot(""), title: became ? title : text, by: [became ? by : "", became, became ? branch : "", count].filter(Boolean).join(" · "), time, loud: Boolean(became) && color.includes("bad") }, became ? "" : "plain");
}

const gone = (e, spot) => spot?.n === e.n && !spot.found ? el("p", "detail", "That isn’t in the river any more.") : null;

// single draws an event that stands alone. Those that are about something in the river can
// be picked, to see where that is.
function single(e, spot) {
  const place = said(e.branch || e.commit ? "button" : "div", e, iconOf(e), colorOf(e), clock(e));
  if (place.matches("button")) {
    place.type = "button";
    place.dataset.event = e.n;
    place.dataset.key = `event ${e.n}`;
    place.setAttribute("aria-pressed", String(spot?.n === e.n));
  }
  return el("li", colorOf(e), place, gone(e, spot));
}

// entries puts the steps of one thing together, where its newest step is. An event can be
// a step of several.
function entries() {
  const all = [], known = new Map();
  for (const e of events) {
    if (find || !e.of?.length) { // a search finds single events
      all.push({ steps: [e] });
      continue;
    }
    for (const of of e.of) {
      if (!known.has(of)) all.push(known.set(of, { of, steps: [] }).get(of));
      known.get(of).steps.push(e);
    }
  }
  return all;
}

// standing returns the step that says how things are now. Checks only lead up to that.
function standing({ of, steps }) {
  const says = of.startsWith("landing ") ? e => e.branch && !isCheck(e) : of.startsWith("promotion ") ? e => e.kind === "promotion-changed"
    : e => !isCheck(e) && !e.kind.startsWith("search-") && e.kind !== "environment-changed";
  return steps.find(says) ?? steps[0];
}

const over = new Set(["work-landed", "work-returned", "work-dropped", "work-gone", "stage-passed", "stage-failed", "work-held", "work-handed-over"]);

// notesOf says how the checks are doing, and which ones failed even if that is over.
function notesOf(steps, now) {
  const latest = new Map(), failed = new Map();
  for (const e of steps.filter(isCheck)) {
    if (!latest.has(e.check)) latest.set(e.check, e.kind);
    if (e.kind === "check-failed") failed.set(e.check, (failed.get(e.check) ?? 0) + 1);
  }
  const of = (...kinds) => [...latest].filter(([, kind]) => kinds.includes(kind)).map(([name]) => name);
  const running = over.has(now.kind) || now.kind === "promotion-changed" ? [] : of("check-started"), passed = running.length ? of("check-passed", "check-skipped") : [];
  return [
    running.length || passed.length ? el("p", "detail", [running.length ? `${list(running)} running` : "", passed.length ? `${list(passed)} passed` : ""].filter(Boolean).join(", ")) : null,
    // What was handed back or failed says so itself.
    failed.size && !isBad(now) ? el("p", "detail", [...failed].map(([name, times]) =>
      `${name} failed${times > 1 ? ` ${times} times` : ""}${["check-passed", "check-skipped"].includes(latest.get(name)) ? ", then passed" : latest.get(name) === "check-started" ? ", trying again" : ""}`).join(" · ")) : null];
}

// stepText leaves out what the entry says already.
const stepText = e => isCheck(e) ? e.text.slice(Math.max(0, e.text.lastIndexOf(`: ${e.check} `) + 2)) : e.text;

const steps = (it, text = stepText) => el("ol", "", ...it.steps.map(e => el("li", colorOf(e), el("div", "", el("span", "text", text(e)), clock(e)))));

function link(text, show, key) {
  const b = el("button", "fold", text);
  b.type = "button";
  b.dataset.show = show;
  b.dataset.key = key;
  return b;
}

// runEntry draws a landing run: what became of it, and when people open it, all that it did.
function runEntry(it) {
  const run = runOf(it.of.slice(4), it.steps, events), color = failedRun(run) ? "bad" : ["landed", "passed"].includes(run.state) ? "good" : "";
  const several = run.work.length > 1, part = (name, ...what) => el("section", "", el("h4", "detail", name), ...what);
  const named = id => {
    const other = events.filter(e => e.of?.includes(`run ${id}`)); // it may not be here
    return link(other.length ? headlineOf(runOf(id, other, events)) : "An earlier run", `run ${id}`, `to ${run.id} ${id}`);
  };
  const checked = c => el("li", c.state, mark(c.state), c.name, el("span", "detail", noteOf(c)));
  const work = w => el("li", "", el("p", "", w.title), el("p", "detail",
    [outcomeOf(w, run), w.by].filter(Boolean).join(" · "), w.how === "landed" ? [" · ", link(short(w.commit), `commit ${w.commit}`, `at ${run.id} ${w.commit}`)] : null),
    // One piece says its reason here, and what is about all of them is said once.
    w.why ? el("p", "why", w.why) : null);
  const all = el("details", "steps", el("summary", "", `All ${it.steps.length} steps`), steps(it));
  all.dataset.key = `steps ${run.id}`;
  const d = el("details", "run", said("summary", { text: headlineOf(run), title: several ? "" : run.work[0]?.title, by: run.work[0]?.by }, { landed: "merged", passed: "passed" }[run.state] ?? (color ? "failed" : "started"), color, clock(it.steps[0]), run.seconds != null ? length(run.seconds) : ""),
    el("div", "what",
      run.work.length ? part(several ? `${run.work.length} pieces of work` : "Work", el("ul", "", ...run.work.map(work))) : null,
      run.checks.length ? part("Checks", el("ul", "checks", ...run.checks.map(checked))) : null,
      run.why && !run.work.some(w => w.why === run.why) ? el("p", "why", run.why) : null,
      run.into.length ? part(failedRun(run) ? "Tried after this one failed" : "What came next", el("ul", "", ...run.into.map(id => el("li", "", named(id))))) : null,
      run.from ? part("Split from", el("p", "", named(run.from))) : null,
      run.base ? part("Started from", el("p", "", link(short(run.base), `commit ${run.base}`, `base ${run.id}`), el("span", "detail", ` ${when(run.began)}`))) : null,
      all));
  d.dataset.key = `event ${it.of}`;
  d.dataset.event = (run.work.find(w => w.how === "landed") && it.steps.find(e => e.kind === "work-landed") || it.steps.find(e => e.branch) || it.steps[0]).n;
  const names = several ? el("p", "detail names", run.work.map(w => w.title).join(" · ")) : null;
  return el("li", `event ${color}`.trim(), d, names);
}

// entry draws something with its steps, which are there when people open it.
function entry(it, spot) {
  if (it.of?.startsWith("run ")) return runEntry(it);
  if (it.steps.length === 1) return single(it.steps[0], spot);
  const now = standing(it), d = el("details", "", said("summary", now, iconOf(now), colorOf(now), clock(it.steps[0]), `${it.steps.length} steps`), steps(it));
  d.dataset.key = `event ${it.of}`;
  d.dataset.event = now.n;
  return el("li", colorOf(now), d, ...notesOf(it.steps, now), gone(now, spot));
}

function button(label, act) {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.key = b.dataset.events = act;
  return b;
}

// draw lists them. Spot has the number of the one that was picked, and whether what it is
// about was found in the river.
export function draw(spot) {
  if (!events) return [problem ? el("p", "none", `Can’t get the events: ${problem} `, button("Try again", "again")) : el("p", "none", "Loading")];
  if (!events.length) return [about.run ? link("Back to all events", "events", "all events") : null, el("p", "none", !complete ? "Loading" : find ? "Nothing that happened has those words."
    : about.run && complete ? "That landing run was too long ago, so what it did isn’t kept any more."
    : Object.keys(about).length ? "Nothing has been written down about this." : "Nothing has been written down yet. trib watch does that.")];
  const days = [];
  for (const it of entries()) {
    const day = new Date(it.steps[0].time).toDateString();
    if (days.at(-1)?.day !== day) days.push({ day, lines: [] });
    days.at(-1).lines.push(entry(it, spot));
  }
  const name = day => day === new Date().toDateString() ? "Today"
    : new Date(day).toLocaleDateString([], { weekday: "long", day: "numeric", month: "long" });
  return [about.run ? link("Back to all events", "events", "all events") : null, ...days.flatMap(d => [el("h3", "part", name(d.day)), el("ul", "events", ...d.lines)]),
    problem ? el("p", "none", `Can’t get more: ${problem}`) : null,
    more ? button("Show older ones", "older") : null];
}
