// Lists what happened, newest first. trib says it in the same words as trib events does.
import { view } from "./view.js";
import { el, list } from "./words.js";

// What is here is about the search in find, and about one piece of work, commit or stage if
// one is picked. It is empty until the first ones are there.
let events = null, more = false, asked = 0, problem = "", complete = false;
let find = "", about = {};

const wordsOf = text => text.toLowerCase().split(/\s+/).filter(Boolean);
// matches says the same as wanted.has in live.go.
const matches = e => wordsOf(find).every(w => `${e.text} ${e.by ?? ""} ${e.commit ?? ""}`.toLowerCase().includes(w))
  && (!about.work || e.branch === about.work) && (!about.stage || e.stage === about.stage)
  && (!about.commit || e.commit === about.commit || (e.commits ?? []).includes(about.commit));
const query = before => new URLSearchParams({ find, ...about, ...(before ? { before } : {}) });

async function fetchSome(changed, before = 0) {
  const mine = ++asked;
  try {
    const reply = await fetch(`events.json?${query(before)}`, { signal: AbortSignal.timeout(60_000) });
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
  events = events?.filter(matches) ?? null;
  more = complete = false;
  fetchSome(changed);
}

export const older = changed => fetchSome(changed, events.at(-1)?.n);
export const again = changed => fetchSome(changed);

// happened takes in new events, newest first. Some that are here may be among them, because
// it turned out what they are a step of.
export function happened(some) {
  if (!events) return;
  const last = events[0]?.n ?? 0, again = new Map(some.map(e => [e.n, e]));
  events = [...some.filter(e => e.n > last && matches(e)), ...events.map(e => again.get(e.n) ?? e)];
}

// fresh looks for events that this page wasn't told about.
export async function fresh(changed) {
  if (!complete) return;
  const mine = asked;
  try {
    const reply = await fetch(`events.json?${query()}`, { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok || mine !== asked) return;
    happened((await reply.json()).events);
    changed();
  } catch { /* it is asked again soon */ }
}

export const numbered = n => events?.find(e => e.n === n);

// landing returns the commit that work landed as after an event about it. A branch can land
// more than once, so it is the first after that.
export const landing = e => e.branch && events.findLast(l => l.kind === "work-landed" && l.branch === e.branch && l.n >= e.n)?.commit;

const bad = new Set(["work-returned", "check-failed", "stage-failed", "stage-stuck", "landing-stuck", "line-stopped", "commit-reverted", "commits-quarantined", "evidence-disproved"]);
const good = new Set(["work-landed", "stage-passed", "environment-changed", "line-started", "landing-unstuck", "stage-unstuck"]);

const isBad = e => bad.has(e.kind) || e.kind === "promotion-changed" && ["failed", "refused"].includes(e.state);
const isGood = e => good.has(e.kind) || e.kind === "promotion-changed" && e.state === "done";
const colorOf = e => isBad(e) ? "event bad" : isGood(e) ? "event good" : "event";
const isCheck = e => e.kind.startsWith("check-");

function clock(e) {
  const at = new Date(e.time);
  const time = el("time", "time", at.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }));
  time.dateTime = e.time;
  time.title = at.toLocaleTimeString();
  return time;
}

// knot is the dot of an event on the line that joins them all.
const knot = () => {
  const n = el("i", "knot");
  n.setAttribute("aria-hidden", "true");
  return n;
};

const gone = (e, spot) => spot?.n === e.n && !spot.found ? el("p", "detail", "That isn’t in the river any more.") : null;

// line draws an event that stands alone. Those that are about something in the river can
// be picked, to see where that is.
function line(e, spot) {
  const place = el(e.branch || e.commit ? "button" : "div", "", knot(), el("span", "text", e.text), clock(e));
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
    failed.size && !isBad(now) ? el("p", "detail failure", [...failed].map(([name, times]) =>
      `${name} failed${times > 1 ? ` ${times} times` : ""}${["check-passed", "check-skipped"].includes(latest.get(name)) ? ", then passed" : latest.get(name) === "check-started" ? ", trying again" : ""}`).join(" · ")) : null];
}

// stepText leaves out what the entry says already.
const stepText = e => isCheck(e) ? e.text.slice(Math.max(0, e.text.lastIndexOf(`: ${e.check} `) + 2)) : e.text;

// entry draws something with its steps, which are there when people open it.
function entry(it, spot) {
  if (it.steps.length === 1) return line(it.steps[0], spot);
  const now = standing(it), d = el("details", "", el("summary", "", knot(), el("span", "text", now.text), el("span", "detail count", `${it.steps.length} steps`), clock(it.steps[0])),
    el("ol", "", ...it.steps.map(e => el("li", colorOf(e), el("div", "", el("span", "text", stepText(e)), clock(e))))));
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
  if (!events.length) return [el("p", "none", !complete ? "Loading" : find ? "Nothing that happened has those words."
    : Object.keys(about).length ? "Nothing has been written down about this." : "Nothing has been written down yet. trib watch does that.")];
  const days = [];
  for (const it of entries()) {
    const day = new Date(it.steps[0].time).toDateString();
    if (days.at(-1)?.day !== day) days.push({ day, lines: [] });
    days.at(-1).lines.push(entry(it, spot));
  }
  const name = day => day === new Date().toDateString() ? "Today"
    : new Date(day).toLocaleDateString([], { weekday: "long", day: "numeric", month: "long" });
  return [...days.flatMap(d => [el("h3", "part", name(d.day)), el("ul", "events", ...d.lines)]),
    problem ? el("p", "none", `Can’t get more: ${problem}`) : null,
    more ? button("Show older ones", "older") : null];
}
