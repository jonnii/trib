// Sorts all work by who made it: a person, and each agent session that worked for them. That is
// what is on its way and what landed, as far back as the page has the branch.
import { more, places, sessionName, work } from "./lists.js";
import { dot, line } from "./parts/line.js";
import { view } from "./view.js";
import { age, clock, el, personOf, plural, since } from "./words.js";

// A person's sessions with nothing on its way show up to this many at first.
const atFirst = 5;

const alone = { name: "", session: "" };
const keyOf = (person, a) => `session ${JSON.stringify([person, a.name, a.session ?? ""])}`;

// peopleOf lists the people, and for each their sessions with the work and the commits of those.
// What several sessions made is in each. Whoever has work on its way comes first, and then
// whoever did something last.
export function peopleOf(data, pieces) {
  const sessions = new Map();
  const add = (o, kind) => {
    const person = personOf(o) || "Unknown person";
    for (const a of o.agents?.length ? o.agents : [alone]) {
      const key = keyOf(person, a);
      if (!sessions.has(key)) sessions.set(key, { key, person, agent: a, pieces: [], commits: [] });
      const of = sessions.get(key)[kind];
      if (!of.includes(o)) of.push(o);
    }
  };
  for (const p of pieces) if (p.state !== "closed") add(p, "pieces");
  for (const c of data.commits) add(c, "commits");
  const people = new Map();
  for (const s of sessions.values()) {
    s.last = Math.max(...s.pieces.map(p => new Date(p.at)), ...s.commits.map(c => new Date(c.time)));
    s.busy = s.pieces.some(p => !p.dormant);
    people.set(s.person, [...people.get(s.person) ?? [], s]);
  }
  const order = (a, b) => b.busy - a.busy || b.last - a.last;
  return [...people].map(([name, of]) => ({ name, sessions: of.sort(order) })).sort((a, b) => order(a.sessions[0], b.sessions[0]));
}

// openedOf is the session that somebody opened last, if any. Its work stands out in the river.
export function openedOf(people) {
  const all = people.flatMap(p => p.sessions), key = [...view.open].findLast(key => all.some(s => s.key === key));
  return all.find(s => s.key === key);
}

// The closer to landing, the more it says about how a session is doing.
const closest = ["checking", "ready", "aside", "back", "review", "held", "draft"];

// doing counts the work of a session by where it is.
function doing(s) {
  const by = Object.groupBy(s.pieces, p => p.state);
  return [...closest.filter(state => by[state]).map(state => `${by[state].length} ${places[state]}`), s.commits.length ? `${s.commits.length} landed` : ""].filter(Boolean);
}

// An ID is long, and those of one tool often start alike.
const tail = id => id.length > 8 ? `…${id.slice(-6)}` : id;
const shortName = a => a.name ? `${a.name} ${a.session ? tail(a.session) : "(session unknown)"}` : "no agent recorded";

function landed(c) {
  const node = line("button", { sign: dot("landed"), title: c.title, by: "landed", time: age(since(c.time)).replace("under ", "<") });
  node.type = "button";
  node.dataset.show = node.dataset.key = `commit ${c.sha}`;
  return node;
}

// session is called by what it did last, because its ID says nothing to people.
function session(s) {
  const pieces = s.pieces.toSorted((a, b) => closest.indexOf(a.state) - closest.indexOf(b.state) || new Date(b.at) - new Date(a.at));
  const newest = pieces[0] ?? s.commits.find(c => !c.title.startsWith("Merge ")) ?? s.commits[0];
  const node = more(s.key, line("summary", { sign: dot(pieces.length ? `${pieces[0].state}${pieces[0].trouble ? " trouble" : ""}` : "landed"), title: newest.title,
    by: [shortName(s.agent), ...doing(s)].join(" · "), time: age((Date.now() - s.last) / 1000).replace("under ", "<"), loud: true }),
  s.agent.name ? el("p", "detail", sessionName(s.agent)) : null, ...pieces.map(p => work(p)), ...s.commits.map(landed));
  node.className = "piece session";
  return node;
}

// listOf draws everybody's sessions.
export function listOf(people, data) {
  const oldest = data.commits.at(-1);
  return [el("h2", "", "By agent session", oldest ? el("span", "detail", ` on its way, and landed since ${clock(oldest.time)}`) : null),
    ...people.length ? people.flatMap(p => {
      const shown = p.sessions.filter((s, i) => s.busy || i < atFirst), rest = p.sessions.filter(s => !shown.includes(s)), n = p.sessions.filter(s => s.agent.name).length;
      return [el("h3", "part", p.name, n ? el("span", "detail", ` ${plural(n, "session")}`) : null), ...shown.map(session),
        rest.length ? more(`sessions of ${p.name}`, `Show ${rest.length} more`, ...rest.map(session)) : null];
    }) : [el("p", "none", "Nobody has made anything yet.")]].filter(Boolean);
}
