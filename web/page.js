// Draws status.json. Everything in it came from someone's commit, so it only
// ever goes on the page as text.
const $ = id => document.getElementById(id);

function el(tag, className, ...children) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  node.append(...children.filter(c => c != null));
  return node;
}

const short = sha => sha.slice(0, 8);
const plural = n => n === 1 ? "1 commit" : `${n} commits`;

function length(seconds) {
  if (seconds < 1) return `${Math.max(0, Math.round(seconds * 1000))}ms`;
  if (seconds < 10) return `${seconds.toFixed(1)}s`;
  if (seconds < 60) return `${Math.floor(seconds)}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${Math.floor(seconds % 60)}s`;
  return age(seconds);
}

function age(seconds) {
  if (seconds < 60) return "under 1m";
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`;
  return `${Math.floor(seconds / 86400)}d`;
}

const since = time => (Date.now() - new Date(time)) / 1000;

// placed says how a stage is doing whose checks need its commits to be running.
function placed(s) {
  const running = short(s.environment.running ?? "");
  switch (s.state) {
    case "passed": return `${s.name} runs ${running}, which passed`;
    case "checking": return `${s.name} is checking ${running}`;
    case "failed": return `${s.name} runs ${running}, which is failing`;
    case "stuck": return `${s.name} can’t be checked`;
    case "quiet": return `${s.name} has gone quiet partway through a check`;
    default: return running ? `${s.name} runs ${running}, not checked yet` : `${s.name} isn’t known to be running anything`;
  }
}

function headline(s, commits) {
  if (s.environment) return placed(s);
  const batch = s.behind - Math.max(0, commits.findIndex(c => c.sha === s.target));
  switch (s.state) {
    case "passed": return `${s.name} is up to date`;
    case "checking": return `${s.name} is checking ${plural(batch)}`;
    case "failed": return `${s.name} is blocked by a failing check`;
    case "stuck": return `${s.name} can’t get an answer from its checks`;
    case "quiet": return `${s.name} has gone quiet partway through a check`;
    default: return `${s.name} has ${plural(s.behind)} waiting to be checked`;
  }
}

function detail(s, commits) {
  if (s.environment) {
    const e = s.environment;
    if (!e.running) return `Takes commits that passed ${e.after}.`;
    return e.ready
      ? `${short(e.ready)} passed ${e.after} and is ${plural(e.newer)} newer.`
      : `Nothing newer has passed ${e.after}.`;
  }
  if (s.state === "passed" && !s.behind) return `Verified up to ${short(s.tagged)}, the newest commit.${cleaned(s)}`;
  const parts = [s.tagged
    ? `Verified up to ${short(s.tagged)}, ${plural(s.behind)} behind`
    : "Nothing verified yet"];
  const outage = s.outages?.[0];
  if (outage && !outage.ended) parts.push(`broken for ${length(since(outage.began))}`);
  if (s.since) parts.push(`oldest from ${age(since(s.since))} ago`);
  const newer = commits.findIndex(c => c.sha === s.target);
  if (newer > 0) parts.push(`${newer} arrived since this check started`);
  return parts.join(" · ");
}

function cleaned(s) {
  if (!s.clean || s.clean.failed?.length) return "";
  return ` ${short(s.clean.commit)} also passed from nothing, ${age(since(s.clean.time))} ago.`;
}

function why(s) {
  if (s.state === "stuck") return s.error;
  if (s.clean?.failed?.length) return `${s.clean.failed.join(", ")} passed at ${short(s.clean.commit)}, but not when run from nothing.`;
  if (s.waiting) return `Waiting, because ${s.waiting}.`;
  if (s.state === "quiet") return `Nothing has been heard for ${age(since(s.updated))}, so trib watch may have stopped.`;
  return (s.searches ?? []).map(q => q.answer
    ? `${q.check}: ${q.answer}${q.fix ? `\n${q.check}: ${q.fix}` : ""}`
    : `${q.check}: finding what broke among ${plural(q.among)}`).join("\n");
}

const marks = { passed: "✓", failed: "✕", running: "●", waiting: "○" };

function check(c) {
  let note = c.state;
  if (c.evidence) note = `skipped, evidence in ${short(c.evidence)}`;
  else if (c.state === "running") note = `running for ${length(since(c.started))}`;
  else if (c.seconds) note = `${c.state} in ${length(c.seconds)}`;
  const mark = el("span", "mark", marks[c.state] ?? "?");
  mark.setAttribute("aria-hidden", "true");
  return el("li", c.state, mark, c.name, el("span", "detail", note));
}

function stage(s, commits) {
  const trouble = s.clean?.failed?.length || ["failed", "stuck", "quiet"].includes(s.state);
  const reason = why(s);
  return el("section", trouble ? "stage trouble" : "stage",
    el("h2", "", headline(s, commits)),
    el("p", "detail", detail(s, commits)),
    reason ? el("p", "why", reason) : null,
    el("ul", "checks", ...s.checks.map(check)));
}

// channel says how one stage's water looks beside the i-th newest commit.
function channel(s, i, commits) {
  const classes = ["channel"];
  let label = "not verified";
  const target = commits.findIndex(c => c.sha === s.target);
  const culprits = (s.searches ?? []).map(q => q.culprit).filter(Boolean);
  if (i === 0) classes.push("top");
  if (i >= s.behind) {
    classes.push("full");
    label = "verified";
    if (i === s.behind) classes.push("tag");
  } else if (s.state === "checking" && i >= target) {
    classes.push("moving");
    label = "being checked";
  } else if (s.state === "failed" && (culprits.length ? culprits.includes(commits[i].sha) : i === target)) {
    classes.push("broken");
    label = culprits.length ? "broke a check" : "failed";
  }
  const cell = el("td", classes.join(" "));
  cell.title = `${s.name}: ${label}`;
  cell.setAttribute("aria-label", cell.title);
  return cell;
}

function row(c, i, data) {
  const blamed = data.stages.flatMap(s => s.searches ?? []).filter(q => q.culprit === c.sha).map(q => q.check);
  const homes = data.stages.filter(s => s.environment?.running === c.sha).map(s => s.name);
  const subject = el("div", "subject", el("span", "sha", short(c.sha)), c.title);
  subject.title = `${c.title} (${c.author})`;
  return el("tr", "",
    ...data.stages.map(s => channel(s, i, data.commits)),
    el("td", blamed.length ? "commit blamed" : "commit", subject,
      homes.length ? el("div", "note home", `running in ${homes.join(" and ")}`) : null,
      blamed.length ? el("div", "note", `✕ broke ${blamed.join(", ")}`) : null),
    el("td", "age", age(since(c.time))));
}

const queued = {
  waiting: r => `waiting for ${age(since(r.time))}`,
  checking: r => `being checked for ${length(since(r.since))}`,
  held: r => `held for ${age(since(r.since))}`,
  returned: r => `handed back ${age(since(r.since))} ago`,
};
const queueMarks = { waiting: "waiting", checking: "running", held: "waiting", returned: "failed" };

// fork draws what was set aside to keep work landing.
function fork(f) {
  if (!f) return [];
  const out = f.out ?? [];
  return [el("p", "", f.ended
    ? `Left out ${plural(out.length)} when ${data.branch} broke`
    : `Set aside ${plural(f.suspects.length)} to keep work landing, finding out which to put back`),
    ...out.map(o => el("p", "why", el("span", "sha", short(o.commit)), ` ${o.title}: ${o.why}`))];
}

// queue draws the work that was handed over and hasn't landed.
function queue(q) {
  if (!q || !(q.requests?.length || q.landed?.length || q.error || q.fork)) return [];
  const requests = q.requests ?? [];
  const waiting = requests.filter(r => r.state !== "returned").length;
  const back = requests.length - waiting;
  const parts = [waiting ? `${waiting} waiting to land` : "Nothing waiting to land"];
  if (back) parts.push(`${back} handed back`);
  return [el("section", q.error ? "queue trouble" : "queue",
    el("h2", "", parts.join(", ")),
    q.error ? el("p", "why", `Nothing can land: ${q.error}`) : null,
    ...fork(q.fork),
    el("ul", "", ...requests.map(r => {
      const mark = el("span", "mark", marks[queueMarks[r.state]] ?? "?");
      mark.setAttribute("aria-hidden", "true");
      const log = r.output ? el("details", "", el("summary", "", "Output"), el("pre", "", r.output)) : null;
      if (log) log.dataset.request = r.sha;
      return el("li", queueMarks[r.state] ?? "", mark,
        el("div", "",
          el("div", "", r.title, " ", el("span", "detail", queued[r.state]?.(r) ?? r.state)),
          el("div", "detail", `${r.branch} · ${r.author}`),
          r.why ? el("p", "why", r.why) : null, log));
    })))];
}

// landings draws how long recent work took from being handed over to landing.
function landings(q) {
  if (!q?.landed?.length) return [];
  const longest = Math.max(1, ...q.landed.map(l => l.waited));
  return [el("section", "timings",
    el("h2", "", "How long work waited to land"),
    el("ul", "", ...q.landed.map(l => {
      const bar = el("span", "bar");
      bar.style.width = `${100 * l.waited / longest}%`;
      return el("li", "",
        el("span", "", el("span", "sha", short(l.commit)), `${length(l.waited)}${l.together > 1 ? `, with ${l.together - 1} more` : ""} · ${l.title}`),
        el("span", "detail", `${age(since(l.time))} ago`),
        el("span", "track", bar));
    })))];
}

const doers = { commit: "before committing", land: "before landing", run: "after landing", clean: "from nothing" };

// timings draws how long recent checks took. They all run at once, so the bar is
// the slowest one.
function timings(s) {
  const slowest = t => Math.max(...t.checks.map(c => c.seconds));
  const longest = Math.max(...s.timings.map(slowest));
  return el("section", "timings",
    el("h2", "", `How long ${s.name} took`),
    el("ul", "", ...s.timings.map(t => {
      const bar = el("span", "bar");
      bar.style.width = `${100 * slowest(t) / longest}%`;
      const checks = [...t.checks].sort((a, b) => b.seconds - a.seconds)
        .map(c => `${c.name} ${length(c.seconds)}${c.state === "failed" ? " (failed)" : ""}`);
      return el("li", "",
        el("span", "", el("span", "sha", short(t.commit)), checks.join(" · ")),
        el("span", "detail", `${doers[t.by] ?? t.by}, ${age(since(t.time))} ago`),
        el("span", "track", bar));
    })));
}

function ending(o) {
  if (!o.ended) return "still broken";
  if (o.aside) return `trib set ${plural(o.among)} aside${o.back ? ` and put ${o.among - (o.out?.length ?? 0)} back` : ""}${o.out?.length ? `, left out ${o.out.map(short).join(", ")}` : ""}`;
  if (o.reverted) return `trib reverted ${short(o.culprit)}`;
  if (o.fixed === o.commit) return "passed when tried again";
  return `fixed by ${short(o.fixed)}`;
}

// outages draws how long a stage's checks were failing each time.
function outages(s) {
  const lasted = o => o.ended ? (new Date(o.ended) - new Date(o.began)) / 1000 : since(o.began);
  const longest = Math.max(1, ...s.outages.map(lasted));
  return el("section", "timings outages",
    el("h2", "", `How long ${s.name} was broken`),
    el("ul", "", ...s.outages.map(o => {
      const bar = el("span", "bar");
      bar.style.width = `${100 * lasted(o) / longest}%`;
      return el("li", "",
        el("span", "", el("span", "sha", short(o.commit)), `${length(lasted(o))} · ${o.checks.join(", ")} · ${ending(o)}`),
        el("span", "detail", `${age(since(o.began))} ago`),
        o.why ? el("span", "detail", o.why) : null,
        el("span", "track", bar));
    })));
}

function heading(className, text) {
  const th = el("th", className, text);
  th.scope = "col";
  return th;
}

let data, reached = 0;

// drawQueue keeps open the output someone is reading.
function drawQueue(q) {
  const open = new Set([...document.querySelectorAll("#queue details[open]")].map(d => d.dataset.request));
  $("queue").replaceChildren(...queue(q));
  for (const d of document.querySelectorAll("#queue details")) d.open = open.has(d.dataset.request);
}

function draw() {
  $("fresh").textContent = !reached ? "Loading"
    : since(reached) > 15 ? `Lost touch with trib serve ${age(since(reached))} ago` : "Live";
  if (!data) return;
  $("problem").hidden = !data.problem;
  $("problem").textContent = data.problem ?? "";
  if (!data.stages) return;
  document.title = `${data.stages.some(s => ["failed", "stuck", "quiet"].includes(s.state)) ? "✕ " : ""}${data.repo} · trib`;
  $("repo").textContent = data.repo;
  $("stages").replaceChildren(...data.stages.map(s => stage(s, data.commits)));
  $("timings").replaceChildren(...data.stages.filter(s => s.timings).map(timings));
  $("outages").replaceChildren(...data.stages.filter(s => s.outages).map(outages));
  drawQueue(data.queue);
  $("landings").replaceChildren(...landings(data.queue));
  $("history").hidden = false;
  $("branch").textContent = data.branch;
  $("channels").replaceChildren(
    ...data.stages.map(s => heading("channel", s.name)), heading("", "commit"), heading("age", "age"));
  $("commits").replaceChildren(...data.commits.map((c, i) => row(c, i, data)));
}

async function poll() {
  try {
    const reply = await fetch("status.json", { signal: AbortSignal.timeout(150_000) });
    if (!reply.ok) throw new Error(reply.status);
    data = await reply.json();
    reached = Date.now();
  } catch (err) {
    console.warn("trib: no update:", err);
  }
  draw();
  setTimeout(poll, 3000);
}

poll();
