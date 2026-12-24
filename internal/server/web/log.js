// Draws the branch below the river like git log with its tags: a line for each commit that a
// stage is at, with all stages that are there, and what is between them.
import { offer } from "./promote.js";
import { failing, gateOf, openQuarantine, outage, quarantineOf, troubled } from "./rows.js";
import { el, plural } from "./words.js";

// More commits than this between two stages fold up, except for the newest few.
const unfolded = 4, newest = 2;

const doing = { checking: "checking newer commits", stuck: "can’t be checked", quiet: "gone quiet" };

// logOf lists the lines, newest first. A line has labels if a stage is there. Level is the
// last stage that its commit has passed, or -1. Water is "bad" or "moving", as in rows.js.
export function logOf(data) {
  const { commits, stages } = data, gate = gateOf(data), lines = [], at = new Map(), unknown = [];
  const label = (i, l) => at.set(i, [...at.get(i) ?? [], l]);
  const broken = gate && (gate.state === "failed" || outage(gate) != null && gate.behind > 0);
  const failed = s => `${(failing(s).length ? failing(s) : outage(s)?.checks ?? []).join(", ") || s.name} failed`;
  label(0, { key: "main", name: data.branch.replace(/^origin\//, ""), level: 0, bad: broken || gate && troubled(gate),
    note: !gate ? "" : broken ? failed(gate) : ["stuck", "quiet"].includes(gate.state) ? doing[gate.state] : !gate.tagged ? "nothing has passed yet"
      : gate.behind ? `${plural(gate.behind)} ${gate.state === "checking" ? "being checked" : "to check"}` : "" });
  stages.forEach((s, level) => {
    const e = s.environment, is = { key: `stage ${s.name}`, name: s.name, level, bad: troubled(s), offer: offer(data, s) };
    if (s.name === gate?.name) {
      // While they are together, the branch speaks for it.
      if (gate.tagged && gate.behind) label(gate.behind, { ...is, key: "gate", show: "main", bad: false });
      return;
    }
    const news = s.state === "failed" ? failed(s) : doing[s.state];
    if (e ? e.running : s.tagged) label(e ? e.behind : s.behind, { ...is, note: news && `${s.name}: ${news}` });
    else unknown.push({ ...is, note: `${s.name} ${e ? "isn’t known to run anything" : "has passed nothing yet"}` });
  });
  const level = i => stages.findLastIndex(s => s.tagged && i >= s.behind);
  const water = i => !gate || i >= gate.behind ? "" : broken ? "bad" : gate.state === "checking" ? "moving" : "";
  const places = [...at.keys()].sort((a, b) => a - b), quarantine = openQuarantine(data);
  const left = quarantine ? quarantine.suspects.length : quarantineOf(data)?.out?.length ?? 0;
  places.forEach((i, n) => {
    lines.push({ key: `at ${i}`, labels: at.get(i), sha: commits[i]?.sha, title: commits[i]?.title ?? "", from: i, to: i, behind: i, level: level(i), water: water(i) });
    if (!i && left) lines.push({ key: "quarantine", side: true, count: left, note: quarantine ? "being sorted out" : "to be fixed", level: level(0), water: water(0) });
    const between = (places[n + 1] ?? i + 1) - i - 1, show = between > unfolded ? newest : between;
    for (let j = i + 1; j <= i + show; j++) lines.push({ key: `commit ${j}`, sha: commits[j]?.sha, from: j, to: j, title: commits[j]?.title ?? "", level: level(j), water: water(j) });
    if (between > show) lines.push({ key: `more ${i}`, more: true, from: i + show + 1, to: i + between, title: `${between - show} more commits`, level: level(i + show + 1), water: water(i + show + 1) });
  });
  if (unknown.length) lines.push({ key: "nowhere", labels: unknown, title: "", nowhere: true });
  return lines;
}

const keysOf = line => line.side ? ["quarantine"] : [...(line.labels ?? []).map(l => l.key), line.sha ? `commit ${line.sha}` : ""];

// shows says whether something in the log can be chosen by this key.
export const shows = (lines, key) => key !== "" && key !== "gate" && lines.some(l => keysOf(l).includes(key));

// logLine draws one. Choosing a label shows what happened there, and the rest of the line
// is about its commit. Spotted is whether an event points here.
export function logLine(line, chosen, spotted) {
  const label = l => {
    const b = el("button", l.bad ? "label bad" : "label", el("b", "", l.name));
    b.type = "button";
    b.dataset.key = `label ${l.key}`;
    b.dataset.show = l.show ?? l.key;
    b.style.setProperty("--level", `var(--level-${l.level})`);
    b.setAttribute("aria-pressed", String(l.key === chosen));
    return b;
  };
  const labels = (line.side ? [{ key: "quarantine", name: `${line.count} in quarantine`, bad: true, note: line.note }] : line.labels ?? []).map(l => [l, label(l)]);
  const offers = labels.map(([l]) => l.offer).filter(Boolean);
  const notes = labels.map(([l]) => l.note).filter(Boolean);
  const node = el("div", `commit${labels.length ? " at" : ""}${keysOf(line).includes(chosen) ? " chosen" : ""}${spotted ? " spotted" : ""}`,
    labels.length ? el("span", "labels", ...labels.map(([, b]) => b)) : null,
    line.title ? title(line) : null,
    line.behind ? el("span", "detail", `${line.behind} behind`) : null,
    ...offers.map(promote),
    notes.length ? el("span", `detail note${labels.some(([l]) => l.bad) ? " bad" : ""}`, notes.join(" · ")) : null,
    ...offers.map(o => el("span", "detail note", `${o.stage}: ${o.note}`)));
  node.dataset.show = line.sha ? `commit ${line.sha}` : labels.length ? labels[0][0].show ?? labels[0][0].key : "main";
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
