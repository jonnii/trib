// Draws the machines that run the checks, if trib watch hands them to others: how busy they
// are, and for those who pick that, what each one runs and what waits.
import { printedBy } from "./parts.js";
import { gateOf } from "./rows.js";
import { el, length, list, plural, short, since } from "./words.js";

const poolOf = data => data.queue?.worker?.pool ?? null;
// More than this at once is a number instead of a place for each job.
const mostPlaces = 6;

const levelOf = (data, kind) => data.stages.findIndex(s => s.name === kind);
const waitingOf = pool => Object.values(pool.waiting ?? {}).reduce((a, b) => a + b, 0);

function place(data, job) {
  const n = el("i", job ? "place busy" : "place"), level = job ? levelOf(data, job.kind) : -1;
  if (level >= 0) n.style.setProperty("--level", `var(--level-${level})`);
  return n;
}

// places says how busy the workers are, or nothing if the checks run where trib watch does.
export function places(data) {
  const pool = poolOf(data);
  if (!pool) return null;
  const busy = pool.workers.reduce((n, w) => n + (w.jobs?.length ?? 0), 0), room = pool.workers.reduce((n, w) => n + w.most, 0), waiting = waitingOf(pool);
  const more = Math.max(0, (pool.wanted ?? 0) - pool.workers.length); // on their way
  // Without any work, there may be none because none is needed.
  const none = !more && !pool.workers.length && (pool.wanted == null || waiting), nobody = pool.workers.length && pool.no_taker?.length;
  const news = none ? "no workers" : nobody ? `none takes ${list(pool.no_taker)}` : waiting ? `${plural(waiting, "check")} waiting` : more ? `${more} starting` : "";
  const boxes = el("span", "places", ...room > mostPlaces ? [el("span", "detail", `${busy} of ${room} busy`)]
    : pool.workers.map(w => el("span", "worker", ...Array.from({ length: w.most }, (_, i) => place(data, w.jobs?.[i])))));
  boxes.setAttribute("role", "img");
  boxes.setAttribute("aria-label", `${plural(pool.workers.length, "worker")}, ${busy} of ${room} places busy`);
  return [pool.workers.length ? boxes : null, news ? el("span", none || nobody ? "detail trouble" : "detail", news) : null];
}

// what says what a job is for.
function what(data, job) {
  if (job.aside) return "in the background: finding what broke, or checking again from nothing";
  const c = data.commits.find(c => c.sha === job.commit);
  if (c) return c.title;
  return job.kind === gateOf(data)?.name ? "work about to land" : job.commit ? short(job.commit) : "";
}

function jobLine(data, job, runs) {
  const li = el("li", "job", place(data, runs ? job : null), el("span", "title", printedBy(job.check, job.tape), job.kind !== job.check ? el("span", "detail", ` for ${job.kind}`) : null),
    el("span", "time", length(Math.max(1, Math.floor(since(job.since))))), el("span", "detail by", what(data, job)));
  return li;
}

export function view(data) {
  const pool = poolOf(data);
  if (!pool) return [el("h2", "", "Workers"), el("p", "none", "Checks run on the machine that trib watch is on, or it hasn’t reported for a while.")];
  const takes = w => Object.entries(w.take).map(([kind, n]) => `${kind === "other" ? "anything else" : kind} ×${n}`).join(", ");
  const waiting = waitingOf(pool), named = pool.next ?? [];
  return [el("h2", "", "Workers"),
    pool.workers.length ? null : el("p", pool.wanted == null || waiting ? "why trouble" : "none", "No workers are connected, so no checks run until one is."),
    ...pool.workers.flatMap(w => [
      el("h3", "part", w.name, el("span", "detail", ` ${w.jobs?.length ?? 0} of ${w.most} busy · takes ${takes(w)}`)),
      w.jobs?.length ? el("ul", "jobs", ...w.jobs.map(j => jobLine(data, j, true))) : el("p", "none", "Nothing to do")]),
    waiting ? el("h3", "part", "Waiting for a worker", el("span", "detail", ` ${waiting}`)) : null,
    pool.no_taker?.length && pool.workers.length ? el("p", "why trouble", `No worker takes ${list(pool.no_taker)}, so ${pool.no_taker.length > 1 ? "those wait" : "that waits"} until one does.`) : null,
    waiting ? el("ul", "jobs", ...named.map(j => jobLine(data, j, false))) : null,
    waiting > named.length ? el("p", "detail", `and ${waiting - named.length} more`) : null];
}
