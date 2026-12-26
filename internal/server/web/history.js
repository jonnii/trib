// Works out what the charts behind the dials show, from history.json.
const hour = 3600e3;

export function median(some) {
  const s = [...some].sort((a, b) => a - b), n = s.length / 2;
  return !s.length ? null : s.length % 2 ? s[Math.floor(n)] : (s[n - 1] + s[n]) / 2;
}

// round gives an axis a few lines at times that people know, in seconds, up to past the most.
export function ticks(most) {
  const step = [1, 5, 15, 30, 60, 120, 300, 600, 900, 1200, 1800, 3600, 7200, 10800, 21600, 43200, 86400].find(s => most / s <= 4) ?? 86400 * Math.ceil(most / 345600);
  return Array.from({ length: Math.max(1, Math.ceil(most / step)) }, (_, i) => step * (i + 1));
}

// dayStart is midnight where whoever looks is.
export const dayStart = time => new Date(time).setHours(0, 0, 0, 0);

// landings has a dot for each piece of work, and the usual time of every three hours that had
// some. The usual of a day is what half of its work took at most.
export function landings(all, now) {
  if (!all.length) return null;
  const dots = all.map(l => ({ at: +new Date(l.time), seconds: l.seconds, title: l.title })), from = dots[0].at, blocks = new Map(), days = new Map();
  const add = (to, key, l) => to.has(key) ? to.get(key).push(l.seconds) : to.set(key, [l.seconds]);
  for (const d of dots) {
    add(blocks, Math.floor(d.at / (3 * hour)), d);
    add(days, dayStart(d.at), d);
  }
  const usual = [...blocks].map(([b, some]) => ({ block: b, at: Math.min(now, Math.max(from, (b + .5) * 3 * hour)), seconds: median(some) }));
  const lines = [];
  for (const u of usual) lines.at(-1)?.at(-1).block === u.block - 1 ? lines.at(-1).push(u) : lines.push([u]);
  return { dots, from, to: now, lines, slowest: dots.reduce((a, b) => b.seconds > a.seconds ? b : a), days: [...days].map(([day, some]) => ({ day, usual: median(some), landed: some.length })) };
}

export const kinds = [["checks", "running checks"], ["again", "tried again after a failure"], ["queue", "waiting in line"], ["approval", "waiting for an approval"]];

// hours has what a landing's time went on, on average, for the last hours in which work landed.
export function hours(all, most = 10) {
  const by = new Map();
  for (const l of all.filter(l => l.phases)) {
    const at = new Date(l.time).setMinutes(0, 0, 0);
    by.has(at) ? by.get(at).push(l.phases) : by.set(at, [l.phases]);
  }
  const mean = some => Object.fromEntries(kinds.map(([k]) => [k, some.reduce((sum, p) => sum + p[k], 0) / some.length]));
  const last = [...by].slice(-most);
  if (!last.length) return null;
  const total = p => kinds.reduce((sum, [k]) => sum + p[k], 0), whole = mean(last.flatMap(([, some]) => some));
  return { hours: last.map(([at, some], i) => ({ at, ...mean(some), total: total(mean(some)), apart: i > 0 && at - last[i - 1][0] > hour })), whole: { ...whole, total: total(whole) } };
}

const lately = 10, shown = 50; // runs
const usualOf = some => median(some.map(r => r.seconds));

// moved compares the last ten runs of a check with those before. Times go up and down anyway, so
// it only counts as slower or faster if it is by a fifth, and if four in five times a run from now
// is on that side of one from before. It is null if there are too few to tell.
function moved(some) {
  const now = some.slice(-lately), before = some.slice(0, -lately);
  if (before.length < lately) return null;
  const is = usualOf(now), was = usualOf(before), by = is / was;
  const above = now.reduce((n, a) => n + before.filter(b => a.seconds > b.seconds).length + before.filter(b => a.seconds === b.seconds).length / 2, 0) / (now.length * before.length);
  const far = Math.abs(is - was) >= 2;
  return { was, by, way: far && by >= 1.2 && above >= .8 ? "slower" : far && by <= 1 / 1.2 && above <= .2 ? "faster" : "steady" };
}

