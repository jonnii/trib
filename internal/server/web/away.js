// Says what happened while somebody was away: what landed, what went wrong and was fixed, and what
// needs a person now. The browser remembers when they last looked, and away.json has the rest.
import { took } from "./dials.js";
import { offers } from "./promote.js";
import { more } from "./lists.js";
import { dot, line } from "./parts/line.js";
import { clock, day, el, list, personOf, plural, short } from "./words.js";

const minute = 60e3, awayFor = 30 * minute, showFor = 10 * minute, glance = 10e3;

// visit says what to remember now that somebody looks: last is when they last did, and from and
// back are when they left and came back. Done is when they have seen what happened. Who only
// glances at the page hasn't, so their absence goes on.
export function visit(was, now) {
  if (!was?.last) return { last: now };
  if (now - was.last < awayFor) return { ...was, last: now };
  const unseen = was.from && !was.done && was.last - was.back < glance;
  return { from: unseen ? was.from : was.last, back: now, last: now };
}

export const showing = (v, now) => Boolean(v?.from) && !v.done && now - v.back < showFor;

// Projects of a trib host share what the browser keeps.
const place = `seen ${location.pathname}`;
let visited = null, known = null, asked = "", problem = "", open = false;

function keep(v) {
  visited = v;
  localStorage.setItem(place, JSON.stringify(v));
}

function remembered() {
  try {
    return JSON.parse(localStorage.getItem(place));
  } catch {
    return null;
  }
}

// follow notices that somebody looks, or closed the list, and gets what they missed.
export async function follow(show, changed, now = Date.now()) {
  if (document.visibilityState === "visible") keep(visit(remembered(), now));
  if (open && show !== "away") seen();
  open = show === "away";
  if (!visited?.from || !open && !showing(visited, now)) return;
  const { from, back } = visited, key = `${from} ${back}`;
  if (asked === key) return;
  asked = key;
  known = null;
  problem = "";
  let got = null;
  try {
    const reply = await fetch(`away.json?${new URLSearchParams({ from: new Date(from).toISOString(), to: new Date(back).toISOString() })}`, { signal: AbortSignal.timeout(60_000) });
    if (!reply.ok) throw new Error((await reply.text()).trim() || reply.status);
    got = await reply.json();
  } catch (err) {
    problem = `Can’t get what happened: ${err.message}`;
  }
  if (asked !== key) return; // they were away again
  known = got;
  changed();
}

// seen takes the summary off the page.
export const seen = () => { if (visited?.from) keep({ ...visited, done: true }); };

// since is when somebody left, or nothing if the browser doesn't know of an absence.
export const since = () => visited?.from;

const during = (a, t) => t && new Date(t) >= new Date(a.from) && new Date(t) <= new Date(a.to);
const length = o => (new Date(o.to ?? o.ended) - new Date(o.from ?? o.began)) / 1000;

// outagesOf are the times that a stage was broken and works again.
const outagesOf = (data, a) => data.stages.flatMap(s => (s.outages ?? []).filter(o => during(a, o.ended)).map(o => ({ ...o, stage: s.name })));

// makerOf is one agent's session, or a person.
const makerOf = l => l.agents?.[0] ? `agent ${l.agents[0].name} ${l.agents[0].session ?? personOf(l)}` : `person ${personOf(l)}`;

function landed(a) {
  const makers = [...new Set(a.landed.map(makerOf))], agents = makers.filter(m => m.startsWith("agent ")).length, people = makers.length - agents;
  if (!a.landed.length) return { about: "Landed", text: "Nothing." };
  return { about: "Landed", first: plural(a.landed.length, "change"), text: `from ${list([agents ? plural(agents, "agent") : "", people ? people === 1 ? "1 person" : `${people} people` : ""].filter(Boolean))}.` };
}

