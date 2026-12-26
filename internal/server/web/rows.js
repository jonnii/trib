// Turns a snapshot into the rows of the branch, newest first. It runs down through the
// stages it has passed. Work that hasn't landed is in work.js.
//
// A row is a group's heading or something that happened, most often a commit. Its stages are
// those that are there, its meta is news about it, and what is only said about a commit once
// somebody picks it is left to page.js. These say how it is drawn:
//   lane   0 for the branch, 1 for what was quarantined, 2 for hotfixes, or none if it isn't
//          on the page
//   level  the last stage the water below it has passed, or -1
//   water  "bad" or "maybe" where the branch was or may be broken, "moving" where it is
//          being checked
//   mark   what its dot shows, count included
import { verdict } from "./dials.js";
import { age, day, length, list, plural, short, since } from "./words.js";
import { baseOf, hotfixesOf, runsHotfix } from "./hotfixes.js";
import { going } from "./promote.js";
import { asks, landing } from "./work.js";

// Something is news for an hour. After that, it folds up.
const news = 3600;
// This many rows of the branch stay as they are, however old.
const unfolded = 12;
// Fewer commits than this aren't worth folding.
const worthFolding = 4;
// More than this that landed together share a row.
const fewTogether = 3;

export const troubled = s => ["failed", "stuck", "quiet"].includes(s.state) || s.clean?.failed?.length > 0;
export const failing = s => s.checks.filter(c => c.state === "failed").map(c => c.name);
export const outage = s => s.outages?.[0] && !s.outages[0].ended ? s.outages[0] : null;
const lasted = o => o.ended ? (new Date(o.ended) - new Date(o.began)) / 1000 : since(o.began);
export const quarantineOf = data => data.queue?.quarantine ?? null;

// justQuarantined returns the commit that quarantined others, if the last report is still
// about those.
function justQuarantined(data) {
  const s = data.stages.find(s => !s.environment), i = data.commits.findIndex(c => c.quarantined?.length);
  return s?.behind && i >= 0 && data.commits.findIndex(c => c.sha === s.target) > i ? data.commits[i] : null;
}

export function openQuarantine(data) {
  const quarantine = quarantineOf(data), just = justQuarantined(data);
  if (quarantine && !quarantine.ended) return quarantine;
  return just ? { commit: just.sha, suspects: just.quarantined } : null;
}

// gateOf returns the stage that work has to pass to land.
export function gateOf(data) {
  const gate = data.stages.find(s => !s.environment);
  return justQuarantined(data) ? { ...gate, state: "waiting", target: "", searches: [], outages: gate.outages?.filter(o => o.ended), checks: gate.checks.map(c => ({ name: c.name, state: "waiting" })) } : gate;
}

// blame says what is known about a stage that failed: since when it is broken, what trib does
// about that and what is left for people. Goes is what goes on or doesn't meanwhile.
function blame(s, title, goes, unharmed) {
  const o = outage(s), all = s.searches ?? [], open = all.filter(q => !q.answer), found = all.filter(q => q.answer);
  const lasts = o ? `for ${age(since(o.began))}` : "", among = Math.max(0, ...open.map(q => q.among));
  const sure = found.filter(q => q.culprit), left = sure.filter(q => !q.fix || q.fix.startsWith("not ")), names = [...new Set(left.map(q => short(q.culprit)))];
  const retried = o && !all.length && s.state !== "failed";
  const you = open.length || !all.length ? { first: "Nothing to do yet." } : left.length ? { first: `Fix or revert ${list(names)}.`, text: goes }
    : sure.length ? { first: "Nothing to do yet." } : { first: "Somebody has to look at it.", text: goes };
  return { title, bad: true, text: "", facts: [
    { about: "Broken", text: [lasts, among > 1 ? `since one of ${plural(among)}` : ""].filter(Boolean).join(", ") || "since the last check" },
    { about: "Trib", text: open.length ? among > 1 ? "is testing them to find which one" : "is finding out what broke it" : found.length ? `says ${found.map(q => `${found.length > 1 ? `${q.check}: ` : ""}${q.answer}${q.fix ? `, ${q.fix}` : ""}`).join("\n")}`
      : retried ? o.commit === s.target ? "is trying again, in case it was a fluke" : "is checking what came after it" : "doesn’t know yet what broke it" },
    { about: "You", first: you.first, text: [you.text, unharmed].filter(Boolean).join(" ") }] };
}

