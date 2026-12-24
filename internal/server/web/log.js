// Draws the branch below the river like git log with its tags: a line for each commit that a
// stage is at, with all stages that are there, and what is between them.
import { hotfixesOf, runsHotfix } from "./hotfixes.js";
import { lanesOf } from "./lanes.js";
import { offer } from "./promote.js";
import { failing, gateOf, openQuarantine, outage, quarantineOf, troubled } from "./rows.js";
import { el, plural } from "./words.js";

// More commits than this between two stages fold up, except for the newest few.
const unfolded = 4, newest = 2;

const doing = { stuck: "can’t be checked", quiet: "gone quiet" };

// logOf lists the lines, newest first. A line has labels if a stage is there. Level is the
// last stage that its commit has passed, or -1. Water is "bad" where the branch is broken.
// Labels with a next are where a stage is on its way to, as in lanes.js.
export function logOf(data) {
  const { commits, stages } = data, gate = gateOf(data), lanes = lanesOf(data), lines = [], at = new Map(), unknown = [];
  const label = (i, l) => at.set(i, [...at.get(i) ?? [], l]);
  const broken = gate && (gate.state === "failed" || outage(gate) != null && gate.behind > 0);
  const failed = s => `${(failing(s).length ? failing(s) : outage(s)?.checks ?? []).join(", ") || s.name} failed`;
  label(0, { key: "main", name: data.branch.replace(/^origin\//, ""), level: 0, bad: broken || gate && troubled(gate),
    note: !gate ? "" : broken ? failed(gate) : ["stuck", "quiet"].includes(gate.state) ? doing[gate.state] : !gate.tagged ? "nothing has passed yet"
      : gate.behind && !lanes.some(l => l.gate) ? `${plural(gate.behind)} to check` : "" });
  stages.forEach((s, level) => {
    const e = s.environment, is = { key: `stage ${s.name}`, name: s.name, level, bad: troubled(s), offer: offer(data, s) }, lane = lanes.find(l => l.name === s.name);
    // How it is going is said where it is going.
    const next = lane && { ...is, key: `next ${s.name}`, show: is.key, next: lane.how, bad: lane.how === "failed", note: lane.note, offer: null };
    if (s.name === gate?.name) {
      // While they are together, the branch speaks for it.
      if (gate.tagged && gate.behind) label(gate.behind, { ...is, key: "gate", show: "main", bad: false });
      if (lane && !broken) label(lane.to, { ...next, show: "main" });
      return;
    }
    const news = s.state === "failed" ? failed(s) : doing[s.state];
    if (lane?.here) {
      if (lane.from != null) at.set(lane.from, at.get(lane.from) ?? []);
      label(lane.to, { ...next, offer: is.offer });
      return;
    }
    if (lane) label(lane.to, next);
    if (e && runsHotfix(s)) return; // that is beside the branch
    if (e ? e.running : s.tagged) label(e ? e.behind : s.behind, { ...is, ...lane ? { bad: s.clean?.failed?.length > 0, offer: is.offer && { ...is.offer, note: lane.deploys ? "" : is.offer.note } } : { note: news && `${s.name}: ${news}` } });
    else if (lane) return;
    else unknown.push({ ...is, note: `${s.name} ${e ? "isn’t known to run anything" : "has passed nothing yet"}` });
  });
  const level = i => stages.findLastIndex(s => s.tagged && i >= s.behind);
  const water = i => !gate || i >= gate.behind ? "" : broken ? "bad" : "";
  const fixes = hotfixesOf(data);
  for (const h of fixes) {
    at.set(h.base, at.get(h.base) ?? []);
    if (h.to != null) label(h.to, { key: `mended ${h.stage}`, show: `commit ${commits[h.to].sha}`, name: "hotfix", hotfix: true });
  }
  const places = [...at.keys()].sort((a, b) => a - b), quarantine = openQuarantine(data);
  const left = quarantine ? quarantine.suspects.length : quarantineOf(data)?.out?.length ?? 0;
  places.forEach((i, n) => {
    for (const h of fixes.filter(h => h.base === i)) h.fixes.forEach(f => {
      const s = stages[h.level], show = `stage ${h.stage}`;
      lines.push({ key: `hotfix ${f.sha}`, side: true, fix: f, line: h, title: f.title, show, labels: [
        { key: `fix ${f.sha}`, show, name: "hotfix", hotfix: true, bad: f.bad, note: f.note },
        ...f.runs ? [{ key: show, name: h.stage, level: h.level, bad: troubled(s), offer: offer(data, s), note: s.state === "failed" ? failed(s) : doing[s.state] ? `${s.name}: ${doing[s.state]}` : "" }] : []] });
    });
    lines.push({ key: `at ${i}`, fixes: commits[i]?.hotfixes, labels: at.get(i).length ? at.get(i) : undefined, sha: commits[i]?.sha, title: commits[i]?.title ?? "", from: i, to: i, behind: i, level: level(i), water: water(i) });
    if (!i && left) lines.push({ key: "quarantine", side: true, labels: [{ key: "quarantine", name: `${left} in quarantine`, bad: true, note: quarantine ? "being sorted out" : "to be fixed" }], level: level(0), water: water(0) });
    const between = (places[n + 1] ?? i + 1) - i - 1, show = between > unfolded ? newest : between;
    for (let j = i + 1; j <= i + show; j++) lines.push({ key: `commit ${j}`, fixes: commits[j]?.hotfixes, sha: commits[j]?.sha, from: j, to: j, title: commits[j]?.title ?? "", level: level(j), water: water(j) });
    if (between > show) lines.push({ key: `more ${i}`, more: true, from: i + show + 1, to: i + between, title: `${between - show} more commits`, level: level(i + show + 1), water: water(i + show + 1) });
  });
  if (unknown.length) lines.push({ key: "nowhere", labels: unknown, title: "", nowhere: true });
  return lines;
}

const keysOf = line => [...(line.labels ?? []).map(l => l.next && l.show !== "main" ? l.show : l.key), line.sha ? `commit ${line.sha}` : ""];

// shows says whether something in the log can be chosen by this key.
export const shows = (lines, key) => key !== "" && key !== "gate" && lines.some(l => keysOf(l).includes(key));

// logLine draws one. Choosing a label shows what happened there, and the rest of the line
// is about its commit. Spotted is whether an event points here. The label of a stage that is
// on its way is at the end of its line, one of lanes, and the others are right of the branch.
export function logLine(line, chosen, spotted, lanes) {
  const label = l => {
    const b = el("button", `label${l.hotfix ? " hotfix" : ""}${l.bad ? " bad" : ""}${l.next ? ` next ${l.next}` : ""}`, el("b", "", l.name));
    b.type = "button";
    b.dataset.key = `label ${l.key}`;
    b.dataset.show = l.show ?? l.key;
    b.style.setProperty("--level", `var(--level-${l.level})`);
    b.setAttribute("aria-pressed", String((l.next && l.show !== "main" ? l.show : l.key) === chosen));
    if (l.next) {
      const at = lanes.findIndex(o => l.key === `next ${o.name}`);
      b.setAttribute("aria-label", l.note);
      b.dataset.lane = at;
      b.style.setProperty("--out", lanes[at].out);
      b.style.setProperty("--down", lanes[at].down);
    }
    return b;
  };
  const labels = (line.labels ?? []).map(l => [l, label(l)]);
  const coming = labels.filter(([l]) => l.next), there = labels.filter(([l]) => !l.next);
  const offers = labels.map(([l]) => l.offer).filter(Boolean);
  const notes = labels.map(([l]) => l.note).filter(Boolean);
  const node = el("div", `commit${labels.length ? " at" : ""}${keysOf(line).includes(chosen) ? " chosen" : ""}${spotted ? " spotted" : ""}`,
    coming.length ? el("span", "coming", ...coming.map(([, b]) => b)) : null,
    there.length ? el("span", "labels", ...there.map(([, b]) => b)) : null,
    line.title ? title(line) : null,
    line.behind && !offers.length && !labels.some(([l]) => l.next) ? el("span", "detail", `${line.behind} behind`) : null,
    ...offers.map(promote),
    notes.length ? el("span", `detail note${labels.some(([l]) => l.bad) ? " bad" : ""}`, notes.join(" · ")) : null,
    ...offers.filter(o => o.note).map(o => el("span", "detail note", o.note)));
  if (coming.length > 1) node.style.minHeight = `${16 + 28 * coming.length}px`;
  node.dataset.show = line.show ? line.show : line.sha ? `commit ${line.sha}` : labels.length ? labels[0][0].show ?? labels[0][0].key : "main";
  return node;
}

// promote is always there, so that people know where to look. The note says if it's too early.
function promote(o) {
  const b = el("button", o.ready ? "promote ready" : "promote", el("b", "", "Promote"));
  b.type = "button";
  b.dataset.key = `promote ${o.stage}`;
  b.dataset.promote = o.stage;
  b.setAttribute("aria-label", `Promote to ${o.stage}`);
  return b;
}

function title(line) {
  const b = el("button", "title", line.title);
  b.type = "button";
  b.dataset.key = `title ${line.key}`;
  return b;
}
