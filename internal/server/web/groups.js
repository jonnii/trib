// Sorts all work by who made it or where it is: by person, by agent session or by folder. The
// river has a lane for each group with work on its way, and the list has what landed too, as far
// back as the page has the branch.
import { folderName, more, places, sessionName, work } from "./lists.js";
import { dot, line } from "./parts/line.js";
import { view } from "./view.js";
import { age, clock, el, personOf, plural, since } from "./words.js";

// Groups with nothing on their way show up to this many at first.
const atFirst = 5;

const alone = { name: "", session: "" };
const whoOf = o => personOf(o) || "Unknown person";

// The groups that something is in, each with what sets it apart.
const kinds = {
  author: o => [{ id: [whoOf(o)], name: whoOf(o) }],
  session: o => (o.agents?.length ? o.agents : [alone]).map(a => ({ id: [whoOf(o), a.name, a.session ?? ""], person: whoOf(o), agent: a })),
  // Files at the top, such as a README, often change along with a folder. Then that says where work is.
  folder: o => o.folders?.length ? (o.folders.length > 1 ? o.folders.filter(f => f !== ".") : o.folders).map(f => ({ id: [f], name: folderName(f) })) : [{ id: [""], name: "No files yet", last: true }],
};
export const several = { author: "Several people", session: "Several sessions", folder: "Several folders" };

// groupsFor lists the groups with their work and their commits, in the order that they are shown.
// What belongs to several is in each. Those with work on its way are in an order that doesn't
// change while people work, so that lanes stay where they are. The rest is newest first.
export function groupsFor(data, pieces, by) {
  const groups = new Map();
  const add = (o, what) => {
    for (const { id, ...of } of kinds[by](o)) {
      const key = `${by} ${JSON.stringify(id)}`;
      if (!groups.has(key)) groups.set(key, { key, ...of, pieces: [], commits: [] });
      const all = groups.get(key)[what];
      if (!all.includes(o)) all.push(o);
    }
  };
  for (const p of pieces) if (p.state !== "closed") add(p, "pieces");
  if (by !== "folder") for (const c of data.commits) add(c, "commits"); // trib doesn't say what those changed
  const list = [...groups.values()];
  for (const g of list) g.latest = Math.max(...g.pieces.map(p => new Date(p.at)), ...g.commits.map(c => new Date(c.time)));
  const going = g => g.pieces.length > 0, order = (a, b) => Boolean(a.last) - Boolean(b.last) || going(b) - going(a) || (going(a) ? a.key.localeCompare(b.key) : b.latest - a.latest);
  list.sort(order);
  if (by !== "session") return list;
  // A person's sessions stay together, and whoever has work on its way comes first.
  const people = [...Map.groupBy(list, g => g.person).values()];
  return people.sort((a, b) => order({ ...a[0], key: a[0].person }, { ...b[0], key: b[0].person })).flat();
}

// lanesOf has a lane for each group with work on its way. What is in several groups has one of its
// own, because every piece of work is one dot.
export function lanesOf(groups, by) {
  const lanes = groups.filter(g => g.pieces.length).map(g => ({ key: g.key, name: g.name ?? titleOf(g), of: g.pieces.filter(p => groups.every(o => o === g || !o.pieces.includes(p))) }));
  const all = new Set(groups.flatMap(g => g.pieces)), one = new Set(lanes.flatMap(l => l.of)), shared = [...all].filter(p => !one.has(p));
  const own = lanes.filter(l => l.of.length).map((l, i) => ({ ...l, number: i + 1 }));
  return shared.length ? [...own, { key: "", name: several[by], of: shared }] : own;
}

// openedOf is the group that somebody opened last, if any. Its work stands out in the river.
export const openedOf = groups => groups.find(g => g.key === [...view.open].findLast(key => groups.some(g => g.key === key)));

// The closer to landing, the more it says about how a group is doing.
const closest = ["checking", "ready", "aside", "back", "review", "held", "draft"];
const sorted = g => g.pieces.toSorted((a, b) => closest.indexOf(a.state) - closest.indexOf(b.state) || new Date(b.at) - new Date(a.at));

// doing counts the work of a group by where it is.
function doing(g) {
  const by = Object.groupBy(g.pieces, p => p.state);
  return [...closest.filter(state => by[state]).map(state => `${by[state].length} ${places[state]}`), g.commits.length ? `${g.commits.length} landed` : ""].filter(Boolean);
}

// titleOf is what a session did last, because its ID says nothing to people.
const titleOf = g => (sorted(g)[0] ?? g.commits.find(c => !c.title.startsWith("Merge ")) ?? g.commits[0]).title;

// An ID is long, and those of one tool often start alike.
const tail = id => id.length > 8 ? `…${id.slice(-6)}` : id;
const shortName = a => a.name ? `${a.name} ${a.session ? tail(a.session) : "(session unknown)"}` : "no agent recorded";
const ageOf = time => age(since(time)).replace("under ", "<");

function landed(c) {
  const node = line("button", { sign: dot("landed"), title: c.title, by: "landed", time: ageOf(c.time) });
  node.type = "button";
  node.dataset.show = node.dataset.key = `commit ${c.sha}`;
  return node;
}

// group draws one, with the number of its lane if it has one of its own.
function group(g, number) {
  const node = more(g.key, line("summary", { sign: number ? el("span", "step", `${number}`) : dot(sorted(g)[0]?.state ?? "landed"), title: g.name ?? titleOf(g),
    by: [g.agent ? shortName(g.agent) : "", ...doing(g)].filter(Boolean).join(" · "), time: ageOf(g.latest), loud: true }),
  g.agent?.name ? el("p", "detail", sessionName(g.agent)) : null, ...sorted(g).map(p => work(p)), ...g.commits.map(landed));
  node.className = "piece group-of";
  return node;
}

const titles = { author: "By person", session: "By agent session", folder: "By folder" };

// listOf draws all groups.
export function listOf(groups, by, data) {
  const oldest = by === "folder" ? null : data.commits.at(-1), numbers = new Map(lanesOf(groups, by).map(l => [l.key, l.number]));
  const some = (of, key) => {
    const shown = of.filter((g, i) => g.pieces.length || i < atFirst), rest = of.slice(shown.length), draw = g => group(g, numbers.get(g.key));
    return [...shown.map(draw), rest.length ? more(`rest of ${key}`, `Show ${rest.length} more`, ...rest.map(draw)) : null];
  };
  return [el("h2", "", titles[by], el("span", "detail", oldest ? ` on its way, and landed since ${clock(oldest.time)}` : " on its way")),
    ...!groups.length ? [el("p", "none", "Nothing is on its way.")] : by !== "session" ? some(groups, by)
      : [...Map.groupBy(groups, g => g.person)].flatMap(([person, of]) => {
        const n = of.filter(g => g.agent.name).length;
        return [el("h3", "part", person, n ? el("span", "detail", ` ${plural(n, "session")}`) : null), ...some(of, person)];
      })].filter(Boolean);
}
