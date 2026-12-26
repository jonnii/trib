// Shows what went to an environment, a line for each promotion, and what each one changed there.
// It comes from releases.json.
import { below } from "./address.js";
import { more } from "./lists.js";
import { dot, line } from "./parts/line.js";
import { byFile, change } from "./promote.js";
import { el, plural, short } from "./words.js";

const atFirst = 20, step = 50;
let known = null, asked = "", problem = "", most = atFirst;
const diffs = new Map(); // by promotion

// stageOf is the stage that a view is about, if it is one of these.
export const stageOf = (data, show) => show.startsWith("releases ") ? data.stages.find(s => s.name === show.slice(9) && s.environment)?.name ?? "" : "";

// newsOf changes when there is something new to ask for.
const newsOf = (stage, data) => {
  const e = data.stages.find(s => s.name === stage).environment, p = e.promotions?.[0];
  return JSON.stringify([stage, most, e.running, p?.id, p?.state]);
};

// follow gets the list, and again once something was promoted.
export async function follow(stage, data, changed) {
  if (!stage) return;
  if (known && known.stage !== stage) {
    known = null;
    most = atFirst;
  }
  const key = newsOf(stage, data);
  if (asked === key) return;
  asked = key;
  let got = null;
  problem = "";
  try {
    const reply = await fetch(below(`releases.json?${new URLSearchParams({ stage, most })}`), { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok) throw new Error((await reply.text()).trim() || reply.status);
    got = await reply.json();
  } catch (err) {
    if (asked === key) problem = `Can’t get the releases: ${err.message}`;
  }
  if (asked !== key) return; // there is something newer
  known = got ?? known;
  changed();
}

// act does what a button in the list says: more of them, or the diff of one.
export async function act(what, changed) {
  if (what === "older") {
    most += step;
    return changed();
  }
  const r = known?.releases.find(r => r.id === what);
  if (!r) return;
  diffs.set(r.id, "Loading");
  changed();
  try {
    const reply = await fetch(below(`diff.txt?${new URLSearchParams({ from: r.from, to: r.commit })}`));
    const text = await reply.text();
    diffs.set(r.id, reply.ok ? text : `Can’t get the diff: ${text.trim() || reply.status}`);
  } catch (err) {
    diffs.set(r.id, `Can’t get the diff: ${err.message}`);
  }
  changed();
}

const button = (label, what) => {
  const b = Object.assign(el("button", "fold", label), { type: "button" });
  b.dataset.release = b.dataset.key = what;
  return b;
};

const at = r => new Date(r.ended ?? r.accepted);
const hour = r => at(r).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

// dayOf names the day of a release, for the heading above all of that day.
export function dayOf(time, now = new Date()) {
  const t = new Date(time), days = n => new Date(now.getFullYear(), now.getMonth(), now.getDate() - n).toDateString();
  if (t.toDateString() === days(0)) return "Today";
  if (t.toDateString() === days(1)) return "Yesterday";
  return t.toLocaleDateString([], { weekday: "long", day: "numeric", month: "long", ...t.getFullYear() === now.getFullYear() ? {} : { year: "numeric" } });
}

// sums says in a few words what became of a release and how much it changed.
export function sums(r) {
  const n = r.changes.length, gone = r.removed.length;
  return [{ failed: "failed", deploying: "being deployed" }[r.state] ?? (r.runs ? "runs now" : ""),
    r.hotfix ? "hotfix" : "", n || !gone ? "" : "went back",
    r.unknown ? "" : n ? plural(n, "change") : gone ? `took away ${plural(gone, "change")}` : "nothing new"].filter(Boolean).join(" · ");
}

// gave says what the steps of a release gave, such as its package. Only the start of a long hash
// says something to a person, and an address is for following a deployment.
export const gave = r => Object.entries(r.rollout?.given ?? {}).filter(([name]) => !name.endsWith("_url")).sort(([a], [b]) => a < b ? -1 : 1)
  .map(([name, value]) => `${name.replaceAll("_", " ")} ${/^(sha256:)?[0-9a-f]{40,}$/.test(value) ? short(value.replace("sha256:", "")) : value}`).join(", ");

const titles = {
  done: { brought: "Brought", removed: "Took away" },
  deploying: { brought: "Brings", removed: "Takes away" },
  failed: { brought: "Would have brought", removed: "Would have taken away" },
};

function release(r) {
  const within = `release ${r.id} `, look = r.state === "deploying" ? "ready" : r.state === "failed" ? "closed" : r.runs ? "runs" : r.hotfix ? "hotfix" : "landed";
  const over = r.state === "done", words = titles[r.state] ?? titles.done, diff = diffs.get(r.id), part = (title, all) => all.length ? [title ? el("h4", "part", title) : null, ...all.map(c => change(c, within))] : [];
  const d = more(within.trim(), line("summary", { sign: dot(look), title: r.title || short(r.commit), by: sums(r), time: hour(r) }),
    el("p", "detail", `${short(r.commit)}${r.from ? `, instead of ${short(r.from)}` : ""}${r.by ? ` · promoted by ${r.by}` : ""}`),
    gave(r) ? el("p", "detail", `With ${gave(r)}`) : null,
    r.why ? el("p", "why", `${r.why}.`.replace(/[.]{2}$/, ".")) : null,
    r.unknown ? el("p", "detail", `trib can’t say what it changed: ${r.unknown}.`) : null,
    ...part(over && !r.removed.length ? "" : words.brought, r.changes), ...part(words.removed, r.removed),
    r.unknown || r.from === r.commit ? null : diff == null ? button("View diff", r.id) : el("div", "", el("h4", "part", "Diff"), ...byFile(diff, within)));
  d.className = "piece";
  return d;
}

// listOf draws the list.
export function listOf(report) {
  const nodes = [el("h2", "", `Releases to ${report.stage}`)];
  let day = "";
  for (const r of report.releases) {
    if (dayOf(at(r)) !== day) nodes.push(el("h3", "part", day = dayOf(at(r))));
    nodes.push(release(r));
  }
  if (!report.releases.length) nodes.push(el("p", "none", `trib hasn’t deployed anything to ${report.stage} yet.`));
  if (report.older) nodes.push(button(`Show ${Math.min(report.older, step)} older`, "older"));
  return nodes;
}

export const view = stage => known?.stage === stage ? [...listOf(known), problem ? el("p", "why", problem) : null]
  : [el("h2", "", `Releases to ${stage}`), el("p", "none", problem || "Loading")];
