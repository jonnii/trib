// Sorts the work that hasn't landed into the stretches of the river that it goes
// through, and says what of it needs a person.
//
// A piece of work is a branch, whether it was handed over or not. Its state is draft,
// back, review, held, ready, checking, aside if it failed while it isn't known yet whether
// something else is to blame or if trib gets no answer about it, or closed if only its branch is left. That last kind
// isn't on its way, so it isn't in the river.
import { age, length, list, plural, since } from "./words.js";

// Work that was handed back is for whoever made it, until nobody has touched it this long.
const forgottenAfter = 3 * 3600;

// asks says whether only a person can move a pull request on.
export const asks = pull => ["review", "changed"].includes(pull?.state);

// aboutPull says whether its own pull request is all that holds work back. The link to that
// says so already.
function aboutPull(r) {
  const by = r.pull?.by ?? [];
  return r.pull != null && r.pull.state !== "approved" && [`pull request #${r.pull.number} `,
    `${list(by)} asked for changes`, `${by.join(" and ")} asked for changes`].some(w => r.why?.startsWith(w));
}

export function linkOf(p) {
  const by = list(p?.by ?? []);
  return p && { text: `#${p.number}`, url: p.url, note: {
    draft: "is a draft", review: "waits for an approval", changed: `has changed since ${by} approved it`,
    closed: `was closed ${age(since(p.ended))} ago without merging`, merged: `was merged ${age(since(p.ended))} ago`,
    refused: `${by} asked for changes`, approved: `approved by ${by}` }[p.state] };
}

// tried is what the checks run for now, and broken names those that failed for it already. The
// others go on for a moment after that.
const tried = pieces => pieces.filter(p => p.state === "checking");
const beside = p => p.among > 0 || p.ahead > 0;
const broken = checks => checks.filter(c => c.state === "failed").map(c => c.name);

// piecesOf lists all work that hasn't landed. What is in line is in the order it lands.
export function piecesOf(data) {
  const q = data.queue;
  if (!q) return [];
  const pieces = (q.requests ?? []).map(r => {
    // Work whose checks failed is held until trib knows that nothing else is to blame.
    const state = r.state === "held" && (r.checks?.length || r.tries) ? "aside" : r.state === "returned" && r.pull?.state === "closed" ? "closed" : r.state === "held" && asks(r.pull) && aboutPull(r) ? "review" : { returned: "back", held: "held", checking: "checking" }[r.state] ?? "ready";
    return { ...r, state, handed: true, name: r.branch, at: state === "closed" ? r.pull.ended : state === "ready" ? r.time : r.since, why: aboutPull(r) && !r.combines ? "" : r.why };
  });
  // A verified consolidation has one review decision. Keep the member
  // links on that request, and keep any independently changed branch visible.
  const included = new Map();
  for (const p of pieces) {
    if (!p.stack) continue;
    for (const m of p.stack.members) included.set(m.branch, m);
    if (p.stack.members.some(m => m.branch === p.on)) p.on = "";
    if (p.stack.approval === "pending" && p.state === "held" && aboutPull(p)) p.state = "review";
  }
  for (const b of q.branches ?? []) {
    const member = included.get(b.name);
    if (member && member.sha === b.sha && member.pr === b.pull?.number) continue;
    pieces.push({ ...b, state: b.pull?.ended ? "closed" : asks(b.pull) ? "review" : "draft", title: asks(b.pull) || b.pull?.ended ? b.pull.title : b.title, at: b.pull?.ended ?? b.time,
      dormant: b.state === "dormant", quiet: b.state === "quiet" });
  }
  const checks = data.stages.find(s => !s.environment)?.checks.length ?? 0, landingCount = tried(pieces).filter(p => !beside(p)).length;
  for (const p of pieces) {
    // What is being checked goes by that, and the rest by what passed on its branch.
    const group = beside(p);
    const now = p.state !== "checking" ? [] : group ? data.batchChecks?.[p.run] ?? [] : q.worker?.checks ?? [];
    p.running = now;
    // A successor must pass the full gate. During a split only selected
    // checks run, and events don't tell us how many are still pending.
    p.ring = null;
    if (now.length && (!group || p.ahead)) {
      p.ring = { passed: now.filter(c => c.state === "passed").length, of: group ? Math.max(checks, now.length) : now.length };
    } else if (p.state !== "checking" && p.passed?.length && checks) {
      p.ring = { passed: Math.min(p.passed.length, checks), of: checks };
    }
    // If several are checked together, it isn't known which of them failed.
    const alone = group ? p.among === 1 : landingCount === 1;
    const failed = ["aside", "back"].includes(p.state) ? p.checks ?? [] : alone ? broken(now) : [];
    p.trouble = p.state === "aside" && p.tries ? `no answer in ${p.tries} tries` : failed.length ? `${list(failed)} failed` : p.state === "back" && /conflicts with /.test(p.why) ? "conflicts" : "";
  }
  const names = new Map(pieces.map(p => [p.name, p])), over = new Map();
  for (const p of pieces) if (p.on && names.has(p.on) && p.state !== "closed") over.set(p.on, [...over.get(p.on) ?? [], p]);
  // An adapter says what builds on what, so it could go round in circles.
  const above = (p, seen = new Set()) => {
    for (const o of over.get(p.name) ?? []) if (o !== p && !seen.has(o)) above(o, seen.add(o));
    return seen;
  };
  for (const p of pieces) {
    p.above = [...above(p)];
    p.below = names.get(p.on);
    p.madeWay = madeWay(p);
    p.putFirst = putFirst(p, names);
    p.mends = mends(p, data);
    p.forgotten = p.state === "back" && since(p.at) > forgottenAfter;
  }
  for (const group of stacksOf(pieces.filter(p => p.state !== "closed"))) if (group.length > 1) for (const p of group) p.group = group;
  return pieces;
}

