// Keeps what someone looks at in the page's address, so that a reload, the back button
// and a link all bring it back. Only what people do changes it. News never does.

// show is what someone picked in the river, "promote" for what a promotion would change, or
// "events" if it is nothing. A promotion is about a stage and a commit. Open has the keys of
// what someone opened, by is what all work is grouped by, me is whose work stands out, and unfold those of the history that they unfolded.
export const view = { show: "", track: "", stage: "", commit: "", find: "", by: "", me: "", open: new Set(), unfold: new Set() };
const single = ["show", "track", "stage", "commit", "find", "by", "me"], several = ["open", "unfold"];

export function read() {
  const from = new URLSearchParams(location.search);
  for (const name of single) view[name] = from.get(name) ?? "";
  for (const name of several) view[name] = new Set(from.getAll(name));
  view.me ||= localStorage.getItem("me") ?? "";
  view.show ||= history.state?.show ?? "";
}

// save puts the view in the address. With step, the back button returns to the one before.
export function save(step = false) {
  const to = new URLSearchParams([...single.filter(name => view[name]).map(name => [name, view[name]]),
    ...several.flatMap(name => [...view[name]].map(key => [name, key]))]);
  if (String(to) === String(new URLSearchParams(location.search))) return;
  history[step ? "pushState" : "replaceState"](null, "", `?${to}`);
}

// start sets what the page opens on when the address doesn't say. The address stays as it
// is, because a bookmark of it should open on what matters then.
export function start(show) {
  view.show = show;
  history.replaceState({ show }, "");
}

// go shows another stretch. What was open in the list before it closes, but the branch and
// its stages share a list.
export function go(show, stage = "", commit = "") {
  const list = key => key === "main" || key === "quarantine" || /^(stage|commit) /.test(key) ? "main" : key;
  if (list(show) !== list(view.show)) {
    view.open = new Set(["asks", "times", "events", "key", "labels"].filter(key => view.open.has(key)));
    view.unfold.clear();
  }
  const step = show !== view.show || stage !== view.stage || view.find !== "";
  Object.assign(view, { show, stage, commit, find: "" });
  save(step);
}
