// Shows single tests that need a look: which are muted, which fail at random, which got slower and
// which never run. It comes from tests.json. People can mute one here, and trib watch does it.
import { below } from "./address.js";
import { more } from "./lists.js";
import { small } from "./parts/chart.js";
import { dot, line } from "./parts/line.js";
import { age, clock, day, el, length, plural, short, since } from "./words.js";

let known = null, asked = "", problem = "";

// deciding is what somebody is about to do: about has the test, asks says that trib wants to know
// why, and why is what they typed.
const deciding = { about: "", asks: false, why: "", sending: false, sent: 0, error: "" };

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
  deciding.sent = 0;
  changed();
}

// broken lets a long name wrap between the words in it.
const broken = name => el("span", "", ...name.split(/(?<=[a-z0-9])(?=[A-Z])|(?<=[_./])/).flatMap((word, i) => i ? [document.createElement("wbr"), word] : [word]));

// cost is in minutes for longer than an age, so that the parts of one still add up.
const cost = seconds => seconds >= 3600 && seconds < 6 * 3600 ? `${Math.floor(seconds / 60)}m` : age(seconds);

const often = t => `${t.flaky} of ${plural(t.runs, "run")}`;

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

// left says how long a mute lasts. Whole days are enough until the last one.
export function left(until) {
  const s = Math.max(0, -since(until));
  return s < 86400 ? `ends in ${age(s)}` : `ends in ${plural(Math.round(s / 86400), "day")}`;
}

const press = (label, what, about) => {
  const b = el("button", "fold", label);
  b.type = "button";
  b.dataset.do = what;
  b.dataset.about = about;
  b.dataset.key = `${what} ${about}`;
  return b;
};

const same = (a, b) => a.check === b.check && (a.group ?? "") === (b.group ?? "") && a.name === b.name;

// decide has what somebody can do about a test that is muted, or fails at random. Of a part of a
// muted test, that is about the whole test.
function decide(data, t) {
  const m = t.mute ?? t, { check, group, name } = m, about = JSON.stringify({ check, group, name });
  const asks = data.muting?.find(a => same(a, m));
  if (asks) return el("p", "detail", `${asks.off ? "Unmuting" : "Muting"} it: waiting for trib watch to pick it up.`);
  if (deciding.about === about && Date.now() - deciding.sent < 60_000) return el("p", "detail", "Asked trib watch to do it.");
  if (document.documentElement.dataset.looks !== undefined) return el("p", "detail", "Only people who can push to the repository can mute a test.");
  if (!data.mutes) return el("div", "decide", el("p", "detail", "This page can’t mute tests, because no trib watch asks it which. From a clone, you can:"),
    el("pre", "", t.mute ? `trib tests unmute '${name.replaceAll("'", "'\\''")}'` : `trib tests mute '${name.replaceAll("'", "'\\''")}' -why "…"`));
  const error = deciding.about === about && deciding.error ? el("p", "why", deciding.error) : null;
  if (deciding.about === about && deciding.sending) return el("p", "detail", "Sending");
  if (deciding.about !== about || !deciding.asks) return el("div", "decide", error, press(t.mute ? "Mute for 7 more days" : "Mute for 7 days", "why", about), t.mute ? press("Unmute", "unmute", about) : null);
  const why = el("input", "typed"), form = el("form", "decide", el("p", "detail", "It still runs, but its failures don’t hold up work. Others see why you muted it."), error, why);
  Object.assign(why, { type: "text", maxLength: 200, required: true, placeholder: "Why, or who mends it" });
  why.setAttribute("aria-label", "Why you mute it");
  why.setAttribute("value", deciding.why);
  why.dataset.key = `reason ${about}`;
  form.dataset.do = "mute";
  form.dataset.about = about;
  const go = el("button", "fold", "Mute it");
  go.type = "submit";
  go.dataset.key = `mute ${about}`;
  form.append(go, press("Not now", "no", about));
  return form;
}

