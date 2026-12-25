// Works out what a landing run did from its events, newest first. A run is one go at landing
// some work: it goes on top of the branch, is checked once, and then it lands or it doesn't.
import { length, list } from "./words.js";

const ends = { "work-landed": "landed", "work-returned": "returned", "work-held": "held" };

// around says the same as in groups.go: a run, the one it was split from, and those that what
// it left undone was tried in next. It takes all events, newest first.
export function around(id, all) {
  const found = new Set([id]), left = new Set();
  for (const e of all.toReversed()) {
    if (e.run === id && e.branch) left[["work-landed", "work-returned"].includes(e.kind) ? "delete" : "add"](e.branch);
    else if (e.run && left.delete(e.branch)) found.add(e.run);
    if (e.run === id && e.from) found.add(e.from);
    if (e.from === id) found.add(e.run);
  }
  return [...found];
}

// runOf also looks at other events, to find what became of the work that it left undone.
export function runOf(id, steps, all = steps) {
  const inOrder = steps.toReversed(), end = inOrder.find(e => e.kind === "run-ended"), first = inOrder.find(e => e.run === id) ?? inOrder[0];
  const work = new Map(), checks = new Map();
  for (const e of inOrder) {
    if (e.kind.startsWith("check-")) {
      const c = checks.get(e.check) ?? { name: e.check, state: "running", failed: 0 };
      checks.set(e.check, c);
      if (e.kind === "check-started") Object.assign(c, { state: "running", started: e.time, reused: false });
      else if (e.kind === "check-skipped") {
        // Without evidence it passed on the same files before, maybe in this run.
        if (!e.evidence) Object.assign(c, c.state === "passed" ? {} : { state: "passed", reused: true, seconds: undefined });
        // The stage says this once more about the commit that lands.
        else if (c.state === "running" && !c.started) Object.assign(c, { state: "passed", evidence: e.evidence, own: e.evidence === e.commit });
      } else {
        Object.assign(c, { state: e.kind.slice(6), seconds: e.seconds });
        if (c.state === "failed") c.failed++;
      }
      continue;
    }
    if (!e.branch) continue;
    const w = work.get(e.branch) ?? { branch: e.branch };
    work.set(e.branch, Object.assign(w, { title: e.title || w.title || e.branch, by: e.by || w.by }));
    if (ends[e.kind] && e.run === id) Object.assign(w, { how: ends[e.kind], commit: e.commit, why: e.why });
  }
  const landed = [...work.values()].filter(w => w.how === "landed").length;
  let state = landed ? "landed" : end?.state ?? "running";
  const from = steps.find(e => e.from)?.from, into = around(id, all).filter(other => other !== id && other !== from);
  if (state === "running" && into.length) state = "interrupted"; // trib was stopped before it could say so
  for (const w of work.values()) w.again = !w.how && all.some(e => e.branch === w.branch && into.includes(e.run));
  const last = inOrder.findLast(e => e.run === id) ?? inOrder.at(-1);
  // Checks that didn't get to an answer were still running when it ended.
  if (state !== "running") for (const c of checks.values()) if (c.state === "running") c.state = "waiting";
  return { id, state, from, into, work: [...work.values()], checks: [...checks.values()], base: steps.findLast(e => e.base)?.base,
    failed: end?.checks ?? [], why: end?.why, began: first.time, seconds: state === "running" ? null : (new Date(last.time) - new Date(first.time)) / 1000, last };
}

export const failedRun = run => ["split", "failed", "stopped"].includes(run.state);

// headlineOf says in one line what became of it.
export function headlineOf(run) {
  const n = run.work.length, one = run.work[0]?.title ?? "Nothing", them = n === 1 ? one : `${n} together`;
  const failed = run.failed.length ? `failed ${list(run.failed)}` : "couldn’t land";
  switch (run.state) {
    case "landed": {
      const landed = run.work.filter(w => w.how === "landed"), rest = n - landed.length;
      return `Landed ${landed.length === 1 ? landed[0].title : `${landed.length} together`}${rest ? `, ${rest} didn’t` : ""}`;
    }
    case "running": return `Checking ${them}`;
    case "passed": return `${them} passed, to land next`;
    case "split": return `${them} ${failed}, so trib tried fewer`;
    case "failed": return `${them}: ${run.failed.length ? `${list(run.failed)} failed` : "couldn’t land"}`;
    case "stopped": return `${them} ${failed}, and so does the branch by itself`;
    case "interrupted": return `${them}: interrupted`;
    default: return `${them}: has to be tried again`;
  }
}

// outcomeOf says what became of one piece of its work.
export function outcomeOf(w, run) {
  if (w.how === "landed") return "landed";
  if (w.how === "returned") return "handed back";
  if (w.how === "held") return "held";
  if (run.state === "running") return "";
  if (run.state === "passed") return "passed";
  return w.again ? "tried again" : "went back in the queue";
}

export function noteOf(c) {
  if (c.reused) return c.failed ? "failed, but had passed before" : "had passed already";
  if (c.evidence) return c.own ? "had passed already" : `skipped, evidence in ${c.evidence.slice(0, 8)}`;
  if (c.state === "waiting") return "not finished";
  const took = c.seconds ? `${c.state} in ${length(c.seconds)}` : c.state;
  return c.state === "passed" && c.failed ? `failed, then ${took}` : c.state === "running" && c.failed ? "failed, trying again" : took;
}

// aside returns what a text says about something besides its title and branch, or "" if it
// doesn't name it.
export function aside(text, title, branch = "") {
  const at = text.indexOf(title);
  if (at < 0) return "";
  const before = text.slice(0, at).replace(/:?\s*$/, "").toLowerCase();
  const after = text.slice(at + title.length).replace(branch ? ` (${branch})` : "", "").replace(/^[:,]?\s+/, "");
  return [before, after].filter(Boolean).join(after.startsWith("as ") ? " " : ": ");
}