// fixed has a sentence for each kind of trouble. The worst comes first, and stands out.
function fixed(a, outages) {
  const said = [], n = a.fixed.length, all = some => took(some.reduce((sum, o) => sum + length(o), 0));
  if (a.paused.length === 1) said.push([`Nothing landed for ${all(a.paused)}`, `from ${clock(a.paused[0].from)}.`]);
  else if (a.paused.length) said.push([`Nothing landed for ${all(a.paused)}`, `in ${a.paused.length} stretches.`]);
  for (const stage of new Set(outages.map(o => o.stage))) {
    const some = outages.filter(o => o.stage === stage);
    said.push([`${stage} was broken for ${all(some)}`, some.length === 1 ? `from ${clock(some[0].began)}.` : `in ${some.length} stretches.`]);
  }
  for (const stage of new Set(a.hotfixes.map(h => h.stage))) {
    const some = a.hotfixes.filter(h => h.stage === stage);
    said.push(some.length === 1 ? [`A hotfix went to ${stage}`, `at ${clock(some[0].time)}.`] : [`${some.length} hotfixes went to ${stage}.`]);
  }
  const conflicts = a.fixed.filter(f => f.conflict).length, some = n > conflicts && conflicts;
  if (n) said.push([`${plural(n, "change")} ${n === conflicts ? "conflicted with other work" : n === 1 ? "was handed back" : "were handed back"}`, `and ${n === 1 ? "has" : "have"} landed since${some ? `, ${some} after a conflict` : ""}.`]);
  if (!said.length) return null;
  const [[first, text], ...rest] = said.slice(0, 3);
  return { about: "Fixed", first, text: [text, ...rest.flat()].filter(Boolean).join(" ") };
}

// yours is what needs a person now, whenever that began.
function yours(data, wanted) {
  const count = (n, one, many) => n ? [n === 1 ? `1 ${one}.` : `${n} ${many}.`] : [], from = offers(data).flatMap(o => o.from);
  const review = wanted.filter(n => n.pull).length, back = wanted.filter(n => n.piece && !n.pull).length, out = wanted.filter(n => n.key.startsWith("out ")).length, hotfixes = from.filter(f => f.hotfix).length;
  const said = [...count(back, "change was handed back and nobody picked it up", "changes were handed back and nobody picked them up"), ...count(wanted.length - review - back - out, "hotfix can’t get into the branch", "hotfixes can’t get into the branch"),
    ...count(out, "commit is still in quarantine", "commits are still in quarantine"), ...count(review, "pull request to look at", "pull requests to look at"),
    ...count(hotfixes, "hotfix to promote", "hotfixes to promote"), ...count(from.length - hotfixes, "version to promote", "versions to promote")];
  return said.length ? { about: "You", first: said[0], text: said.slice(1).join(" ") } : { about: "You", text: "Nothing needs you." };
}

// factsOf says it all in a few words, or nothing if nothing happened.
export function factsOf(a, data, wanted) {
  const outages = outagesOf(data, a);
  if (![a.landed, a.fixed, a.paused, a.hotfixes, outages].some(some => some.length)) return null;
  return [landed(a), fixed(a, outages), yours(data, wanted)].filter(Boolean);
}

const button = (label, act) => {
  const b = Object.assign(el("button", "fold", label), { type: "button" });
  b.dataset.away = b.dataset.key = act;
  return b;
};

// draw draws the summary from what there is to say.
export const draw = (from, facts) => [el("div", "top", el("h2", "", "While you were away ", el("span", "detail", `since ${clock(from)}`)), el("div", "acts", button("See all", "all"), button("Hide", "hide"))),
  el("dl", "facts", ...facts.flatMap(f => [el("dt", "", f.about), el("dd", "", f.first ? el("b", "", f.first) : null, f.first && f.text ? " " : null, f.text)]))];

// summary is what the page has under its headline, for as long as it is news.
export function summary(data, wanted, now = Date.now()) {
  const facts = known && showing(visited, now) && factsOf(known, data, wanted);
  return facts ? draw(known.from, facts) : [];
}

