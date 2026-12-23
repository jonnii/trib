// Turns a snapshot into the rows of the river, newest first. Work flows in at the
// top, lands on the branch, and runs down through the stages it has passed.
//
// A row is a group's heading, a stage's tag, or something that happened. These say how
// it is drawn:
//   lane   0 for the branch, 1 for what was quarantined, "in" for work that hasn't landed
//   level  the last stage the water below it has passed, or -1
//   below  the same for a tag, whose level is that of its own stage
//   water  "bad" or "maybe" where the branch was or may be broken, "moving" where it is
//          being checked
//   mark   what its dot shows, count included
import { age, clock, length, list, plural, short, since } from "./words.js";

// Something is news for an hour. After that, it folds up.
const news = 3600;
// This many rows of the branch stay as they are, however old.
const unfolded = 8;
// Fewer commits than this aren't worth folding.
const worthFolding = 4;
// More work than this in the same state is one row, so that the branch stays in sight.
const crowd = 4;
// The same for work that isn't in line yet, which is where people see what is going on.
const crowdOfDrafts = 10;

export const troubled = s => ["failed", "stuck", "quiet"].includes(s.state) || s.clean?.failed?.length > 0;
const failing = s => s.checks.filter(c => c.state === "failed").map(c => c.name);
const outage = s => s.outages?.[0] && !s.outages[0].ended ? s.outages[0] : null;
const lasted = o => o.ended ? (new Date(o.ended) - new Date(o.began)) / 1000 : since(o.began);
const quarantineOf = data => data.queue?.quarantine ?? null;

// justQuarantined returns the commit that quarantined others, if the last report is still
// about those.
function justQuarantined(data) {
  const s = data.stages.find(s => !s.environment), i = data.commits.findIndex(c => c.quarantined?.length);
  return s?.behind && i >= 0 && data.commits.findIndex(c => c.sha === s.target) > i ? data.commits[i] : null;
}

function openQuarantine(data) {
  const quarantine = quarantineOf(data), just = justQuarantined(data);
  if (quarantine && !quarantine.ended) return quarantine;
  return just ? { commit: just.sha, suspects: just.quarantined } : null;
}

// gateOf returns the stage that work has to pass to land.
function gateOf(data) {
  const gate = data.stages.find(s => !s.environment);
  return justQuarantined(data) ? { ...gate, state: "waiting", target: "", searches: [], outages: gate.outages?.filter(o => o.ended), checks: gate.checks.map(c => ({ name: c.name, state: "waiting" })) } : gate;
}

// asks says whether only a person can move a pull request on.
const asks = pull => ["review", "changed"].includes(pull?.state);
// waitsForPerson says the same of work in line. It can also wait for something else first.
const waitsForPerson = r => r.state === "held" && asks(r.pull) && aboutPull(r);
// aboutPull says whether its own pull request is all that holds work back. The link to that
// says so already.
const aboutPull = r => r.pull != null && r.pull.state !== "approved" && [`pull request #${r.pull.number} `, `${list(r.pull.by ?? [])} asked for changes`, `${(r.pull.by ?? []).join(" and ")} asked for changes`].some(w => r.why?.startsWith(w));

function linkOf(p) {
  const by = list(p?.by ?? []);
  return p && { text: `#${p.number}`, url: p.url, note: {
    draft: "is a draft", review: "waits for an approval", changed: `has changed since ${by} approved it`,
    refused: `${by} asked for changes`, approved: `approved by ${by}` }[p.state] };
}

export function rows(data, opened = new Set()) {
  return [...incoming(data), ...branch(data, opened)];
}

