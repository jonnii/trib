// Draws the machines that run the checks, if trib watch hands them to others: how busy they
// are, and for those who pick that, what each one runs and what waits.
import { printedBy } from "./parts.js";
import { line } from "./parts/line.js";
import { median } from "./history.js";
import { gateOf } from "./rows.js";
import { el, length, list, plural, short, since } from "./words.js";

const poolOf = data => data.queue?.worker?.pool ?? null;
// How places are drawn below the name of the stretch: as squares of this many pixels, smaller if
// there are many. Above the most of the last, each worker is one square, and then only a number.
const sizes = [{ most: 16, side: 14, gap: 3 }, { most: 60, side: 9, gap: 2 }], mostWorkers = 90;
// The room for them, and what is between two workers. page.css has the same.
const wide = 126, between = 8, row = 17;

// Up to this many workers have a heading each in the list, and more a line.
const mostApart = 6;

const waitingOf = pool => Object.values(pool.waiting ?? {}).reduce((a, b) => a + b, 0);
const busyOf = w => w.jobs?.length ?? 0;

// usualOf says how many seconds a job usually takes on a worker, or 0. Runs of trib commit don't
// count, as they are on the machines of those who make the work, which can be far faster.
export function usualOf(data, job) {
  const runs = kind => data.stages.filter(s => !kind || s.name === kind).flatMap(s => s.timings ?? []).filter(t => t.by !== "commit").flatMap(t => t.checks).filter(c => c.name === job.check && c.state === "passed" && c.seconds).map(c => c.seconds);
  const own = runs(job.kind);
  return median(own.length ? own : runs()) ?? 0;
}

// isSlow is for a job that takes far longer than it usually does, as it may be stuck.
export function isSlow(data, job) {
  const usual = usualOf(data, job);
  return usual > 0 && since(job.since) > Math.max(1.8 * usual, usual + 60);
}

// place is a square that fills up as its job gets to the time that it usually takes.
function place(busy, part = 1) {
  const n = el("i", busy ? "place busy" : "place");
  if (busy) n.style.setProperty("--part", `${Math.round(100 * Math.min(1, Math.max(.15, part)))}%`);
  return n;
}

const placeOf = (data, job) => job ? place(true, since(job.since) / (usualOf(data, job) || 1)) : place(false);

// rowsOf is how many rows blocks of these widths take.
function rowsOf(widths) {
  let rows = 1, x = 0;
  for (const w of widths) {
    if (x && x + w > wide) rows++, x = 0;
    x += w + between;
  }
  return rows;
}

// squares draws all places, those of one worker together, and says how high that is.
function squares(data, workers, room) {
  const size = sizes.find(s => room <= s.most);
  if (!size && workers.length > mostWorkers) return null;
  const { side, gap } = size ?? sizes.at(-1), per = Math.floor((wide + gap) / (side + gap));
  const node = el("span", "places", ...size ? workers.map(w => el("span", "worker", ...Array.from({ length: w.most }, (_, i) => placeOf(data, w.jobs?.[i]))))
    : [el("span", "worker", ...workers.map(w => place(busyOf(w) > 0, busyOf(w) / w.most)))]);
  node.style.setProperty("--place", `${side}px`);
  node.style.setProperty("--gap", `${gap}px`);
  const lines = size ? Math.max(rowsOf(workers.map(w => Math.min(w.most, per) * (side + gap) - gap)), Math.ceil(room / per)) : Math.ceil(workers.length / per);
  return { node, tall: lines * (side + 4) + 8 };
}

// places says how busy the workers are and how much room that takes, or nothing if the checks
// run where trib watch does.
export function places(data) {
  const pool = poolOf(data);
  if (!pool) return null;
  const busy = pool.workers.reduce((n, w) => n + busyOf(w), 0), room = pool.workers.reduce((n, w) => n + w.most, 0), waiting = waitingOf(pool);
  const more = Math.max(0, (pool.wanted ?? 0) - pool.workers.length); // on their way
  const slow = pool.workers.flatMap(w => w.jobs ?? []).filter(j => isSlow(data, j)).length;
  // Without any work, there may be none because none is needed.
  const none = !more && !pool.workers.length && (pool.wanted == null || waiting), nobody = pool.workers.length && pool.no_taker?.length;
  const news = none ? "no workers" : nobody ? `none takes ${list(pool.no_taker)}` : waiting ? `${plural(waiting, "check")} waiting` : more ? `${more} starting` : "";
  const drawn = pool.workers.length ? squares(data, pool.workers, room) : null;
  drawn?.node.setAttribute("role", "img");
  drawn?.node.setAttribute("aria-label", `${plural(pool.workers.length, "worker")}, ${busy} of ${room} places busy`);
  const words = [pool.workers.length && room > 6 ? el("span", "detail", `${busy} of ${room} busy`) : null, news ? el("span", none || nobody ? "detail trouble" : "detail", news) : null,
    slow ? el("span", "detail", `${slow} very slow`) : null].filter(Boolean);
  return { nodes: [...drawn ? [drawn.node] : [], ...words], tall: (drawn?.tall ?? 0) + row * words.length };
}

