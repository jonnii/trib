// As much of node:test and node:assert/strict as the page's tests use. What is missing here
// fails in a test, so add it then.
const tests = [];
export default function test(title, body) { tests.push([title, body]); }

const show = v => typeof v === "string" ? JSON.stringify(v) : JSON.stringify(v, (_, x) => x === undefined ? "undefined" : x instanceof Set || x instanceof Map ? [...x] : x) ?? String(v);
const fail = (why, message) => { throw new Error(message ? `${message}: ${why}` : why); };

function same(a, b) {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || !a || !b || Object.getPrototypeOf(a) !== Object.getPrototypeOf(b)) return false;
  if (a instanceof Date) return a.getTime() === b.getTime();
  if (a instanceof Map || a instanceof Set) return same([...a], [...b]);
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && (!Array.isArray(a) || a.length === b.length) && keys.every(k => Object.hasOwn(b, k) && same(a[k], b[k]));
}

Object.assign(test, {
  ok: (v, message) => v || fail(`${show(v)} isn’t true`, message),
  equal: (got, want, message) => Object.is(got, want) || fail(`got ${show(got)}, want ${show(want)}`, message),
  deepEqual: (got, want, message) => same(got, want) || fail(`got ${show(got)}, want ${show(want)}`, message),
  match: (got, want, message) => want.test(got) || fail(`${show(got)} doesn’t match ${want}`, message),
});

// run returns what failed, and says so if there was nothing to run.
export async function run() {
  const faults = tests.length ? [] : ["It has no tests"];
  for (const [title, body] of tests) {
    try { await body(); } catch (e) { faults.push(`${title}: ${e.message}`); }
  }
  return faults;
}
