// Shows single tests that need a look: which fail at random, which got slower and which never
// run. It comes from tests.json.
import { below } from "./address.js";
import { more } from "./lists.js";
import { small } from "./parts/chart.js";
import { dot, line } from "./parts/line.js";
import { age, clock, day, el, length, plural, short } from "./words.js";

let known = null, asked = "", problem = "";

// follow gets the tests if somebody looks at them, and again once there is news about any.
export async function follow(name, data, changed) {
  const now = data.test_book;
  if (!name || asked === now) return;
  asked = now;
  let got = null;
  problem = "";
  try {
    const reply = await fetch(below("tests.json"), { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok) throw new Error((await reply.text()).trim() || reply.status);
    got = await reply.json();
  } catch (err) {
    if (asked === now) problem = `Can’t get the tests: ${err.message}`;
  }
  if (asked !== now) return; // there is something newer
  known = got ?? known;
  changed();
}

// broken lets a long name wrap between the words in it.
const broken = name => el("span", "", ...name.split(/(?<=[a-z0-9])(?=[A-Z])|(?<=[_./])/).flatMap((word, i) => i ? [document.createElement("wbr"), word] : [word]));

// cost is in minutes for longer than an age, so that the parts of one still add up.
const cost = seconds => seconds >= 3600 && seconds < 6 * 3600 ? `${Math.floor(seconds / 60)}m` : age(seconds);

const often = t => `${t.flaky} of ${plural(t.runs, "run")} failed`;

// history has a dot for each run since the test first failed.
function history(t) {
  if (!t.past?.length) return null;
  const top = Math.max(.001, ...t.past.map(p => p.seconds)), failed = t.past.filter(p => p.failed).length;
  return small({ says: `Its last ${plural(t.past.length, "run")}, of which ${failed} failed`, lines: [],
    dots: t.past.map((p, i) => ({ x: .01 + .98 * i / Math.max(1, t.past.length - 1), y: .1 + .8 * p.seconds / top, odd: p.failed, title: `${p.failed ? "Failed" : "Passed"} after ${length(p.seconds)}, ${clock(p.time)}` })) });
}

// lastTime says when a test failed, and for which work.
export function lastTime(f) {
  const at = day(f.time), work = f.title ? `“${f.title}”` : f.commit ? short(f.commit) : "";
  return `Last ${/:/.test(at) ? "at" : "on"} ${at}${f.on ? ` on ${f.on}` : ""}${work ? `, for ${work}` : ""}.`;
}

function random(t) {
  const always = t.failed - t.flaky;
  const d = more(`test ${t.check} ${t.name}`, line("summary", { sign: dot("trouble"), title: broken(t.name), by: `${often(t)} · cost ${cost(t.wasted)}`, time: day(t.last.time) }),
    el("p", "detail", `It passed on the same files each time. ${lastTime(t.last)}${always ? ` It also failed ${always === 1 ? "once" : `${always} times`} without that.` : ""}`),
    history(t), t.last.said ? el("pre", "", t.last.said) : null,
    el("p", "detail", `In ${t.check}${t.group ? `, ${t.group}` : ""}`));
  d.className = "piece";
  return d;
}

const slower = t => line("div", { sign: dot("late"), title: broken(t.name), by: `${length(t.usually)} before · ${t.check}`, time: length(t.lately) });
const skipped = t => line("div", { sign: dot("closed"), title: broken(t.name), by: [t.why || "skipped", t.check].join(" · "), loud: true });

const part = (title, note, all, draw) => all.length ? [el("h3", "part", title, el("span", "detail", ` ${note}`)), ...all.map(draw)] : [];

// listOf draws the list.
export function listOf(report) {
  const nodes = [el("h2", "", "Tests"), el("p", "detail", `${plural(report.known, "test")} in ${plural(report.checks.length, "check")}. In 14 days ${report.flaky || "none"} of ${plural(report.runs, "run")} failed at random${report.wasted ? `, which cost ${cost(report.wasted)} of worker time` : ""}.`),
    ...part("Fail at random", "failed, then passed on the same files", report.random, random),
    ...part("Got slower", "than usual, lately", report.slower, slower),
    ...part("Never run", "skipped each time", report.skipped, skipped)];
  if (!report.random.length && !report.slower.length && !report.skipped.length) nodes.push(el("p", "none", "None of them needs a look."));
  return nodes;
}

export const view = () => known ? [...listOf(known), problem ? el("p", "why", problem) : null] : [el("h2", "", "Tests"), el("p", "none", problem || "Loading")];