const part = (title, n) => el("h3", "part", `${title} `, el("span", "number", String(n)));
const often = n => n === 1 ? "" : n === 2 ? " twice" : ` ${n} times`;

// troubles lists what went wrong and is fine again, newest first.
function troubles(a, outages) {
  return [
    ...a.paused.map(p => ({ at: p.from, title: `Nothing landed for ${took(length(p))}`, by: `although work was in line, until ${clock(p.to)}` })),
    ...outages.map(o => ({ at: o.began, title: `${o.stage} was broken for ${took(length(o))}`, by: [o.checks?.length ? `${list(o.checks)} failed` : "", o.why].filter(Boolean).join(": ") })),
    ...a.hotfixes.map(h => ({ at: h.time, title: h.title, by: `hotfix, went to ${h.stage}` })),
    ...a.fixed.map(f => ({ at: f.back, title: f.title, by: [f.by, `${f.conflict ? "conflicted with other work" : "handed back"}${often(f.times)}, landed ${clock(f.landed)}`].filter(Boolean).join(" · ") })),
  ].sort((x, y) => new Date(y.at) - new Date(x.at)).map(t => el("li", "", line("div", { sign: dot("landed"), title: t.title, by: t.by, time: day(t.at), loud: true })));
}

// An agent that commits under its own name needn't be said twice.
const madeBy = l => l.agents?.[0] && !l.agents[0].name.startsWith(personOf(l).toLowerCase()) ? `${personOf(l)} with ${l.agents[0].name}` : personOf(l);

// change leads to a commit, as far back as the page has them.
function change(l, commits, own) {
  const leads = commits.has(l.commit), node = line(leads ? "button" : "div", { sign: own ? dot("landed") : null, title: l.title, by: own ? madeBy(l) : "", time: day(l.time), loud: true });
  if (leads) Object.assign(node, { type: "button" }).dataset.show = node.dataset.key = `commit ${l.commit}`;
  return node;
}

// groups has what each agent or person landed, whoever landed something last first. A group is
// called by its newest change that isn't just a merge.
function groups(a, commits) {
  const by = new Map();
  for (const l of a.landed) by.set(makerOf(l), [...by.get(makerOf(l)) ?? [], l]);
  return [...by.values()].map(some => {
    if (some.length === 1) return el("li", "", change(some[0], commits, true));
    const l = some.find(l => !l.title.startsWith("Merge ")) ?? some[0], rest = `and ${some.length - 1} more by the same ${l.agents?.[0] ? "agent" : "person"}`;
    return el("li", "", more(`away ${short(some.at(-1).commit)}`, line("summary", { sign: dot("landed"), title: l.title, by: `${madeBy(l)} · ${rest}`, time: day(some[0].time), loud: true }), ...some.map(l => change(l, commits))));
  });
}

const atFirst = 8;

// listOf draws everything that happened.
export function listOf(a, data, left = a.from) {
  const outages = outagesOf(data, a), wrong = troubles(a, outages), all = groups(a, new Set(data.commits.map(c => c.sha))), rest = all.slice(atFirst);
  return [el("h2", "", "While you were away ", el("span", "detail", `since ${clock(a.from)}`)),
    new Date(a.from) - new Date(left) > minute ? el("p", "detail", `You were last here ${clock(left)}. trib can’t say what happened before ${clock(a.from)}.`) : null,
    ...wrong.length ? [part("Went wrong and was fixed", wrong.length), el("ul", "", ...wrong)] : [],
    ...all.length ? [part("Landed", a.landed.length), el("ul", "", ...all.slice(0, atFirst)), rest.length ? more("away rest", `Show ${rest.length} more`, el("ul", "", ...rest)) : null] : [],
    wrong.length || all.length ? null : el("p", "none", "Nothing landed, and nothing went wrong.")].filter(Boolean);
}

export const view = data => known ? listOf(known, data, visited?.from) : [el("p", "none", problem || "Loading")];
