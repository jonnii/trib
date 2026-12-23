// Lists what happened, newest first. trib says it in the same words as trib events does.
import { view } from "./view.js";
import { el } from "./words.js";

// What is here is about the search in find. It is empty until somebody looks.
let events = null, more = false, find = "", asked = 0, problem = "";

const matches = (e, words) => words.every(w => `${e.text} ${e.by ?? ""} ${e.commit ?? ""}`.toLowerCase().includes(w));
const wordsOf = text => text.toLowerCase().split(/\s+/).filter(Boolean);

async function fetchSome(changed) {
  const mine = ++asked, before = events?.at(-1)?.n ?? 0;
  try {
    const reply = await fetch(`events.json?${new URLSearchParams({ before, find })}`, { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok) throw new Error(`trib serve answered ${reply.status}`);
    const some = await reply.json();
    if (mine !== asked) return; // somebody searches for something else by now
    events = [...events ?? [], ...some.events];
    more = some.more;
    problem = "";
  } catch (err) {
    if (mine !== asked) return;
    problem = err.message;
  }
  changed();
}

// look makes sure that there is something to show.
export function look(changed) {
  if (events && find === view.find) return;
  if (!events && asked && find === view.find) return; // it is on its way
  events = null;
  more = false;
  find = view.find;
  fetchSome(changed);
}

export const older = changed => fetchSome(changed);
export const again = changed => { events = null; fetchSome(changed); };

// happened takes in new events, newest first.
export function happened(some) {
  if (!events) return;
  const last = events[0]?.n ?? 0, words = wordsOf(find);
  events = [...some.filter(e => e.n > last && matches(e, words)), ...events];
}

// fresh looks for events that this page wasn't told about.
export async function fresh(changed) {
  if (!events) return;
  const about = find;
  try {
    const reply = await fetch(`events.json?${new URLSearchParams({ find })}`, { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok || about !== find) return;
    happened((await reply.json()).events);
    changed();
  } catch { /* it is asked again soon */ }
}

const bad = new Set(["work-returned", "check-failed", "stage-failed", "stage-stuck", "landing-stuck", "line-stopped", "commit-reverted", "commits-quarantined"]);
const good = new Set(["work-landed", "stage-passed", "environment-changed", "line-started", "landing-unstuck", "stage-unstuck"]);

function line(e) {
  const at = new Date(e.time);
  const time = el("time", "time", at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }));
  time.dateTime = e.time;
  const bad_ = bad.has(e.kind) || e.kind === "promotion-changed" && ["failed", "refused"].includes(e.state);
  return el("li", bad_ ? "event bad" : good.has(e.kind) ? "event good" : "event", time, el("p", "", e.text));
}

function button(label, act) {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.key = b.dataset.events = act;
  return b;
}

export function draw() {
  if (!events) return [problem ? el("p", "none", `Can’t get the events: ${problem} `, button("Try again", "again")) : el("p", "none", "Loading")];
  if (!events.length) return [el("p", "none", find ? "Nothing that happened has those words." : "Nothing has been written down yet. trib watch does that.")];
  const days = [];
  for (const e of events) {
    const day = new Date(e.time).toDateString();
    if (days.at(-1)?.day !== day) days.push({ day, lines: [] });
    days.at(-1).lines.push(line(e));
  }
  const name = day => day === new Date().toDateString() ? "Today"
    : new Date(day).toLocaleDateString([], { weekday: "long", day: "numeric", month: "long" });
  return [...days.flatMap(d => [el("h2", "part", name(d.day)), el("ul", "events", ...d.lines)]),
    problem ? el("p", "none", `Can’t get more: ${problem}`) : null,
    more ? button("Show older ones", "older") : null];
}