// headline says in a few words how things are, and whether they need someone.
export function headline(data) {
  const name = data.branch.replace(/^origin\//, "");
  const gate = gateOf(data), q = data.queue, quarantine = openQuarantine(data);
  const fine = data.stages.filter(s => s.environment && s.state === "passed").map(s => s.name);
  const unharmed = fine.length ? `${list(fine)} still ${fine.length > 1 ? "run" : "runs"} what passed.` : "";
  const say = (title, bad, ...text) => ({ title, bad, text: text.filter(Boolean).join(" ") });

  const stop = q?.stopped;
  if (stop) return say("The line is stopped", true,
    `${list(stop.checks)} now ${stop.checks.length > 1 ? "fail" : "fails"} on ${short(stop.commit)}, which passed before, so the cause is probably outside the repository.`,
    `Nothing lands until that passes. trib tries again by itself, and has been waiting for ${length(since(stop.since))}.`, unharmed);
  const stuck = data.stages.find(s => s.state === "stuck");
  if (stuck) return say(`${stuck.name} can’t be checked`, true, stuck.error);
  if (q?.error) return say("Nothing can land", true, q.error);
  const quiet = data.stages.find(s => s.state === "quiet");
  if (quiet) return say(`${quiet.name} has gone quiet partway through a check`, true, why(quiet));
  if (gate?.state === "failed") return say(`${list(failing(gate)) || gate.name} failed on ${name}`, true,
    why(gate) || "It isn’t known yet what broke it.", unharmed);
  if (gate && outage(gate) && gate.behind) {
    const o = outage(gate);
    return say(`${list(o.checks)} failed on ${name}`, true, o.commit === gate.target
      ? "trib is trying again, in case it was a fluke." : "trib is checking what came after it.", unharmed);
  }
  const later = data.stages.find(s => s.state === "failed" && s.name !== gate?.name);
  if (later) return say(later.environment ? `${later.name} is failing ${list(failing(later))}` : `${list(failing(later))} failed on ${name}`, true, why(later));
  const unclean = data.stages.find(s => s.clean?.failed?.length);
  if (unclean) return say(`${list(unclean.clean.failed)} passed on ${name}, but not when checked again from nothing`, true, why(unclean));
  if (quarantine) return say("Work can land again", false,
    `${plural(quarantine.suspects.length)} ${quarantine.suspects.length > 1 ? "are" : "is"} in quarantine while trib finds out what broke ${name}. The good ones come back by themselves.`, unharmed);

  const back = (q?.requests ?? []).filter(r => r.state === "returned").length;
  const out = quarantineOf(data)?.out ?? [];
  // Nothing moves these until someone hands over the branch below them.
  const stranded = (q?.requests ?? []).filter(r => r.state === "held" && r.on && !q.requests.some(b => b.branch === r.on)).map(r => r.on);
  const asking = [...(q?.branches ?? []).filter(b => asks(b.pull)), ...(q?.requests ?? []).filter(waitsForPerson)].length;
  const unasked = (q?.requests ?? []).filter(r => r.state === "held" && r.why?.includes("Open a pull request")).length;
  const todo = [
    asking ? `${plural(asking, "pull request")} ${asking > 1 ? "wait" : "waits"} for a person’s approval.` : "",
    unasked ? `${plural(unasked, "piece")} of work ${unasked > 1 ? "need" : "needs"} a pull request before a person can approve ${unasked > 1 ? "them" : "it"}.` : "",
    q?.forge?.error ? `trib can’t ask ${q.forge.from} about pull requests, so new work waits.` : "",
    ...new Set(stranded.map(on => `Work is waiting for ${on}, which isn’t handed over.`)),
    back ? `${plural(back, "piece")} of work ${back > 1 ? "were" : "was"} handed back.` : "",
    ...out.map(o => `“${o.title}” is in quarantine until someone fixes it.`)];
  if (gate && !gate.tagged) return say("Nothing is verified yet", false, ...todo);
  const pending = gate?.behind && gate.state !== "passed" ? `${plural(gate.behind)} ${gate.behind > 1 ? "aren’t" : "isn’t"} checked yet.` : "";
  return say(`${name} is healthy`, false, pending, ...(todo.some(Boolean) ? todo : ["Nothing needs you."]));
}

const lacks = check => `${check} needs files that it doesn’t declare, so it gets all of them until its files in trib.yaml change.`;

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

// progress says how far work has got that nobody has handed over.
function progress(b) {
  const parts = [b.started ? `started ${age(since(b.started))} ago` : "", b.commits ? plural(b.commits) : "no commits yet"];
  if (b.state === "quiet") parts.push(`no activity for ${age(since(b.time))}`);
  else if (b.commits || !b.started) parts.push(`last active ${age(since(b.time))} ago`);
  return parts.filter(Boolean).join(" · ");
}

// incoming is the work that hasn't landed. What is next is closest to the branch.
function incoming(data) {
  const q = data.queue, rows = [];
  if (!q) return rows;
  const stacks = q.stacks && q.stacks.from !== q.forge?.from && (q.stacks.error ? `can’t ask ${q.stacks.from} about stacks: ${q.stacks.error}` : `stacks from ${q.stacks.from}`);
  const asking = [
    ...(q.branches ?? []).filter(b => asks(b.pull)).map(b => ({ key: `branch ${b.name}`, title: b.pull.title, pull: b.pull, meta: `${b.name} · ${b.author} · not handed over yet` })),
    ...(q.requests ?? []).filter(waitsForPerson).map(r => ({ key: `request ${r.sha}`, title: r.title, pull: r.pull, meta: `${r.branch} · ${r.author} · lands once it is approved` })),
  ].map(a => ({ key: a.key, lane: "in", kind: "asking", title: a.title, link: linkOf(a.pull), meta: [a.meta] }));
  const draft = b => ({
    key: `branch ${b.name}`, lane: "in", kind: "draft", title: b.title, on: b.on,
    meta: [`${b.name} · ${b.author} · ${progress(b)}`, b.on ? `builds on ${b.on}` : ""], link: linkOf(b.pull) });
  const drafts = stacked((q.branches ?? []).filter(b => b.state !== "dormant" && !asks(b.pull))).map(draft);
  drafts.forEach((d, i) => {
    d.tied = d.on != null && drafts[i + 1]?.key === `branch ${d.on}`;
    if (d.tied) d.meta.pop();
  });
  const items = drafts => drafts.map(d => [d.title, d.on ? `${d.meta[0]} · on ${d.on}` : d.meta[0], d.link]);
  const branches = n => n === 1 ? "1 branch" : `${n} branches`;
  // Nobody is waiting for these, so they never get more than a line.
  const dormant = (q.branches ?? []).filter(b => b.state === "dormant" && !asks(b.pull)).map(draft);
  const asleep = dormant.length ? [{ key: "dormant", lane: "in", kind: "draft", title: `${branches(dormant.length)} with nothing new for over a day`, meta: [], items: items(dormant) }] : [];
  const note = ["not handed over yet", stacks].filter(Boolean).join(" · ");
  // Where work is coming from matters less when something is wrong.
  if (drafts.length > crowdOfDrafts || drafts.length > 1 && (headline(data).bad || openQuarantine(data))) {
    rows.push({ key: "branches", lane: "in", kind: "draft", title: `${branches(drafts.length)} being worked on`, meta: [note], items: items(drafts) }, ...asleep);
  } else if (drafts.length) {
    rows.push({ key: "branches", group: "Being worked on", note }, ...drafts, ...asleep);
  } else rows.push(...asleep);
  if (asking.length) {
    const forge = q.forge?.error ? `can’t ask ${q.forge.from}: ${q.forge.error}` : "a person has to look at these";
    rows.push({ key: "asking", group: "Waiting for approval", note: forge });
    if (asking.length <= crowd) rows.push(...asking);
    else rows.push({ key: "asking all", lane: "in", kind: "asking", count: asking.length, title: plural(asking.length, "pull request"), meta: [],
      items: asking.map(a => [a.title, a.meta[0], a.link]) });
  }
  const words = {
    returned: r => `handed back ${age(since(r.since))} ago`,
    held: r => `held for ${age(since(r.since))}`,
    waiting: r => `waiting for ${age(since(r.time))}`,
    checking: r => `being checked for ${length(Math.max(1, Math.floor(since(r.since))))}`,
  };
  const add = (group, note, ...states) => {
    const these = (q.requests ?? []).filter(r => states.includes(r.state) && !waitsForPerson(r)).reverse();
    if (!these.length) return;
    rows.push({ key: group, group, note });
    // What holds work back already names the branch below it.
    const line = r => [r.branch, r.author, words[r.state](r), r.on && r.state !== "held" ? `builds on ${r.on}` : ""].filter(Boolean).join(" · ");
    if (these.length > crowd && !states.includes("returned")) {
      rows.push({ key: `${group} all`, lane: "in", kind: these[0].state, count: these.length, title: `${plural(these.length, "piece")} of work`,
        meta: [words[these.at(-1).state](these.at(-1))], items: these.map(r => [r.title, r.why && !aboutPull(r) ? `${line(r)}: ${r.why}` : line(r), linkOf(r.pull)]) });
      return;
    }
    for (const r of these) {
      rows.push({ key: `request ${r.sha}`, lane: "in", kind: r.state, title: r.title,
        meta: [line(r)], link: linkOf(r.pull), why: aboutPull(r) ? null : r.why, output: r.output });
    }
  };
  add("Handed back", "to whoever made it", "returned");
  add("Waiting to land", "", "held", "waiting");
  add("Being checked", "lands if it passes", "checking");
  return rows;
}

// stacked puts branches right above the ones they build on.
function stacked(branches) {
  const names = new Set(branches.map(b => b.name)), sorted = [];
  const add = b => {
    branches.filter(c => c.on === b.name).forEach(add);
    sorted.push(b);
  };
  branches.filter(b => !names.has(b.on)).forEach(add);
  return sorted;
}

function branch(data, opened) {
  const { commits, stages } = data, gate = gateOf(data);
  const at = new Map(commits.map((c, i) => [c.sha, i]));
  const level = i => stages.findLastIndex(s => s.tagged && i >= s.behind);
  const facts = commits.map((c, i) => ({ i, commit: c, lane: 0, level: level(i), meta: [`${short(c.sha)} · ${c.author}`] }));
  const incidents = [];
  if (gate) {
    quarantines(data, at, facts, incidents);
    repairs(gate, at, facts, incidents);
    trouble(gate, at, facts);
  }
  let rows = together(facts, stages);
  rows = foldIncidents(rows, incidents, stages, opened);
  rows = foldQuiet(rows, stages);

  // The tags go in from the bottom, so that the rows above keep their places.
  const tags = stages.flatMap((s, n) => tagsOf(s, n, data, at));
  const above = i => { const n = rows.findIndex(r => r.to >= i); return n < 0 ? rows.length : n; };
  for (const t of tags.sort((a, b) => b.i - a.i || b.level - a.level)) rows.splice(above(t.i), 0, t);

  const top = [{ key: "branch", group: data.branch, note: "" }];
  if (gate && gate.behind > 0 && gate.state !== "passed") top.push(now(gate, commits));
  const quarantine = openQuarantine(data);
  if (quarantine) {
    const first = rows.findIndex(r => !r.stage || r.i > 0), checks = data.stages.flatMap(s => s.outages ?? []).find(o => o.quarantine === quarantine.commit)?.checks;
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
    meta: [o ? `broken for ${length(lasted(o))}` : ""], time: "now", checks: s.checks, output: s.state === "failed" ? o?.output : "", open: true };
}

// tagsOf says where a stage has got to. An environment can run something else than
// the last commit that passed there.
function tagsOf(s, n, data, at) {
  const rows = [], e = s.environment, last = data.commits.length;
  const row = (i, text, more) => rows.push({ key: `tag ${s.name} ${rows.length}`, stage: s.name, level: n, i: Math.min(i, last), text,
    below: data.stages.findLastIndex(t => t.tagged && i >= t.behind), ...more });
  const clean = s.clean && !s.clean.failed?.length ? `${short(s.clean.commit)} also passed from nothing, ${age(since(s.clean.time))} ago.` : "";
  const far = i => i >= last ? `, ${plural(i)} back` : "";
  if (!e) {
    if (!s.tagged) return row(last, "nothing has passed yet", { checks: s.checks }), rows;
    const gate = s.name === gateOf(data).name;
    const rest = !gate && s.state !== "passed" ? { checking: ", checking what came after", failed: ", what came after fails" }[s.state] ?? "" : "";
    row(s.behind, `${data.branch.replace(/^origin\//, "")} passes up to here${far(s.behind)}${rest}`,
      { bad: troubled(s) && !gate, checks: s.behind && gate ? null : s.checks, clean, notes: [gate ? "" : why(s), ...(s.clean?.failed?.length ? [] : (s.short ?? []).map(lacks))] });
    return rows;
  }
  const ready = e.ready ? `${short(e.ready)} passed ${e.after} and is ${plural(e.newer)} newer.` : "";
  if (!e.running) return row(last, "isn’t known to be running anything", { notes: [ready] }), rows;
  const how = { passed: "which passed", checking: "checking it now", failed: `where ${list(failing(s))} fails`, stuck: "but can’t be checked", quiet: "but the check has gone quiet" }[s.state] ?? "not checked yet";
  row(e.behind, `runs this, ${how}${far(e.behind)}`, { bad: troubled(s), checks: s.checks, notes: [ready, why(s)] });
  if (s.tagged && s.tagged !== e.running) row(s.behind, `passed up to here${far(s.behind)}`);
  return rows;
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
      meta: [`${short(f.commit.sha)} · ${plural(f.commit.quarantined.length)} quarantined`] });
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
      Object.assign(broke, { mark: "×", bad: true });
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
      f.meta.push(`may have broken ${list(failed ? failing(gate) : o.checks)}`);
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
    const row = { ...f, key: f.commit.sha, from: f.i, to: facts[i].i, n: batch.length, title: f.title ?? f.commit.title, time: clock(f.commit.time), commits: batch.map(b => b.commit) };
    if (batch.length > 1) {
      Object.assign(row, { title: `${batch.length} landed together`, meta: ["on one run of the checks"], count: batch.length, items: itemsOf(row.commits) });
    } else if (f.commit.waited != null && !f.special) row.meta = [`${f.meta[0]} · waited ${length(f.commit.waited)}`, ...f.meta.slice(1)];
    rows.push(row);
  }
  return rows;
}

const itemsOf = commits => commits.map(c => [c.title, `${short(c.sha)} · ${c.author}`]);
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
    else folded.push({ ...run[0], key: `quiet ${commits.at(-1).sha}`, to: run.at(-1).to, n: commits.length, count: commits.length, title: `${commits.length} commits`,
      meta: [`since ${clock(commits.at(-1).time)}, nothing broke`], items: itemsOf(commits), commits });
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
