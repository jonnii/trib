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

// What each dial is called, what it says, and how things are if it is out of its range. The
// first of these that is says it for all, unless another is off by far. If trib itself can't go on, wrong says that.
const known = {
  landing: { name: "Since queue moved", short: "Quiet", about: "How long work has been waiting without anything landing or being handed back.", says: v => v ? took(v) : "nothing waits", brief: v => v ? took(v) : "none", late: v => `Nothing has landed for ${took(v)}`, wrong: "Nothing is landing" },
  ready: { name: "Newest version", short: "Version", about: "How long work has landed since a commit passed all that it needs before people can promote it.", says: v => v ? `${took(v)} behind` : "on time", brief: v => v ? took(v) : "on time", late: v => `The newest version is ${took(v)} behind`, last: true },
  wait: { name: "Time to land", short: "To land", about: "Median time from handoff to landing in the last hour, or the median wait of work still in line if that’s longer.", says: took, late: () => "Work takes longer than usual to land", because: "three times what the checks usually take" },
  first: { name: "Runs that landed", short: "Landed", about: "How many of the last ten runs in the last hour landed their work.", says: (v, of) => `${v} of ${of}`, late: () => "Many tries to land fail" },
  checks: { name: "Check duration", short: "Checks", about: "The slowest check of a run that landed work, for half of the runs of the last hour.", says: took, late: () => "Checks take longer than usual" },
};
const order = Object.keys(known);

// With these causes work can't go on until somebody does something. The others end by themselves.
const broken = new Set(["watcher", "retrying", "stopped", "workers"]);
const isBroken = d => (d.causes ?? []).some(c => broken.has(c.kind));
const twice = d => d.of ? 2 * d.value < d.limit : d.value >= 2 * d.limit;
// levelOf says how much a dial is off: late, or bad if that is by far or something is broken.
const levelOf = d => !d.off ? "" : isBroken(d) || twice(d) ? "bad" : "late";

// dialsOf returns what there is to draw: at is where the needle is and from and to where the
// normal range is, all from 0 to 1.
export function dialsOf(data) {
  const paused = d => d.name === "landing" && !d.value && data.queue?.pause?.landing; // work may wait, but not for trib
  const all = (data.dials ?? []).filter(d => known[d.name]).map(d => {
    const k = known[d.name], v = d.value, most = d.of ?? (d.limit ? 2.5 * d.limit : 0);
    const normal = !d.limit ? "" : d.of ? `${d.limit} of ${d.of} or more` : `up to ${took(d.limit)}`;
    return {
      key: d.name, name: k.name, short: k.short, about: k.about, value: v == null ? "nothing lately" : paused(d) ? "paused" : k.says(v, d.of), brief: v == null ? "–" : paused(d) ? "paused" : (k.brief ?? k.says)(v, d.of), none: v == null, off: Boolean(d.off), level: levelOf(d), normal, because: !normal ? "" : d.set ? "as trib.yaml says" : k.because ?? "",
      at: v == null || !most ? null : Math.min(1, v / most), from: d.of ? d.limit / d.of : 0, to: !d.limit ? 0 : d.of ? 1 : 1 / 2.5,
      known: Boolean(d.off && d.why), causes: d.causes ?? [],
      why: d.off ? [`Normal is ${normal}.`, d.why ? `Likely why: ${d.why}` : ""].filter(Boolean).join(" ") : "",
      last: Boolean(k.last),
    };
  });
  return [...all.filter(d => !d.last), ...all.filter(d => d.last)];
}

// verdict sums them up in a title, and if something is off since when, why and what to do. It is
// bad if work can't go on, and not just because it is slow. It is null if nothing was measured.
export function verdict(data) {
  const dials = (data.dials ?? []).filter(d => known[d.name]);
  if (!dials.length) return null;
  const off = dials.filter(d => d.off)
    .sort((a, b) => (levelOf(b) === "bad") - (levelOf(a) === "bad") || order.indexOf(a.name) - order.indexOf(b.name))[0];
  if (!off) return { title: "Everything is running as it should", off: "", bad: false, text: "", next: "" };
  const bad = isBroken(off), k = known[off.name], cause = off.causes?.[0];
  return { title: bad && k.wrong ? k.wrong : k.late(off.value), off: off.name, bad,
    text: [off.since ? `Since ${clock(off.since)}.` : "", cause?.what ?? off.why ?? ""].filter(Boolean).join(" "), next: cause?.do ?? "" };
}