// pause says what a person has paused. Nothing is wrong then, so it isn't bad.
function pause(q) {
  const { landing, new: work } = q?.pause ?? {};
  if (!landing && !work) return null;
  const by = p => `by ${p.by} for ${age(since(p.time))}${p.why ? `: ${p.why}` : ""}`;
  const both = landing && work, same = both && landing.by === work.by && landing.why === work.why;
  return { title: both ? "The queue is paused" : landing ? "Landing is paused" : "New work is paused", bad: false, text: "", facts: [
    { about: "Paused", text: both && !same ? `landing ${by(landing)}\nnew work ${by(work)}` : by(landing ?? work) },
    { about: "Trib", text: both ? "lands nothing and takes no new work. Hotfixes still go through" : landing ? "still takes work, and lands it after the pause. Hotfixes go through" : "lands what is queued, and takes nothing new" },
    { about: "You", text: "Run trib resume to end this." }] };
}

// headline says in a few words how things are, and whether they need someone. It has facts
// instead of a text if something failed.
export function headline(data) {
  const name = data.branch.replace(/^origin\//, "");
  const gate = gateOf(data), q = data.queue, quarantine = openQuarantine(data);
  const fine = data.stages.filter(s => s.environment && s.state === "passed").map(s => s.name);
  const unharmed = fine.length ? `${list(fine)} still ${fine.length > 1 ? "run" : "runs"} what passed.` : "";
  const say = (title, bad, ...text) => ({ title, bad, text: text.filter(Boolean).join(" ") });

  // Without it, all the rest is about some time ago.
  const silent = q?.worker?.state === "quiet" ? q.worker.updated : "";
  if (silent) return { title: "Trib watch has gone quiet", bad: true, text: "", facts: [
    { about: "Broken", text: `Nothing has been heard for ${age(since(silent))}. The rest of this page is from before that` },
    { about: "You", first: "Look at the machine that runs trib watch.", text: ["Nothing lands until it is back.", unharmed].filter(Boolean).join(" ") }] };
  const stop = q?.stopped;
  if (stop) return { title: "The line is stopped", bad: true, text: "", facts: [
    { about: "Broken", text: `for ${age(since(stop.since))}: ${list(stop.checks)} ${stop.checks.length > 1 ? "fail" : "fails"} on ${short(stop.commit)}, which passed before` },
    { about: "Trib", text: "tries again by itself, and lands nothing until that passes" },
    { about: "You", first: "Look outside the repository.", text: ["The cause is probably there.", unharmed].filter(Boolean).join(" ") }] };
  const stuck = data.stages.find(s => s.state === "stuck");
  if (stuck) return say(`${stuck.name} can’t be checked`, true, stuck.error);
  if (q?.error) return say("Nothing can land", true, q.error);
  const quiet = data.stages.find(s => s.state === "quiet");
  if (quiet) return say(`${quiet.name} has gone quiet partway through a check`, true, why(quiet));
  if (gate?.state === "failed") return blame(gate, `${list(failing(gate)) || gate.name} failed on ${name}`, "Nothing lands until then.", unharmed);
  if (gate && outage(gate) && gate.behind) return blame(gate, `${list(outage(gate).checks)} failed on ${name}`, "", unharmed);
  const later = data.stages.find(s => s.state === "failed" && s.name !== gate?.name);
  if (later) return blame(later, later.environment ? `${later.name} is failing ${list(failing(later))}` : `${list(failing(later))} failed on ${name}`, "Work still lands.", unharmed);
  const unclean = data.stages.find(s => s.clean?.failed?.length);
  if (unclean) return say(`${list(unclean.clean.failed)} passed on ${name}, but not when checked again from nothing`, true, why(unclean));
  const paused = pause(q);
  if (paused) return paused;
  if (quarantine) return say("Work can land again", false,
    `${plural(quarantine.suspects.length)} ${quarantine.suspects.length > 1 ? "are" : "is"} in quarantine while trib finds out what broke ${name}. The good ones come back by themselves.`, unharmed);

  // Nothing moves these until someone hands over the branch below them.
  const missing = [...new Set((q?.requests ?? []).filter(r => r.state === "held" && r.on && !q.requests.some(b => b.branch === r.on)).map(r => r.on))]
    .filter(on => !q.branches?.some(b => b.name === on && asks(b.pull)));
  const unasked = (q?.requests ?? []).filter(r => r.state === "held" && r.why?.includes("Open a pull request")).length;
  const todo = [
    q?.worker?.only_checks && q.requests?.length ? `${plural(q.requests.length, "piece")} of work ${q.requests.length > 1 ? "wait" : "waits"}, because landing is off.` : "",
    unasked ? `${plural(unasked, "piece")} of work ${unasked > 1 ? "need" : "needs"} a pull request before a person can approve ${unasked > 1 ? "them" : "it"}.` : "",
    data.skipped?.length ? `trib watch doesn’t know ${list(data.skipped)} in trib.yaml and goes on without ${data.skipped.length > 1 ? "them; they need" : "it; it needs"} a newer trib there.` : "",
    q?.forge?.error ? `trib can’t ask ${q.forge.from} about pull requests, so new work waits.` : "",
    missing.length ? `Work is waiting for ${missing.length > 3 ? `${missing.length} branches` : list(missing)}, which ${missing.length > 1 ? "aren’t" : "isn’t"} handed over.` : ""];
  const idle = q?.worker?.pool?.wanted == null && q?.worker?.pool?.workers.length === 0;
  if (gate && !gate.tagged) return say("Nothing is verified yet", false, idle ? "No workers are connected, so no checks run until one is." : "", ...todo);
  const pending = gate?.behind && gate.state !== "passed" ? `${plural(gate.behind)} ${gate.behind > 1 ? "aren’t" : "isn’t"} checked yet.` : "";
  // Main is fine, so what matters is whether work goes through. Nobody has to look at main for that.
  const flows = verdict(data);
  if (flows?.off) return { ...say(flows.title, flows.bad, flows.text, ...todo), next: flows.next, dial: flows.off };
  return say(flows?.title ?? `${name} is healthy`, false, pending, landing(data), ...todo);
}

const lacks = check => `${check} needs files that it doesn’t declare, so it gets all of them until its files or what to ignore in trib.yaml change.`;

// why says what stands in a stage's way.
export function why(s) {
  if (s.state === "stuck") return s.error;
  if (s.clean?.failed?.length) return `${list(s.clean.failed)} passed at ${short(s.clean.commit)}, but not when run from nothing with all files.${(s.clean.broke ?? []).map(b => `\n${b}`).join("")}${(s.short ?? []).map(c => `\n${lacks(c)}`).join("")}`;
  if (s.waiting) return `Waiting, because ${s.waiting}.`;
  if (s.state === "quiet") return `Nothing has been heard for ${age(since(s.updated))}, so trib watch may have stopped.`;
  return (s.searches ?? []).map(q => q.answer
    ? `${q.check}: ${q.answer}${q.fix ? `\n${q.check}: ${q.fix}` : ""}`
    : `${q.check}: finding what broke among ${plural(q.among)}`).join("\n");
}

// rows is what happened on the branch and how far each stage has got.
export function rows(data, opened = new Set()) {
  const { commits, stages } = data, gate = gateOf(data);
  const at = new Map(commits.map((c, i) => [c.sha, i]));
  const level = i => stages.findLastIndex(s => s.tagged && i >= s.behind);
  const facts = commits.map((c, i) => ({ i, commit: c, lane: 0, level: level(i), meta: [] }));
  const incidents = [];
  if (gate) {
    quarantines(data, at, facts, incidents);
    repairs(gate, at, facts, incidents);
    trouble(gate, at, facts);
  }
  let rows = together(facts, stages);
  rows = foldIncidents(rows, incidents, stages, opened);
  rows = foldQuiet(rows, stages);

  // Like the tags in git log, the last stage comes first.
  const beyond = [], hotfixes = new Map();
  for (const t of stages.map((s, n) => tagOf(s, n, data)).reverse()) {
    const row = rows.find(r => r.to >= t.i);
    if (t.hotfix) hotfixes.set(t.name, t);
    else if (row) row.stages = [...row.stages ?? [], t]; else beyond.push(t);
  }
  // Hotfixes are above the commit that they are on top of.
  for (const h of hotfixesOf(data)) {
    const base = rows.findIndex(r => r.to >= h.base), to = rows.find(r => h.to != null && r.to >= h.to);
    if (base < 0) continue;
    for (const f of h.fixes) {
      const has = f.in && rows.find(r => r.commits?.some(c => c.sha === f.in));
      if (has) has.meta = [...has.meta, "has the hotfix"];
    }
    rows.splice(base, 0, ...h.fixes.map(f => ({ key: `hotfix ${f.sha}`, lane: 2, hotfix: { base: rows[base].key, to: to?.key }, waits: f.pending, title: f.title, bad: f.bad, time: "hotfix",
      meta: [f.note], stages: f.runs && hotfixes.has(h.stage) ? [hotfixes.get(h.stage)] : undefined })));
  }
  if (beyond.length) rows.push({ key: "beyond", title: "", meta: beyond.map(t => `${t.name} ${t.text}`), stages: beyond });

  const top = [{ key: "branch", group: data.branch, note: "" }];
  if (gate && gate.behind > 0 && gate.state !== "passed") top.push(now(gate, commits));
  const quarantine = openQuarantine(data);
  if (quarantine) {
    const first = rows.findIndex(r => r.lane != null), checks = data.stages.flatMap(s => s.outages ?? []).find(o => o.quarantine === quarantine.commit)?.checks;
    rows.splice(Math.max(0, first), 0, { key: "sorting", lane: 1, busy: true, mark: "", water: "maybe",
      title: checks ? `Finding what broke ${list(checks)}` : "Finding out what to put back", meta: ["on the side, while work lands"], time: "now" });
  }
  return [...top, ...rows];
}

// now is what is happening to commits that no stage has verified.
function now(s, commits) {
  const batch = s.behind - Math.max(0, commits.findIndex(c => c.sha === s.target)), o = outage(s);
  const title = {
    checking: o?.commit === s.target ? `Trying ${list(o.checks)} again` : `Checking ${plural(batch)}`,
    failed: `${list(failing(s))} failed`, stuck: "Can’t be checked", quiet: "Gone quiet partway through a check",
  }[s.state] ?? `${plural(s.behind)} to be checked`;
  const water = o || s.state === "failed" ? (s.state === "failed" ? "bad" : "maybe") : s.state === "checking" ? "moving" : null;
  return { key: "now", lane: 0, level: -1, mark: "", busy: true, title, water, bad: s.state === "failed",
    meta: [o ? `broken for ${length(lasted(o))}` : ""], time: "now", checks: s.state === "failed" && s.checks.length === 1 ? [] : s.checks, output: s.state === "failed" ? o?.output : "", open: true };
}

// Several stages can be at one commit, so what is said about one of them names it.
const named = s => why(s)?.startsWith(`${s.name}: `) ? why(s) : why(s) && `${s.name}: ${why(s)}`;

// tagOf says where a stage has got to. An environment can run something else than the last
// commit that passed there. Notes are news, and the rest is for people who pick it.
function tagOf(s, n, data) {
  const e = s.environment, gate = s.name === gateOf(data).name;
  const clean = s.clean && !s.clean.failed?.length ? `${short(s.clean.commit)} ${s.clean.random?.length ? "was checked" : "also passed"} from nothing, ${age(since(s.clean.time))} ago.` : "";
  const tag = (i, text, more) => ({ name: s.name, level: n, live: isLive(data.stages, n), i, bad: troubled(s) && !gate, checks: s.checks, clean, ...more,
    text: text + (i >= data.commits.length && (e ? e.running : s.tagged) ? `, ${plural(i)} back` : "") });
  if (!e) {
    if (!s.tagged) return tag(Infinity, "nothing has passed yet");
    const rest = !gate && s.state !== "passed" ? { checking: ", checking what came after", failed: ", what came after fails" }[s.state] ?? "" : "";
    // How the first stage goes on is said above all commits.
    return tag(s.behind, `the newest that passed${rest}`, { checks: s.behind && gate ? null : s.checks,
      notes: [gate ? "" : named(s), ...(s.clean?.random ?? []).map(r => `${r}.`), ...(s.clean?.failed?.length ? [] : (s.short ?? []).map(lacks))] });
  }
  const ready = e.ready ? `${short(e.ready)} passed ${e.after} and is ${plural(e.newer)} newer.` : "";
  const same = e.same ? `${short(e.same)} needn’t go there, since it only changes files that never need a build.` : "";
  if (!e.running) return tag(Infinity, "isn’t known to be running anything", { more: [ready] });
  const how = { passed: "which passed", checking: "checking it now", failed: `where ${list(failing(s))} fails`, stuck: "but can’t be checked", quiet: "but the check has gone quiet" }[s.state] ?? "not checked yet";
  const hotfix = runsHotfix(s) ? `runs hotfix ${short(e.running)}` : "";
  return tag(baseOf(data, s), `${hotfix || `runs ${e.behind >= data.commits.length ? short(e.running) : "this"}`}, ${how}`, { hotfix: Boolean(hotfix), notes: [going(data, s), named(s)],
    more: [s.tagged && s.tagged !== e.running ? `${short(s.tagged)} is the newest that passed.` : "", same, ready], promote: e.deploys || e.ready ? s.name : null });
}

// quarantines moves what was quarantined to its own lane.
function quarantines(data, at, facts, incidents) {
  const back = new Map(facts.flatMap(f => (f.commit.back ?? []).map(sha => [sha, f])));
  for (const f of facts) {
    if (!f.commit.quarantined?.length) continue;
    const o = gateOf(data).outages?.find(o => o.quarantine === f.commit.sha), open = openQuarantine(data)?.commit === f.commit.sha;
    const out = new Map((quarantineOf(data)?.commit === f.commit.sha ? quarantineOf(data).out ?? [] : []).map(l => [l.commit, l.why]));
    for (const sha of o?.out ?? []) if (!out.has(sha)) out.set(sha, "");
    const suspects = f.commit.quarantined.map(sha => facts[at.get(sha)]).filter(Boolean);
    let home;
    for (const s of suspects) {
      const sha = s.commit.sha;
      Object.assign(s, { lane: 1, special: true, mark: "?", quarantine: f.commit.sha });
      if (back.has(sha)) {
        home = back.get(sha);
        Object.assign(s, { mark: "" });
        s.meta.push("quarantined, then put back");
      } else if (out.has(sha)) {
        Object.assign(s, { mark: "×", bad: true });
        s.meta.push(out.get(sha) === "" ? "still in quarantine" : `${out.get(sha)}, so it stays in quarantine`);
      } else s.meta.push("in quarantine");
    }
    Object.assign(f, { special: true, title: "trib went back to the last good point", why: o?.why ? `Why: ${o.why}.` : null,
      meta: [`${plural(f.commit.quarantined.length)} quarantined`] });
    if (home) Object.assign(home, { special: true, home: f.commit.sha, count: home.commit.back.length });
    if (open) continue;
    const from = home?.i ?? f.i, to = Math.max(f.i, ...suspects.map(s => s.i));
    const landed = facts.slice(from, f.i).filter(s => !s.special).length, lost = [...out.keys()].map(sha => facts[at.get(sha)]?.commit.title).filter(Boolean);
    incidents.push({ key: `quarantine ${f.commit.sha}`, from, to, shape: "quarantine", over: o?.ended ?? f.commit.time,
      title: o ? `Broken for ${length(lasted(o))}, then work kept landing` : `${plural(f.commit.quarantined.length)} quarantined`,
      meta: [`${landed} landed while trib sorted out ${plural(f.commit.quarantined.length)}.`,
        lost.length ? `Still in quarantine: ${lost.map(t => `“${t}”`).join(", ")}` : "All of them are back."] });
  }
}

// repairs marks the times when the branch was broken until something landed on it.
function repairs(gate, at, facts, incidents) {
  for (const o of gate.outages ?? []) {
    const fixed = facts[at.get(o.reverted ?? o.fixed)];
    if (!o.ended || o.quarantine || !fixed) continue;
    if (!o.reverted && o.fixed === o.commit) {
      Object.assign(fixed, { special: true, mark: "↻" });
      fixed.meta.push(`${list(o.checks)} failed once, then passed`);
      continue;
    }
    const broke = facts[at.get(o.culprit) ?? at.get(o.commit)];
    if (!broke || broke.i <= fixed.i) continue;
    for (const f of facts.slice(fixed.i + 1, broke.i + 1)) if (!f.lane) Object.assign(f, { special: true, water: "bad" });
    if (o.culprit) {
      broke.mark = "×";
      broke.meta.push(`broke ${list(o.checks)}`);
    }
    const who = o.reverted ? "trib took out the cause" : `${fixed.commit.author} fixed it`;
    fixed.special = true;
    fixed.meta.push(`${list(o.checks)} passes again after ${length(lasted(o))}`);
    if (o.why) fixed.why = `Why: ${o.why}.`;
    incidents.push({ key: `broken ${o.commit}`, from: fixed.i, to: broke.i, shape: "broken", over: o.ended,
      title: `Broken for ${length(lasted(o))}, ${who}`, meta: [`${list(o.checks)} failed${o.culprit ? ` because of “${broke.commit.title}”` : ""}.`] });
  }
}

// trouble marks the commits that may have broken the branch as it is now.
function trouble(gate, at, facts) {
  const o = outage(gate), target = at.get(gate.target) ?? 0;
  if (!gate.behind) return;
  const failed = gate.state === "failed";
  const culprits = new Map((gate.searches ?? []).filter(q => q.culprit).map(q => [q.culprit, q.check]));
  const found = [...culprits.keys()].map(sha => at.get(sha)).filter(i => i < gate.behind);
  const lowest = found.length ? Math.max(...found) : gate.behind - 1;
  for (const f of facts.slice(target, gate.behind)) {
    if (f.lane) continue;
    if (!failed && !o) {
      if (gate.state === "checking") f.water = "moving";
      continue;
    }
    f.special = true;
    if (f.i <= lowest) f.water = failed ? "bad" : "maybe";
    if (culprits.has(f.commit.sha)) {
      Object.assign(f, { mark: "×", bad: true });
      f.meta.push(`broke ${culprits.get(f.commit.sha)}`);
    } else if (!found.length) {
      f.mark = "?";
      f.said = `may have broken ${list(failed ? failing(gate) : o.checks)}`;
    }
  }
  // Newer commits are on top of the broken ones, but nothing is known about them.
}

// together makes one row of commits that landed on the same run of the checks.
function together(facts, stages) {
  const rows = [];
  for (let i = 0; i < facts.length; i++) {
    const f = facts[i], batch = [f];
    if (!f.special && f.commit.together > 1) {
      while (batch.length < f.commit.together) {
        const next = facts[i + 1];
        if (!next || next.special || next.commit.together !== f.commit.together || next.level !== f.level || next.water !== f.water || tagBetween(stages, i, i + 1)) break;
        batch.push(next);
        i++;
      }
    }
    const row = { ...f, key: f.commit.sha, from: f.i, to: facts[i].i, n: batch.length, title: f.title ?? f.commit.title, time: day(f.commit.time), commits: batch.map(b => b.commit) };
    if (batch.length > fewTogether) Object.assign(row, { title: `${batch.length} landed together`, count: batch.length, n: batch.length });
    else if (batch.length > 1) {
      rows.push(...batch.map(b => ({ ...b, key: b.commit.sha, from: b.i, to: b.i, n: 1, title: b.commit.title, time: day(b.commit.time), commits: [b.commit] })));
      continue;
    }
    rows.push(row);
  }
  return rows;
}

const tagBetween = (stages, from, to) => stages.some(s => [s.behind, s.environment?.behind].some(i => i > from && i <= to));

// foldIncidents makes one row of something that is over.
function foldIncidents(rows, incidents, stages, opened) {
  for (const n of incidents) {
    if (since(n.over) < news || tagBetween(stages, n.from, n.to)) continue;
    const first = rows.findIndex(r => r.from === n.from), last = rows.findIndex(r => r.to === n.to);
    if (first < 0 || last < first || rows.slice(first, last + 1).some(r => r.shape || r.fold)) continue;
    if (opened.has(n.key)) rows[first] = { ...rows[first], fold: n.key };
    else rows.splice(first, last - first + 1, { ...n, lane: 0, level: rows[first].level, unfold: n.key, mark: "", time: rows[first].time, n: 0 });
  }
  return rows;
}

// foldQuiet makes one row of a stretch in which nothing went wrong.
function foldQuiet(rows, stages) {
  const folded = rows.slice(0, unfolded);
  let run = [];
  const flush = () => {
    const commits = run.flatMap(r => r.commits);
    if (commits.length < worthFolding || run.length < 2) folded.push(...run);
    else folded.push({ ...run[0], key: `quiet ${commits.at(-1).sha}`, to: run.at(-1).to, n: commits.length, count: commits.length, title: `${commits.length} more commits`, time: `since ${day(commits.at(-1).time)}`, commits });
    run = [];
  };
  for (const r of rows.slice(unfolded)) {
    const plain = !r.special && !r.shape && !r.lane && !r.water;
    if (run.length && (!plain || r.level !== run[0].level || tagBetween(stages, run[0].from, r.from))) flush();
    if (plain) run.push(r); else folded.push(r);
  }
  flush();
  return folded;
}

// isLive says whether a stage is the last one and runs somewhere, so that people use it.
export const isLive = (stages, level) => level === stages.length - 1 && Boolean(stages[level].environment);