// act does what somebody pressed. A form comes with what they typed.
export async function act({ do: what, about }, typed, changed) {
  Object.assign(deciding, { about, sent: 0, error: "", why: typed ?? "", asks: what === "why", sending: what === "mute" || what === "unmute" });
  changed();
  if (what === "why") document.querySelector("#list input.typed")?.focus();
  if (!deciding.sending) return;
  try {
    const reply = await fetch(below("mute"), { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ...JSON.parse(about), ...what === "unmute" ? { off: true } : { why: typed } }) });
    if (!reply.ok) throw new Error((await reply.text()).trim() || reply.status);
    if (deciding.about === about) deciding.sent = Date.now();
  } catch (err) {
    if (deciding.about === about) Object.assign(deciding, { error: `That didn’t work: ${err.message}`, asks: what === "mute" });
  }
  if (deciding.about === about) deciding.sending = false;
  changed();
}

function muted(data, t) {
  const m = t.mute, whole = m.name === t.name ? "" : `, with all of ${m.name}`;
  const d = more(`test ${t.check} ${t.name}`, line("summary", { sign: dot("closed"), title: broken(t.name), by: left(m.until), time: t.last ? day(t.last.time) : "" }),
    el("p", "detail", `Muted by ${m.by} ${age(since(m.time))} ago${whole}${m.why ? `: ${m.why}` : ""}`),
    el("p", "detail", t.let ? `Since then ${plural(t.let, "failure")} didn’t hold up work.` : "It hasn’t failed since then."),
    t.last ? el("p", "detail", lastTime(t.last)) : null, history(t), t.last?.said ? el("pre", "", t.last.said) : null,
    el("p", "detail", `In ${t.check}${t.group ? `, ${t.group}` : ""}`), decide(data, t));
  d.className = "piece";
  return d;
}

function random(data, t) {
  const always = t.failed - t.flaky;
  const d = more(`test ${t.check} ${t.name}`, line("summary", { sign: dot("trouble"), title: broken(t.name), by: `${often(t)} · cost ${cost(t.wasted)}`, time: day(t.last.time) }),
    el("p", "detail", `It passed on the same files each time. ${lastTime(t.last)}${always ? ` It also failed ${always === 1 ? "once" : `${always} times`} without that.` : ""}`),
    history(t), t.last.said ? el("pre", "", t.last.said) : null,
    el("p", "detail", `In ${t.check}${t.group ? `, ${t.group}` : ""}`), decide(data, t));
  d.className = "piece";
  return d;
}

const slower = t => line("div", { sign: dot("late"), title: broken(t.name), by: `${length(t.usually)} before · ${t.check}`, time: length(t.lately) });
const skipped = t => line("div", { sign: dot("closed"), title: broken(t.name), by: [t.why || "skipped", t.check].join(" · "), loud: true });

const part = (title, note, all, draw) => all.length ? [el("h3", "part", title, el("span", "detail", ` ${note}`)), ...all.map(draw)] : [];

// listOf draws the list.
export function listOf(report, data) {
  const muting = report.muted ?? [];
  const nodes = [el("h2", "", "Tests"), el("p", "detail", `${plural(report.known, "test")} in ${plural(report.checks.length, "check")}. In 14 days ${report.flaky || "none"} of ${plural(report.runs, "run")} failed at random${report.wasted ? `, which cost ${cost(report.wasted)} of worker time` : ""}.`),
    ...part("Muted", "can fail without holding up work", muting, t => muted(data, t)),
    ...part("Fail at random", "failed, then passed on the same files", report.random, t => random(data, t)),
    ...part("Got slower", "than usual, lately", report.slower, slower),
    ...part("Never run", "skipped each time", report.skipped, skipped)];
  if (!muting.length && !report.random.length && !report.slower.length && !report.skipped.length) nodes.push(el("p", "none", "None of them needs a look."));
  return nodes;
}

export const view = data => known ? [...listOf(known, data), problem ? el("p", "why", problem) : null] : [el("h2", "", "Tests"), el("p", "none", problem || "Loading")];
