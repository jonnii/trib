// Lists what happened, newest first. trib says it in the same words as trib events does.
import { view } from "./view.js";
import { el } from "./words.js";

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

// happened takes in new events, newest first.
export function happened(some) {
  if (!events) return;
  const last = events[0]?.n ?? 0;
  events = [...some.filter(e => e.n > last && matches(e)), ...events];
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

const bad = new Set(["work-returned", "check-failed", "stage-failed", "stage-stuck", "landing-stuck", "line-stopped", "commit-reverted", "commits-quarantined"]);
const good = new Set(["work-landed", "stage-passed", "environment-changed", "line-started", "landing-unstuck", "stage-unstuck"]);

// line draws one. Those that are about something in the river can be picked, to see where
// that is.
function line(e, spot) {
  const at = new Date(e.time);
  const time = el("time", "time", at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }));
  time.dateTime = e.time;
  const bad_ = bad.has(e.kind) || e.kind === "promotion-changed" && ["failed", "refused"].includes(e.state);
  const picked = spot?.n === e.n, place = e.branch || e.commit ? el("button", "", time, el("span", "text", e.text)) : el("div", "", time, el("span", "text", e.text));
  if (place.matches("button")) {
    place.type = "button";
    place.dataset.event = e.n;
    place.dataset.key = `event ${e.n}`;
    place.setAttribute("aria-pressed", String(picked));
  }
  return el("li", bad_ ? "event bad" : good.has(e.kind) ? "event good" : "event", place,
    picked && !spot.found ? el("p", "detail", "That isn’t in the river any more.") : null);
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
  for (const e of events) {
    const day = new Date(e.time).toDateString();
    if (days.at(-1)?.day !== day) days.push({ day, lines: [] });
    days.at(-1).lines.push(line(e, spot));
  }
  const name = day => day === new Date().toDateString() ? "Today"
    : new Date(day).toLocaleDateString([], { weekday: "long", day: "numeric", month: "long" });
  return [...days.flatMap(d => [el("h3", "part", name(d.day)), el("ul", "events", ...d.lines)]),
    problem ? el("p", "none", `Can’t get more: ${problem}`) : null,
    more ? button("Show older ones", "older") : null];
}
