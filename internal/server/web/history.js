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

// runs lists each check with every time that landing ran it, the slowest check first. Usual is
// that of the last ten, and a run is odd if it took far longer.
export function runs(all, checks) {
  return checks.map(name => {
    const some = all.filter(l => l.ran?.[name]).map(l => ({ seconds: l.ran[name], time: l.time })).slice(-50), usual = median(some.map(r => r.seconds));
    return { name, usual: median(some.slice(-10).map(r => r.seconds)), slowest: Math.max(...some.map(r => r.seconds)), last: some.at(-1)?.seconds,
      runs: some.map((r, i) => ({ ...r, odd: some.length > 4 && r.seconds > 1.8 * usual, usual: median(some.slice(Math.max(0, i - 4), i + 5).map(r => r.seconds)) })) };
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
