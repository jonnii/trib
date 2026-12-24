// Says which stages are under way, so that log.js and flow.js can draw a line for each beside
// the branch, from the commit that it has passed to the one that it is on its way to.
import { baseOf } from "./hotfixes.js";
import { underWay } from "./promote.js";
import { failing, gateOf } from "./rows.js";
import { length, list, since } from "./words.js";

const median = of => of.length ? of.sort((a, b) => a - b)[of.length >> 1] : 0;
const lasting = (began, usual) => `for ${length(since(began))}${usual ? `, usually ${length(usual)}` : ""}`;

// lanesOf lists them. From and to are places in data.commits, and from is missing if nothing
// has passed yet. How is one of:
//   moving   it is being checked or deployed now
//   waiting  it will be, but something else goes first
//   failed   it didn't get there
//   lost     nobody can say whether it will
export function lanesOf(data) {
  const gate = gateOf(data);
  return data.stages.flatMap((stage, level) => {
    const s = stage.name === gate?.name ? gate : stage, e = s.environment, way = wayOf(data, s);
    const to = way ? data.commits.findIndex(c => c.sha === way.sha) : -1;
    if (to < 0 || way.from === to) return [];
    return [{ name: s.name, level, gate: s === gate, here: e?.running === way.sha, ...way, to, note: `${s.name}: ${way.note}` }];
  });
}

function wayOf(data, s) {
  const e = s.environment, p = e && underWay(data, s);
  if (p && p.commit !== e.running) {
    const usual = median((e.promotions ?? []).filter(o => o.state === "done" && o.accepted && o.ended).map(o => (new Date(o.ended) - new Date(o.accepted)) / 1000));
    return { sha: p.commit, from: e.running ? baseOf(data, s) : undefined, how: p.started ? "moving" : "waiting", deploys: true, note: p.started ? `deploying ${lasting(p.accepted ?? p.time, usual)}` : "waiting to be deployed" };
  }
  if (!s.target) return null;
  const way = (how, note) => ({ sha: s.target, from: s.tagged ? s.behind : undefined, how, note });
  switch (s.state) {
  case "failed": return way("failed", `${list(failing(s).filter(c => c !== s.name))} failed`.trim() + `${s.searches?.some(q => !q.answer) ? ", looking for what broke it" : ""}`);
  case "stuck": return way("lost", "can’t be checked");
  case "quiet": return way("lost", "gone quiet");
  case "checking": {
    const running = s.checks.filter(c => c.state === "running" && c.started);
    if (!running.length) return s.checks.some(c => c.state === "waiting") ? way("waiting", "waiting its turn") : way("moving", "about to pass");
    // They run side by side, so the slowest one counts.
    const usual = Math.max(...running.map(c => median((s.timings ?? []).flatMap(t => t.checks).filter(o => o.name === c.name && o.state === "passed" && o.seconds).map(o => o.seconds))));
    return way("moving", `checking ${lasting(running.map(c => c.started).sort()[0], usual)}`);
  }
  }
  return null;
}