// what says what a job is for.
function what(data, job) {
  if (job.aside) return "in the background: finding what broke, or checking again from nothing";
  const c = data.commits.find(c => c.sha === job.commit);
  if (c) return c.title;
  return job.kind === gateOf(data)?.name ? "work about to land" : job.commit ? short(job.commit) : "";
}

function jobLine(data, job, runs) {
  const usual = usualOf(data, job), slow = runs && isSlow(data, job);
  return line("li", { sign: runs ? placeOf(data, job) : place(false), title: [printedBy(job.check, job.tape), job.kind !== job.check ? el("span", "detail", ` for ${job.kind}`) : null],
    by: [what(data, job), usual ? `${slow ? "far longer than the usual" : "usually"} ${length(Math.max(1, Math.round(usual)))}` : ""].filter(Boolean).join(" · "), time: length(Math.max(1, Math.floor(since(job.since)))), loud: true }, slow ? "slow" : "");
}

// crewLine is one worker among many: its places, and what it runs.
function crewLine(data, w, name, more) {
  const jobs = (w.jobs ?? []).map(j => {
    const slow = isSlow(data, j);
    return el("span", slow ? "job slow" : "job", printedBy(j.check, j.tape), el("span", "detail", ` ${length(Math.max(1, Math.floor(since(j.since))))}${slow ? `, usually ${length(Math.round(usualOf(data, j)))}` : ""}`));
  });
  return el("li", "", el("b", "", name), el("span", "worker", ...Array.from({ length: w.most }, (_, i) => placeOf(data, w.jobs?.[i]))),
    el("span", "running", ...jobs, more ? el("span", "detail", more) : null));
}

const takes = w => Object.entries(w.take).map(([kind, n]) => `${kind === "other" ? "anything else" : kind} ×${n}`).join(", ");

// namesOf shortens the names of workers to their last part, if that still tells them apart.
export function namesOf(workers) {
  const last = workers.map(w => w.name.split("-").at(-1));
  return new Map(workers.map((w, i) => [w, new Set(last).size === last.length && workers.length > 1 && last[i] ? last[i] : w.name]));
}

export function view(data) {
  const pool = poolOf(data);
  if (!pool) return [el("h2", "", "Workers"), el("p", "none", "Checks run on the machine that trib watch is on, or it hasn’t reported for a while.")];
  const waiting = waitingOf(pool), named = pool.next ?? [], names = namesOf(pool.workers);
  const same = new Set(pool.workers.map(takes)).size === 1, idle = pool.workers.filter(w => !busyOf(w));
  const busy = pool.workers.reduce((n, w) => n + busyOf(w), 0), room = pool.workers.reduce((n, w) => n + w.most, 0);
  // What has run longest is first, as that is where something may be stuck.
  const oldest = w => Math.max(...w.jobs.map(j => since(j.since)));
  const working = pool.workers.filter(busyOf).sort((a, b) => oldest(b) - oldest(a));
  const about = w => ` ${busyOf(w)} of ${w.most} busy${same ? "" : ` · takes ${takes(w)}`}`;
  return [el("h2", "", "Workers", el("span", "number", ` ${pool.workers.length}`)),
    pool.workers.length ? el("p", "detail", `${busy} of ${room} places busy${same ? `. ${pool.workers.length > 1 ? "Each" : "It"} takes ${takes(pool.workers[0])}` : ""}.`)
      : el("p", pool.wanted == null || waiting ? "why trouble" : "none", "No workers are connected, so no checks run until one is."),
    waiting ? el("h3", "part", "Waiting for a worker", el("span", "detail", ` ${waiting}`)) : null,
    pool.no_taker?.length && pool.workers.length ? el("p", "why trouble", `No worker takes ${list(pool.no_taker)}, so ${pool.no_taker.length > 1 ? "those wait" : "that waits"} until one does.`) : null,
    pool.crowded ? el("p", "why trouble", `trib tries up to ${pool.crowded} batches of work at once, but there can be only ${plural(pool.room, "worker")}, so they slow each other down. Lower -groups or allow more workers.`) : null,
    waiting ? el("ul", "jobs", ...named.map(j => jobLine(data, j, false))) : null,
    waiting > named.length ? el("p", "detail", `and ${waiting - named.length} more`) : null,
    working.length && pool.workers.length > mostApart ? el("h3", "part", "Running", el("span", "detail", ` ${busy}`)) : null,
    working.length && pool.workers.length > mostApart ? el("ul", "crew", ...working.map(w => crewLine(data, w, names.get(w), same ? "" : `takes ${takes(w)}`)))
      : working.length ? el("div", "", ...working.map(w => el("section", "", el("h3", "part", names.get(w), el("span", "detail", about(w))), el("ul", "jobs", ...w.jobs.map(j => jobLine(data, j, true)))))) : null,
    idle.length ? el("h3", "part", "Nothing to do", el("span", "detail", ` ${idle.length}`)) : null,
    idle.length ? el("p", "detail", idle.map(w => `${names.get(w)}${same ? "" : ` (takes ${takes(w)})`}`).join(", ")) : null];
}
