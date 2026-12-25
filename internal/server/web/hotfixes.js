// Says which hotfixes there are, so that log.js and flow.js can draw them beside the branch.
// They are on top of what an environment runs, and the branch gets them later.
import { underWay } from "./promote.js";
import { length, list, short, since } from "./words.js";

// baseOf is the place in data.commits that an environment parts from. That is what it runs,
// unless that is a hotfix.
export function baseOf(data, s) {
  const i = data.commits.findIndex(c => c.sha === s.environment.hotfix?.base);
  return i < 0 ? s.environment.behind : i;
}

export const runsHotfix = s => Boolean(s.environment?.hotfix?.fixes.some(f => f.sha === s.environment.running));

// hotfixesOf lists the lines of them, one for each stage that has any. Fixes are newest first,
// and those that haven't landed on it yet are pending. To is the place in data.commits of the
// one that brought the newest to the branch, if something did, and coming says that something will.
export function hotfixesOf(data) {
  const main = data.branch.replace(/^origin\//, "");
  return data.stages.flatMap((s, level) => {
    const e = s.environment, h = e?.hotfix;
    if (!h) return [];
    const p = underWay(data, s), merge = h.merge, shown = f => data.commits.some(c => c.sha === f.in);
    const fixes = h.fixes.map(f => {
      const failed = (f.checks ?? []).filter(c => c.state === "failed").map(c => c.name), notes = [];
      if (p?.commit === f.sha) notes.push(p.started ? `deploying for ${length(since(p.accepted ?? p.time))}` : "waiting to be deployed");
      else if (!f.live) notes.push(`not in ${s.name} yet`);
      const stuck = !f.in && merge?.state === "returned";
      // The line of the commit that brought it says so, if that is on the page.
      if (!f.in || !shown(f)) notes.push(f.in ? `${f.how} into ${main} as ${short(f.in)}`.replace("matched into", "matched in") : stuck ? `couldn’t get into ${main}: ${merge.why.split(". ")[0]}` : merge ? `on its way to ${main}` : `not in ${main} yet`);
      if (failed.length) notes.push(`${list(failed)} failed afterwards`);
      else notes.push(skipped([f]));
      return { sha: f.sha, title: f.title, author: f.author, person: f.person, live: f.live, in: f.in, runs: f.sha === e.running, bad: stuck || failed.length > 0, note: notes.filter(Boolean).join(" · ") };
    });
    const pending = h.requests.map(r => ({ sha: r.sha, title: r.title, pending: true, bad: r.state === "returned",
      note: { checking: "hotfix being checked", returned: `handed back: ${r.why}`, held: `held${r.why ? `: ${r.why}` : ""}` }[r.state] ?? "hotfix waiting to be checked" }));
    const to = data.commits.findIndex(c => c.sha === h.fixes[0]?.in);
    return [{ stage: s.name, level, base: baseOf(data, s), to: to < 0 ? undefined : to, coming: to < 0 && merge && merge.state !== "returned", fixes: [...pending, ...fixes] }];
  });
}

// skipped says which checks hotfixes went without, because somebody said so or because the
// project's rules let those run later, and whether they passed since.
export function skipped(fixes) {
  const say = (how, of) => {
    const all = [...new Set(fixes.flatMap(f => of(f) ?? []))];
    const since = all.every(name => fixes.every(f => !of(f)?.includes(name) || f.checks?.some(c => c.name === name && c.state === "passed")));
    return all.length ? `${how} ${list(all)}${since ? ", which passed since" : ""}` : "";
  };
  return [say("skipped", f => f.skipped), say("landed before", f => f.later)].filter(Boolean).join(" · ");
}

// waitingFixes are those that a person could promote now.
export const waitingFixes = s => s.environment?.hotfix?.fixes.filter(f => !f.live) ?? [];

// strandedFixes lists what only a person can bring to the branch, with all that is said about it.
export function strandedFixes(data) {
  return data.stages.flatMap(s => {
    const h = s.environment?.hotfix, missing = h?.fixes.filter(f => !f.in) ?? [];
    return missing.length && h.merge?.state === "returned" ? [{ key: `hotfix ${s.name}`, title: missing[0].title, to: `stage ${s.name}`,
      note: `${missing.length > 1 ? `${missing.length} hotfixes of` : "hotfix of"} ${s.name} isn’t in ${data.branch.replace(/^origin\//, "")}: ${h.merge.why}`, branch: h.branch }] : [];
  });
}