// shared says whether the other checks moved the same way at the same time, at least half as
// much. Then it is the workers rather than the check. It is null if too few others ran.
function shared(own, { name, some }, all) {
  const from = +new Date(some[0].time), since = +new Date(some.at(-lately).time);
  const others = all.filter(o => o.name !== name).flatMap(o => {
    const now = o.some.filter(r => +new Date(r.time) >= since), before = o.some.filter(r => +new Date(r.time) >= from && +new Date(r.time) < since);
    return now.length < 5 || before.length < 5 ? [] : [Math.log(usualOf(now) / usualOf(before))];
  });
  return others.length < 3 ? null : median(others) / Math.log(own.by) >= .5;
}

// runs lists each check with every time that landing ran it, the slowest check first. Usual is
// that of the last ten, and a run is odd if it took far longer. The trend says whether it gets
// slower or faster.
export function runs(all, checks) {
  return timesOf(checks.map(name => ({ name, some: all.filter(l => l.ran?.[name]).map(l => ({ seconds: l.ran[name], time: l.time })) })));
}

// laterRuns does the same for the checks after landing. Stages can share a check, so a name says
// which stage it is of, unless it has that in it already.
export const laterRuns = later => timesOf(later.map(c => ({ name: laterName(c), some: c.runs })));
export const laterName = c => c.name.includes(c.stage) ? c.name : `${c.name} in ${c.stage}`;

function timesOf(each) {
  return each.map(({ name, some: ever }) => {
    const some = ever.slice(-shown), usual = usualOf(some), trend = moved(some);
    if (trend && trend.way !== "steady") trend.shared = shared(trend, { name, some }, each);
    return { name, trend, usual: usualOf(some.slice(-lately)), slowest: Math.max(...some.map(r => r.seconds)), last: some.at(-1)?.seconds,
      runs: some.map((r, i) => ({ ...r, odd: some.length > 4 && r.seconds > 1.8 * usual, usual: usualOf(some.slice(Math.max(0, i - 4), i + 5)) })) };
  }).filter(c => c.runs.length).sort((a, b) => b.usual - a.usual);
}

// saved compares what landing ran with what it didn't have to, because an agent had run it or
// none of its files had changed. A check that was skipped counts as long as it usually takes.
// A run that landed several pieces has its checks on one of them, so this goes by run.
export function saved(all, checks) {
  const by = new Map();
  for (const l of all.filter(l => l.run)) by.set(l.run, { ...by.get(l.run), ...l.ran });
  const landed = [...by.values()];
  const each = checks.map(name => {
    const first = landed.findIndex(r => r[name]), since = first < 0 ? [] : landed.slice(first); // it may be new
    const took = since.map(r => r[name]).filter(Boolean), usual = median(took) ?? 0;
    return { name, ran: took.reduce((a, b) => a + b, 0), kept: usual * (since.length - took.length) };
  }).filter(c => c.ran + c.kept >= 1).sort((a, b) => b.ran + b.kept - a.ran - a.kept);
  const sum = k => each.reduce((n, c) => n + c[k], 0);
  return { each, ran: sum("ran"), kept: sum("kept"), runs: landed.length, none: landed.filter(r => !checks.some(c => r[c])).length };
}

// unproven counts the work of each day that came without evidence, of all that changed something
// a check needs, and has that work, newest first. It is null if there was none to count.
export function unproven(all) {
  const days = new Map();
  for (const l of all.filter(l => l.evidence)) {
    const day = dayStart(l.time), d = days.get(day) ?? { day, without: 0, of: 0 };
    days.set(day, { day, without: d.without + (l.evidence === "none"), of: d.of + 1 });
  }
  return days.size ? { days: [...days.values()], work: all.filter(l => l.evidence === "none").toReversed() } : null;
}
