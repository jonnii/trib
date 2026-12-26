// Which view of the page somebody looks at. Each has a file in views/, so that a new one is
// that file and a line here, and nothing in page.js.
//
// A view has:
//   key      what `show` in the address is, or starts with if the view is of one thing of many
//   named    true if it is of one thing of many, whose name follows the key
//   here     whether there is something to show now, given the page and the name
//   instead  the view that people get if there isn't. Without it that is the river's history.
//   quiet    true if nothing is picked in it, so that the page looks as it does at first
//   about    what the events beside it are about, given the name
//   follow   gets what it needs while somebody looks. It is told "" when nobody does.
//   act      what happens when somebody presses something with data-do in it, or sends a form that
//            has that. It gets the dataset, and what was typed.
//   draw     what is in the list, given the page and the name
//
// The page is what drawWork in page.js has worked out: data, upper, pieces and so on.
import away from "./views/away.js";
import dial from "./views/dial.js";
import environments from "./views/environments.js";
import events from "./views/events.js";
import groups from "./views/groups.js";
import needs from "./views/needs.js";
import output from "./views/output.js";
import promote from "./views/promote.js";
import releases from "./views/releases.js";
import run from "./views/run.js";
import search from "./views/search.js";
import stretch from "./views/stretch.js";
import tests from "./views/tests.js";
import worker from "./views/worker.js";
import workers from "./views/workers.js";

const views = [away, dial, environments, events, groups, needs, output, promote, releases, run, tests, worker, workers];

// history is the river of what landed. It is on the page itself, not in the list.
export const history = { key: "main", draw: () => [] };

const matches = (v, show) => v.named ? show.startsWith(`${v.key} `) : show === v.key;
const nameOf = (v, show) => v.named ? show.slice(v.key.length + 1) : show;

// settle returns what to show instead if there is nothing to see where somebody is.
export function settle(show, page) {
  const v = views.find(o => matches(o, show));
  return !v || !v.here || v.here(page, nameOf(v, show)) ? show : v.instead ?? history.key;
}

// known says whether a view has a file here, or is one of the river's stretches.
export const known = (show, upper) => views.some(v => matches(v, show)) || upper.some(s => s.key === show);

// lookedAt returns the view that somebody looks at and its name. Searching goes before all others.
export function lookedAt(show, upper, searching) {
  const v = searching ? search : views.find(o => matches(o, show)) ?? (upper.some(s => s.key === show) ? stretch : history);
  return { ...v, name: nameOf(v, show) };
}

// aboutOf returns what the events are about, for what people picked.
export function aboutOf(show) {
  const v = views.find(o => matches(o, show));
  if (v) return v.about?.(nameOf(v, show)) ?? {};
  const [, kind, name] = show.match(/^(stage|commit) (.*)/) ?? [];
  return kind ? { [kind]: name } : {};
}

// follow lets each view get what it needs, or stop, as somebody looks at one of them.
export function follow(looked, data, changed) {
  for (const v of views) v.follow?.(v.key === looked.key ? looked.name : "", data, changed);
}
