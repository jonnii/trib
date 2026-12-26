// Turns what someone looks at into the page's address and back. The path says what that is,
// such as promote/production/74d9a485df14 or landing. The rest is in the query: a search, how
// work is grouped, whose stands out, and what is open.

// root is where the page is. The path of the address is below it, so nothing can be asked for
// relative to that. trib serve puts the version in front of the page's files, see files.go.
export const root = new URL(import.meta.url.replace(/(\/v\/[0-9a-f]+)?\/[^/]*$/, "/"));
export const below = path => new URL(path, root);

// What `show` in the view is, and its path. trib serve has the paths too, in address.go.
const places = {
  main: "history", events: "events", needs: "needs", groups: "groups", away: "away", environments: "environments", workers: "workers", tests: "tests", quarantine: "quarantine",
  drafts: "in-progress", back: "handed-back", review: "to-approve", line: "queued", aside: "set-aside",
  ahead: "checking-ahead", recovery: "finding-the-cause", checking: "landing",
};
// The same for one thing of many, whose name follows.
const kinds = { stage: "stages", commit: "commits", run: "runs", dial: "dials", worker: "workers", output: "output", releases: "releases" };
const reversed = of => Object.fromEntries(Object.entries(of).map(([key, path]) => [path, key]));
const placeAt = reversed(places), kindAt = reversed(kinds);

// How much of a hash is in an address.
const enough = 12;
const hash = commit => /^[0-9a-f]{40,}$/.test(commit) ? commit.slice(0, enough) : commit;

// Slashes stay as they are, because they are allowed in both and easier to read.
const readable = text => text.replaceAll("%2F", "/");

function pathOf({ show, stage, commit }) {
  if (show === "promote") return ["promote", stage, hash(commit)].filter(Boolean).join("/");
  if (places[show]) return places[show];
  const [, kind, name] = show.match(/^(\S+) (.+)$/s) ?? [];
  return kinds[kind] ? `${kinds[kind]}/${readable(encodeURIComponent(kind === "commit" ? hash(name) : name))}` : "";
}

const single = ["track", "find", "by", "me"];

// How the page is laid out isn't what someone looks at, so it isn't in the address.
export const layout = ["asks", "times", "events", "key", "labels"];

// A landing run is open where its address leads.
const implied = show => show.startsWith("run ") ? `event ${show}` : "";

export function openRun(view) {
  const key = implied(view.show);
  if (key) view.open.add(key).add("events");
}

// write returns the address of a view, below the root.
export function write(view) {
  const query = new URLSearchParams(single.filter(name => view[name]).map(name => [name, view[name]]));
  for (const key of view.open) {
    if (key.startsWith("piece ")) query.append("work", key.slice(6));
    else if (!layout.includes(key) && key !== implied(view.show)) query.append("open", key);
  }
  for (const key of view.unfold) query.append("unfold", key);
  const path = pathOf(view);
  return query.size ? `${path}?${readable(String(query))}` : path;
}

// parse returns the view that an address is of. Show is empty if it doesn't say.
export function parse(url) {
  const [first, ...rest] = url.pathname.slice(root.pathname.length).split("/").map(decodeURIComponent), query = url.searchParams;
  const view = { show: "", stage: "", commit: "", unfold: new Set(query.getAll("unfold")),
    open: new Set([...query.getAll("work").map(name => `piece ${name}`), ...query.getAll("open")]) };
  for (const name of single) view[name] = query.get(name) ?? "";
  const name = rest.join("/");
  if (first === "promote" && name) [view.show, view.stage, view.commit] = ["promote", rest[0], rest[1] ?? ""];
  else if (Object.hasOwn(kindAt, first) && name) view.show = `${kindAt[first]} ${name}`; // workers is also a place
  else if (Object.hasOwn(placeAt, first)) view.show = placeAt[first];
  openRun(view);
  return view;
}