// others lists the pull requests that land with a piece of work, as one commit.
export const others = p => (p.stack?.members ?? []).filter(m => m.branch !== p.name);
export const sizeOf = group => group.reduce((n, p) => n + (p.stack?.members.length ?? 1), 0);

const nameOf = p => p.pull ? `#${p.pull.number}` : `“${p.title}”`;
const moving = p => ["ready", "checking"].includes(p.state);
// Handing over a branch hands over what it builds on too, if it has all of that.
const alongWith = p => p.state === "draft" ? p.above.find(moving) : null;

// standing says in a few words how one piece of a stack is doing.
export function standing(p) {
  if (p.state === "aside") return p.trouble;
  const along = alongWith(p), approved = p.pull?.state === "approved";
  return { review: { changed: "changed since it was approved", refused: "changes asked for" }[p.pull?.state] ?? "to approve", back: "handed back", checking: "being checked", ready: "queued",
    held: p.below ? `waits for ${nameOf(p.below)}` : "held" }[p.state] ?? (along ? `lands with ${nameOf(along)}` : p.pull?.state === "draft" ? "a draft" : approved ? "approved, not handed over" : "not handed over");
}

// holder is what keeps a stack from landing, if anything does: the lowest piece of it that
// isn't on its way.
export function holder(group) {
  const p = group.find(p => !moving(p) && !alongWith(p) && !(p.state === "held" && p.below && !moving(p.below))) ?? group.find(p => p.state === "held");
  // A pull request that only puts a stack together can be approved for all of it.
  const own = p?.stack?.members.find(m => m.branch === p.name) && p.stack.members.find(m => !m.approved);
  return p && { piece: p, why: `${own ? `#${own.pr}` : nameOf(p)} ${{ review: { changed: "has changed since it was approved", refused: "needs changes" }[p.pull?.state] ?? "waits for an approval", back: "was handed back", held: "is held", aside: p.tries ? "is set aside" : "failed its checks" }[p.state] ?? (p.pull?.state === "draft" ? "is a draft" : "isn’t handed over")}` };
}

// closedOf lists what is only left of closed pull requests, starting with the last one.
export const closedOf = pieces => pieces.filter(p => p.state === "closed").sort((a, b) => new Date(b.at) - new Date(a.at));

// A check is worth mending if it was this often flaky in a week. A day after the last time it
// may be mended.
const oftenFlaky = 3, week = 7 * 86400, day = 86400;

// All flaky checks lead to the same history. Count them per stage and check, and name
// the most frequent ones in a single row.
export function unsteady(data) {
  const checks = data.stages.flatMap(s => Object.values(Object.groupBy(s.flaky ?? [], f => f.check)).flatMap(all => {
    const lately = all.filter(f => since(f.time) < week), last = Math.min(...lately.map(f => since(f.time)));
    return lately.length < oftenFlaky || last > day ? [] : [{ name: all[0].check, times: lately.length, last }];
  })).sort((a, b) => b.times - a.times);
  if (!checks.length) return [];
  const [first] = checks, single = checks.length === 1;
  const names = checks.slice(0, 3).map(c => `${c.name} ${c.times}×`);
  if (checks.length > names.length) names.push(`+${checks.length - names.length} more`);
  return [{ key: "flaky", to: "dial first", title: single ? `${first.name} is flaky` : plural(checks.length, "flaky check"),
    note: single ? `Passed on retry ${first.times} times this week · last ${age(first.last)} ago` : `Passed on retry this week · ${names.join(", ")}` }];
}

// needs lists what only a person can move on, starting with what holds up the most. Flaky
// checks hold up nothing, so they come last.
export function needs(data, pieces) {
  const out = (data.queue?.quarantine?.out ?? []).map(o => ({ key: `out ${o.commit}`, title: o.title, note: `in quarantine: ${o.why}`, to: "main" }));
  // One stack asks for one thing at a time, from its base up.
  const wanted = pieces.filter(p => p.state === "review" || p.forgotten), firstOf = p => p.group?.find(o => wanted.includes(o)) ?? p;
  const also = p => p.group?.filter(o => o !== p && o.state === "review").length ?? 0;
  return [...out, ...wanted.filter(p => firstOf(p) === p)
    .sort((a, b) => b.above.length - a.above.length || new Date(a.at) - new Date(b.at))
    .map(p => ({ key: `ask ${p.name}`, title: p.title, piece: p, pull: p.state === "review" ? p.pull : null, to: "back",
      note: [p.author, p.forgotten ? `handed back ${age(since(p.at))} ago, not picked up` : p.pull.state === "changed" ? linkOf(p.pull).note : `waiting ${age(since(p.at))}`,
        p.group || p.stack ? `stack of ${sizeOf(p.group ?? [p])}` : p.above.length ? `holds up ${p.above.length}` : "", also(p) ? `${also(p)} more to approve` : ""].filter(Boolean).join(" · "),
      why: [p.forgotten && p.trouble ? `${p.trouble}.` : "", p.above.length ? `${plural(p.above.length, "more piece")} of work can’t land until this does.` : ""].filter(Boolean).join(" ") })), ...unsteady(data)];
}

// Keep each stack together, starting at its base. Visit each branch once
// even if the adapter reports a cycle or omits a parent.
function stacksOf(pieces) {
  const children = new Map(pieces.map(p => [p, []])), seen = new Set(), groups = [];
  for (const p of pieces) children.get(p.below)?.push(p);
  function visit(p, group) {
    if (seen.has(p)) return;
    seen.add(p);
    group.push(p);
    for (const child of children.get(p)) visit(child, group);
  }
  function start(p) {
    if (seen.has(p)) return;
    const group = [];
    visit(p, group);
    groups.push(group);
  }
  pieces.filter(p => !children.has(p.below)).forEach(start);
  pieces.forEach(start);
  return groups;
}

// runLength is how many seconds the checks usually take when work lands, or 0.
function runLength(data) {
  const gate = data.stages.find(s => !s.environment);
  const times = (gate?.timings ?? []).filter(t => ["land", "run"].includes(t.by)).slice(0, 9)
    .map(t => Math.max(...t.checks.map(c => c.seconds))).sort((a, b) => a - b);
  return times[Math.floor(times.length / 2)] ?? 0;
}

const about = seconds => seconds < 50 ? `about ${Math.max(5, Math.ceil(seconds / 10) * 10)}s` : `about ${Math.round(seconds / 60) || 1}m`;

// runsOf splits the work that is ready into what lands on each run of the checks, and
// says when that is, if nothing fails.
export function runsOf(data, pieces) {
  const q = data.queue, ready = pieces.filter(p => p.state === "ready"), active = tried(pieces);
  const checking = active.filter(p => !beside(p)), broke = broken(checking[0]?.running ?? []);
  // The single-run estimate doesn't account for parallel work, a backlog
  // at the workers or a run that's already taken longer than usual.
  const waiting = Object.values(q?.worker?.pool?.waiting ?? {}).some(n => n > 0);
  const elapsed = checking.length ? since(checking[0].at) : 0;
  // If several failed together, they are checked again in parts, and nobody knows how often.
  const usual = runLength(data), took = waiting || active.some(beside) || elapsed >= usual || broke.length && checking.length > 1 ? 0 : usual;
  const gate = data.stages.find(s => !s.environment);
  const blocked = q?.stopped || q?.error || q?.pause?.landing || gate?.state === "failed" && !(q?.quarantine && !q.quarantine.ended);
  const left = checking.length && !broke.length ? Math.max(0, took - elapsed) : 0;
  const runs = [], size = q?.together || 64;
  for (let i = 0; i < ready.length; i += size) {
    const wait = left + took * (runs.length + 1);
    runs.push({ pieces: ready.slice(i, i + size), wait, note: blocked ? "once work can land again" : took ? `lands in ${about(wait)}` : "" });
  }
  return { runs, left: checking.length && !broke.length && took && !blocked ? left : null, checking: broke.length ? 0 : checking.length, broke, took };
}

// landing says when all that is in line will have landed.
export function landing(data) {
  const pieces = piecesOf(data), { runs, left, checking, took } = runsOf(data, pieces);
  if (tried(pieces).some(beside)) return "";
  const n = checking + runs.reduce((sum, r) => sum + r.pieces.length, 0);
  if (!n || data.queue?.worker?.only_checks) return "";
  const times = runs.length + (checking ? 1 : 0), on = `on ${plural(times, "run")} of the checks`;
  return `${plural(n, "piece")} of work ${took ? `will land in ${about(runs.at(-1)?.wait ?? left)}, ${on}` : `will land ${on}`}, if nothing fails.`;
}

// ledBy puts what people put first at the left end of its block.
const ledBy = pieces => [...pieces.filter(p => p.first), ...pieces.filter(p => !p.first)];

// madeWay says what a piece of work stands back for, or was handed back for, if people put
// that first.
const madeWay = p => p.way ? `${p.state === "held" ? "makes" : "made"} way for “${p.way.title || p.way.branch}”` : "";

// A hotfix lands on a branch with this name and the stage, and trib merges that into the main one.
const hotfixBranch = "trib/hotfix/";

// mends says that a piece of work is a hotfix, on its way to a stage or from there to the branch.
const mends = (p, data) => p.hotfix ? `hotfix for ${p.hotfix}` : p.name.startsWith(hotfixBranch) ? `hotfix of ${p.name.slice(hotfixBranch.length)}, going to ${data.branch.replace(/^origin\//, "")}` : "";

// putFirst says who put a piece of work first. What it builds on goes first with it.
const putFirst = (p, names) => !p.first ? "" : p.first.for ? `goes first with “${names.get(p.first.for)?.title ?? p.first.for}”` : `put first by ${p.first.by}`;

const elapsed = p => {
  const seconds = Math.max(1, Math.floor(since(p.at)));
  return seconds < 60 ? length(seconds) : age(seconds);
};

// A separate block of dots for every run, even if its requests were
// interleaved with those of another run in the queue.
function batchBand(key, name, pieces) {
  const groups = new Map();
  for (const p of pieces) {
    const id = p.run || p.name;
    if (!groups.has(id)) groups.set(id, []);
    groups.get(id).push(p);
  }
  const blocks = [...groups.values()].map(ledBy);
  const batches = blocks.map(([p]) => {
    const failed = broken(p.running), bad = failed.length > 0;
    const running = p.running.filter(c => c.state === "running").length, passed = p.running.filter(c => c.state === "passed").length;
    const progress = bad ? plural(failed.length, "failure") : p.ring ? `${p.ring.passed}/${p.ring.of} passed`
      : running ? `${running} running` : passed ? `${passed} passed` : "Waiting";
    return { bad, text: `${progress} · ${elapsed(p)}` };
  });
  return { key, name, pieces: blocks.flat(), blocks, batches };
}

// stretches are the parts of the river above the branch, from the top. Those at the side
// are where work has stopped. Blocks are drawn apart from each other.
export function stretches(data, pieces) {
  const of = state => pieces.filter(p => p.state === state), q = data.queue;
  const drafts = [...stacksOf(of("draft").filter(p => !p.dormant)).flat(), ...of("draft").filter(p => p.dormant)];
  const asleep = drafts.filter(p => p.dormant).length, back = stacksOf(of("back")).flat(), forgotten = back.filter(p => p.forgotten).length;
  // Group before filtering so an approved middle PR keeps its place in the chain.
  const stacks = stacksOf(pieces).map(group => group.filter(p => p.state === "review")).filter(group => group.length > 1);
  const members = new Set(stacks.flat()), singles = of("review").filter(p => !members.has(p));
  const review = [...members, ...singles], over = new Set(review.flatMap(p => p.above)).size;
  const held = stacksOf(of("held")).flat(), aside = of("aside"), stuck = q?.stopped || q?.error, paused = q?.pause?.landing;
  const { runs, left, broke } = runsOf(data, pieces), active = tried(pieces), checking = active.filter(p => !beside(p));
  return [
    { key: "drafts", name: "In progress", pieces: drafts, blocks: [drafts], note: q?.pause?.new ? "new work is paused" : asleep ? `${asleep} quiet for a day` : "not handed over" },
    { key: "back", name: "Handed back", pieces: back, blocks: [back], side: true, bad: back.some(p => p.trouble), note: forgotten ? `${forgotten} not picked up` : "to whoever made it" },
    { key: "review", name: "To approve", pieces: review, stacks, singles, blocks: singles.length ? [...stacks, singles] : stacks, side: true, note: q?.forge?.error ? `can’t ask ${q.forge.from}` : over ? `${over > 1 ? "hold" : "holds"} up ${over} more` : "by a person" },
    { key: "line", name: "Queued", pieces: [...runs.flatMap(r => r.pieces), ...held], blocks: [held, ...runs.map(r => ledBy(r.pieces)).reverse()].filter(b => b.length),
      note: stuck ? "nothing can land" : paused ? "until the pause ends" : held.length ? `${held.length} held` : runs[0]?.note || "next to be checked" },
    { key: "aside", name: "Set aside", pieces: aside, blocks: [ledBy(aside)], side: true, bad: true, note: aside.length && aside.every(p => p.tries) ? "others go first" : "finding the cause" },
    batchBand("ahead", "Checking ahead", active.filter(p => p.ahead > 0)),
    batchBand("recovery", "Finding the cause", active.filter(p => beside(p) && !p.ahead)),
    { key: "checking", name: "Landing", elapsed: checking.length ? elapsed(checking[0]) : "", pieces: checking, blocks: [ledBy(checking)], bad: broke.length > 0,
      note: stuck ? "stopped" : broke.length ? `${list(broke)} failed` : paused ? `paused by ${paused.by}` : left != null ? `lands in ${about(left)}` : checking[0]?.ring ? `${checking[0].ring.passed}/${checking[0].ring.of} passed` : checking.length ? "lands if it passes" : "" },
  ];
}
