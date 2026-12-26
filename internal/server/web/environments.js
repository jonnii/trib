// Only deployments get a row. Stages between them are requirements for the next
// destination. The watcher decides which commit qualifies, even after a rollback.
import { runsHotfix } from "./hotfixes.js";
import { more, releasesButton } from "./lists.js";
import { checksOf, promotes } from "./parts.js";
import { icon } from "./parts/icon.js";
import { dot, line } from "./parts/line.js";
import { offers } from "./promote.js";
import { troubled, why } from "./rows.js";
import { el, plural, short } from "./words.js";

export function destinations(data) {
  const stages = data.stages.filter(s => s.environment);
  const choices = offers(data, stages);
  let start = 0;
  return stages.map((stage, i) => {
    const end = data.stages.indexOf(stage, start);
    const requires = data.stages.slice(start, end);
    start = end; // the preceding environment has to pass too
    return { stage, requires, offer: choices[i] };
  }).reverse();
}

const states = { passed: "Passed", checking: "Checking", waiting: "Waiting", failed: "Failed", stuck: "Can’t check", quiet: "Gone quiet" };

// A stage may already be checking something newer than the release candidate.
function requirement(s) {
  const latest = s.tagged ? `Newest pass ${short(s.tagged)}` : "No pass yet";
  const now = s.state !== "passed" ? [states[s.state], s.target && short(s.target)].filter(Boolean).join(" ") : "";
  return el("li", "", el("b", "", s.name), el("span", "detail", ` · ${[latest, now].filter(Boolean).join(" · ")}`),
    why(s) ? el("p", "detail", why(s)) : null, checksOf(s.checks));
}

function destination({ stage: s, requires, offer: o }) {
  const e = s.environment;
  const live = e.running ? `${s.state === "stuck" ? "Last seen" : runsHotfix(s) ? "Running hotfix" : "Running"} ${short(e.running)}` : "Running version unknown";
  const tagged = s.tagged && s.tagged !== e.running ? `Newest pass ${short(s.tagged)}` : "";
  const look = troubled(s) ? "trouble" : s.state === "checking" ? "ready" : e.running ? "runs" : "closed";
  const checks = more(`checks ${s.name}`, el("summary", "", icon("more"), "Checks"),
    el("p", "", el("b", "", s.target ? `Checks on ${short(s.target)}` : "Environment checks")),
    checksOf(s.checks) ?? el("p", "detail", "No results yet"),
    el("p", "part", "Required for promotion"), el("ul", "requirements", ...requires.map(requirement)));
  const other = e.running && e.deploys ? promotes(el("button", "fold", "Versions"), o, e.running, "other") : null;
  return el("section", "environment",
    line("div", { sign: dot(look), heading: true, title: s.name, loud: true, time: states[s.state], by: [live, tagged, !e.deploys && "Deployed externally"].filter(Boolean).join(" · ") }),
    el("div", "versions",
      why(s) ? el("p", troubled(s) ? "why trouble" : "detail", why(s)) : null,
      ...(e.strays ?? []).map(v => el("p", "why trouble", `${v.service} runs ${short(v.commit)} instead of ${short(v.wants)}.`)),
      o.news ? el("p", "why", o.news) : null,
      o.caution ? el("p", "caution", o.caution) : null,
      ...o.from.map(f => promotes(el("button", "fold", f.hotfix ? `Review hotfix ${short(f.commit)}` : `Review candidate ${short(f.commit)} · ${plural(f.newer)}`), o, f.commit, f.name)),
      o.rest ? el("p", "detail", o.rest) : null,
      el("div", "acts", checks, e.deploys || e.promotions?.length ? releasesButton(s.name) : null, other)));
}

export const view = data => [el("h2", "", "Environments"), ...destinations(data).map(destination)];
