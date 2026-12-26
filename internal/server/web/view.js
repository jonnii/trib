// Keeps what someone looks at in the page's address, so that a reload, the back button
// and a link all bring it back. Only what people do changes it. News never does.

import { below, layout, openRun, parse, root, write } from "./address.js";

// show is what someone picked in the river, "promote" for what a promotion would change, or
// "events" if it is nothing. A promotion is about a stage and a commit. Open has the keys of
// what someone opened, by is what all work is grouped by, me is whose work stands out, and unfold those of the history that they unfolded.
export const view = { show: "", track: "", stage: "", commit: "", find: "", by: "", me: "", open: new Set(), unfold: new Set() };

// What isn't in the address is in the browser's history: how the page is laid out, and what it
// opened on if the address doesn't say. So a reload and the back button keep that too, and a
// link doesn't have it.
export function read() {
  const { show, open = [] } = history.state ?? {};
  Object.assign(view, parse(new URL(location)));
  for (const key of open) view.open.add(key);
  view.me ||= localStorage.getItem("me") ?? "";
  view.show ||= show ?? "";
}

function keep(how, url, show) {
  history[how]({ show, open: layout.filter(key => view.open.has(key)) }, "", url);
}

// save puts the view in the address. With step, the back button returns to the one before.
function save(step = false) {
  // The page's own address stays short for as long as people look at what it opened on.
  const opened = location.pathname === root.pathname && history.state?.show === view.show;
  const to = below(write(opened ? { ...view, show: "" } : view));
  keep(step && to.href !== location.href ? "pushState" : "replaceState", to, opened ? view.show : "");
}

// start sets what the page opens on when the address doesn't say. The address stays as it
// is, because a bookmark of it should open on what matters then.
export function start(show) {
  view.show = show;
  keep("replaceState", "", show);
}

// follow goes after the work that a link has open, if it has moved on since.
export function follow(upper, commits) {
  // An address has only the start of a hash.
  const picked = view.show.startsWith("commit ") && commits.find(c => `commit ${c.sha}`.startsWith(view.show));
  if (picked) view.show = `commit ${picked.sha}`;

  const has = s => s.pieces.some(p => view.open.has(`piece ${p.name}`)), here = upper.find(s => s.key === view.show);
  if (here && !view.find && !has(here)) view.show = upper.find(has)?.key ?? view.show;
}

// Move between lists, keeping expanded rows when the branch and its stages
// share a list. A lane click selects one group or closes it on a second click.
export function select(view, show, { stage = "", lane } = {}) {
  const list = key => key === "main" || key === "quarantine" || /^(stage|commit) /.test(key) ? "main" : key;
  const openLane = lane && !view.open.has(lane);
  if (list(show) !== list(view.show)) {
    view.open = new Set(layout.filter(key => view.open.has(key)));
    view.unfold.clear();
  }
  if (lane != null) {
    for (const key of view.open) if (key.startsWith(`${view.by} `)) view.open.delete(key);
    if (openLane) view.open.add(lane);
  }
  const step = show !== view.show || stage !== view.stage || view.find !== "";
  Object.assign(view, { show, stage, commit: "", find: "" });
  openRun(view);
  return step;
}

export function go(show, options) {
  save(select(view, show, options));
}

// Restoring an open piece from a link can also expand its parents.
// Only a click should rewrite the address.
export function expand(keys, remember) {
  for (const key of keys) view.open.add(key);
  if (remember) save();
}

export function toggle(key, open = !view.open.has(key)) {
  if (open === view.open.has(key)) return false;
  if (open) view.open.add(key);
  else view.open.delete(key);
  save();
  return true;
}

export function fold(key) {
  if (!view.unfold.delete(key)) view.unfold.add(key);
  save();
}

export function track(name) {
  view.track = view.track === name ? "" : name;
  save();
}

export function search(text) {
  // Back undoes the entire search in one step.
  const step = !view.find;
  view.find = text;
  save(step);
}

export function highlight(name) {
  view.me = name;
  localStorage.setItem("me", name);
  save(true);
}

// Return true when the caller should also show the grouped list.
export function groupBy(by, bands) {
  view.by = by;
  if (by && !view.find && !bands?.some(b => b.key === view.show)) return true;
  save(true);
  return false;
}

export function promotion(commit, step = false) {
  view.commit = commit;
  save(step);
}
