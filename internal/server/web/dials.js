// Says in words what the dials of status.json show: whether work goes through as it should.
import { age, clock } from "./words.js";

// took is as exact as somebody needs it: seconds only as long as they matter.
export function took(seconds) {
  const s = Math.round(seconds), rest = s % 60;
  if (s < 60) return `${s}s`;
  if (s < 600 && rest) return `${Math.floor(s / 60)}m ${rest}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  const minutes = Math.floor(s / 60) % 60;
  return s < 36000 && minutes ? `${Math.floor(s / 3600)}h ${minutes}m` : age(s);
}

// What each dial is called, what it says, and what is wrong if it is out of its range. The
// first of these that is says it for all.
const known = {
  landing: { name: "Waiting for a landing", short: "Waiting", about: "How long nothing has landed or was handed back while work is in line.", says: v => v ? took(v) : "nothing waits", brief: v => v ? took(v) : "none", wrong: "Nothing is landing" },
  ready: { name: "Newest version", short: "Version", about: "How long work has landed since a commit passed all that it needs before people can promote it.", says: v => v ? `${took(v)} behind` : "on time", brief: v => v ? took(v) : "on time", wrong: "No new version is ready", last: true },
  wait: { name: "Time to land", short: "To land", about: "From handing work over until it has landed, for half of the work of the last hour. If the work in line has waited longer than that, this counts instead.", says: took, wrong: "Work takes too long to land", because: "three times what the checks usually take" },
  first: { name: "Landed on the first try", short: "First try", about: "How many of the last ten runs in the last hour landed their work.", says: (v, of) => `${v} of ${of}`, wrong: "Many tries to land fail" },
  checks: { name: "Checks take", short: "Checks", about: "The slowest check of a run that landed work, for half of the runs of the last hour.", says: took, wrong: "Checks take longer than usual" },
};
const order = Object.keys(known);

// dialsOf returns what there is to draw: at is where the needle is and from and to where the
// normal range is, all from 0 to 1.
export function dialsOf(data) {
  const all = (data.dials ?? []).filter(d => known[d.name]).map(d => {
    const k = known[d.name], v = d.value, most = d.of ?? (d.limit ? 2.5 * d.limit : 0);
    const normal = !d.limit ? "" : d.of ? `${d.limit} of ${d.of} or more` : `up to ${took(d.limit)}`;
    return {
      key: d.name, name: k.name, short: k.short, about: k.about, value: v == null ? "nothing lately" : k.says(v, d.of), brief: v == null ? "–" : (k.brief ?? k.says)(v, d.of), none: v == null, off: Boolean(d.off), normal, because: !normal ? "" : d.set ? "as trib.yaml says" : k.because ?? "",
      at: v == null || !most ? null : Math.min(1, v / most), from: d.of ? d.limit / d.of : 0, to: !d.limit ? 0 : d.of ? 1 : 1 / 2.5,
      known: Boolean(d.off && d.why), causes: d.causes ?? [],
      why: d.off ? [`Normal is ${normal}.`, d.why ? `Likely why: ${d.why}` : ""].filter(Boolean).join(" ") : "",
      last: Boolean(k.last),
    };
  });
  return [...all.filter(d => !d.last), ...all.filter(d => d.last)];
}

// verdict sums them up in a title, and since when that is so if something is off. It is
// null if nothing was measured.
export function verdict(data) {
  const dials = (data.dials ?? []).filter(d => known[d.name]);
  if (!dials.length) return null;
  const off = dials.filter(d => d.off).sort((a, b) => order.indexOf(a.name) - order.indexOf(b.name))[0];
  return off ? { title: known[off.name].wrong, off: true, text: off.since ? `Since ${clock(off.since)}.` : "" } : { title: "Everything is running as it should", off: false, text: "" };
}
