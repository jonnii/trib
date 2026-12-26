// Made-up reports for components.js, in the shape of what trib serve sends. The project is a
// shop. Times count back from now, so that nothing here gets old.
export const ago = seconds => new Date(Date.now() - seconds * 1000).toISOString();
const minutes = n => ago(n * 60);

let made = 0;
const sha = () => (++made).toString(16).padStart(4, "0").repeat(10);

const titles = ["Show delivery dates in the basket", "Cache the price list", "Say which card was declined", "Sort search results by price",
  "Load product photos later", "Keep the basket for a week", "Send receipts as plain text too", "Check addresses before paying", "Round totals the same way everywhere",
  "Remove the old checkout", "Let people change their email", "Count views of each product", "Describe the orders API", "Move prices to their own table"];
const people = ["ann", "sam", "kim", "lee"];
const checks = ["format", "vet", "test"];
const all = (names, state = "passed", more) => names.map(name => ({ name, state, ...more }));

// snapshot is a quiet moment: everything passed, and production is a few commits behind.
export function snapshot(change = () => {}) {
  made = 0;
  const commits = titles.map((title, i) => ({ sha: sha(), title, author: people[i % 4], time: minutes(9 + i * 26), waited: 150 + 40 * i, together: 1 }));
  const at = i => commits[i].sha;
  const took = (i, by, of) => ({ commit: at(i), by, time: commits[i].time, checks: Object.entries(of).map(([name, seconds]) => ({ name, state: "passed", seconds })) });
  const stage = (name, i, names, timings) => ({ name, state: "passed", behind: i, tagged: at(i), target: at(i), checks: all(names), timings, searches: [], outages: [] });
  const environment = (i, more) => ({ running: at(i), behind: i, ready: "", newer: 0,
    promotions: [{ commit: at(i), state: "done", by: "ann on the page", time: minutes(190), accepted: minutes(189), started: true, ended: minutes(187) }], ...more });
  const fast = stage("fast", 0, checks, [0, 1, 2].map(i => took(i, "land", { test: 101 + 9 * i, vet: 12, format: 1.2 })));
  const soak = stage("soak", 0, ["soak"], [0, 2, 5].map(i => took(i, "run", { soak: 220 - 15 * i })));
  const staging = { ...stage("staging", 0, ["opens"], []), environment: environment(0, { after: "soak" }) };
  const production = { ...stage("production", 5, ["opens"], []), environment: environment(5, { after: "staging", deploys: true, ready: at(0), newer: 5 }) };
  const data = { repo: "shop", branch: "origin/main", page: "", promotes: true, mutes: true, test_book: "b1", dials: dials(), commits, stages: [fast, soak, staging, production],
    queue: { worker: { state: "online", checks: [] }, branches: [], requests: [], landed: [], together: 64, forge: { from: "forge" } } };
  change(data, { fast, soak, staging, production, at, queue: data.queue });
  return data;
}

// answered is what the preview of a hotfix has if the project asks its maker something.
export function answered(fix) {
  const answers = [{ question: "What did people see?", answer: "Nobody could log in after 14:10." }, { question: "How did you try it?", answer: "Logged in on a copy of production, twice." }];
  return { look: ["This is a hotfix, so it hasn’t been through staging.", ...answers.map(a => `${a.question} Answer by Claude for Kim, for ${fix.sha.slice(0, 8)}: ${a.answer}`)],
    to: { ...fix, time: minutes(4) }, files: 1, added: 4, cut: 1, proof: [{ name: "test", by: "land" }],
    changes: [{ ...fix, time: minutes(4), made: ["Claude", "Kim"], files: ["login/session.go"], added: 4, cut: 1, proof: [{ name: "test", by: "land" }] }],
    hotfixes: [{ ...fix, attested: { person: "Kim", agent: { name: "Claude" }, answers } }] };
}

// dials are the measures that trib takes, all in their normal range except for what changes.
export const dials = (change = {}) => Object.entries({ landing: { value: 194, limit: 900 }, wait: { value: 287, limit: 684 }, checks: { value: 206, limit: 342 }, first: { value: 9, of: 10, limit: 7 }, ready: { value: 0, limit: 1800 } })
  .map(([name, d]) => ({ name, ...d, ...change[name] }));

// landedBefore is what history.json has: two days of landings, busier in the evening, with a slow spell.
export function landedBefore() {
  const landings = [], ran = { format: 1.2, vet: 12, test: 104 };
  for (let i = 0; i < 70; i++) {
    const ago = 2 + (i % 35) * 9 + (i > 34 ? 1500 : 0), slow = i % 35 > 24 ? 700 : 0, wave = (i * 7) % 11, checks = 70 + wave * 9, again = i % 9 === 4 ? 140 : 0, line = 40 + wave * 14 + slow * (wave / 6);
    landings.push({ commit: String(i).padStart(40, "0"), title: titles[i % titles.length], author: ["ann", "sam", "kim"][i % 3], time: minutes(ago), evidence: i % 10 === 9 ? undefined : i % (i > 34 ? 3 : 9) === 1 ? "none" : "some", seconds: checks + again + line, run: `run${i}`, phases: { approval: 0, queue: line, again, checks },
      ran: i % 4 === 3 ? undefined : Object.fromEntries(Object.entries(ran).slice(i % 5 === 2 ? 2 : 0).map(([name, s]) => [name, s * (.8 + wave / 20) * (i === 12 ? 2.6 : 1) * (name === "test" && i < 14 ? 1.6 : 1)])) });
  }
  // Soak gets faster, and production hasn’t been checked lately.
  const passed = (n, seconds) => Array.from({ length: n }, (_, i) => ({ commit: String(i).padStart(40, "0"), time: minutes((n - i) * 24), seconds: seconds(i) }));
  const later = [{ stage: "soak", name: "soak", runs: passed(40, i => (i < 30 ? 134 : 81) + (i * 7) % 11 + (i === 17 ? 240 : 0)) }, { stage: "staging", name: "opens", runs: passed(28, i => 1.4 + (i * 7) % 11 / 10) }, { stage: "production", name: "opens", runs: [] }];
  return { landings: landings.reverse(), checks, later, failed: [
    { run: "r3", time: minutes(14), title: "Cache the price list", among: 3, checks: ["test"] }, { run: "r2", time: minutes(70), title: "Say which card was declined", among: 1, checks: ["vet", "test"] }] };
}

// missed is what away.json has for somebody who left three hours ago. A quiet one has only landings.
export function missed(quiet) {
  const agents = ["claude-code", "codex", "claude-code"], landed = snapshot().commits.flatMap((c, i) => [0, 1].map(n => ({ commit: n ? sha() : c.sha, title: n ? `Test: ${c.title}` : c.title, author: c.author, person: c.author, time: minutes(9 + i * 12 + n),
    ...i % 4 === 3 ? {} : { agents: [{ name: agents[i % 3], session: `s${i % 11}` }] } })));
  const fixed = (title, by, back, landed, more) => ({ title, by, times: 1, conflict: true, back: minutes(back), landed: minutes(landed), ...more });
  return { from: minutes(180), to: ago(0), landed, paused: quiet ? [] : [{ from: minutes(121), to: minutes(93) }], hotfixes: quiet ? [] : [{ title: "Stop login from looping", stage: "production", time: minutes(101) }],
    fixed: quiet ? [] : [fixed("Sort search results by price", "Claude for Kim", 60, 21, { times: 2 }), fixed("Keep the basket for a week", "sam", 84, 45), fixed("Load product photos later", "Codex for Ann", 140, 88, { times: 3, conflict: false })] };
}

const checking = (stage, sha, ...running) => Object.assign(stage, { state: "checking", target: sha, checks: running });
const running = (name, seconds) => ({ name, state: "running", started: ago(seconds), tape: name });
const failing = (stage, sha, name) => Object.assign(stage, { state: "failed", target: sha, checks: stage.checks.map(c => ({ ...c, state: c.name === name ? "failed" : "passed" })) });
const back = (stage, i, sha) => Object.assign(stage, { behind: i, tagged: sha });

// Work on its way. A branch wasn't handed over, and a request was.
export const branch = (name, title, author, more) => ({ name, sha: sha(), title, author, time: minutes(6), state: "active", commits: 2, lines: 80, folders: ["checkout"], ...more });
export const request = (name, title, author, state, more) => ({ branch: name, sha: sha(), title, author, time: minutes(6), since: ago(45), state, lines: 80, folders: ["checkout"], ...more });
const pull = (number, title, state, ...by) => ({ number, title, url: `https://forge.example/shop/pull/${number}`, state, by, into: "main" });

const drafts = () => [
  branch("search/typos", "Find products despite typos", "ann", { commits: 3, lines: 420, passed: ["format", "vet"], started: minutes(50) }),
  branch("mail/template", "Use one template for all emails", "sam", { lines: 12 }),
  branch("pay/wallet", "Pay with a phone", "kim", { commits: 0, lines: 0, started: minutes(3) }),
  branch("old/theme", "Try a darker theme", "lee", { state: "dormant", time: minutes(3000) })];
const stack = () => [
  request("search/index", "Index products by name", "ann", "waiting", { pull: pull(31, "Index products by name", "approved", "jo") }),
  request("search/box", "Add a search box to the header", "ann", "held", { on: "search/index", why: "pull request #32 waits for an approval", pull: pull(32, "Add a search box to the header", "review"), since: minutes(40) }),
  request("search/filters", "Filter results by size and color", "ann", "held", { on: "search/box", why: "pull request #33 waits for an approval", pull: pull(33, "Filter results by size and color", "review"), since: minutes(38) })];
const failed = more => request("stock/api", "Read stock from the new API", "lee", "returned", { why: "test failed", checks: ["test"], output: "--- FAIL: TestStock (0.31s)\n    stock_test.go:42: got 3, want 4", since: minutes(12), ...more });
const conflict = more => request("cart/rows", "Draw the basket as a table", "sam", "returned", { why: "conflicts with main at 0001ab12 in checkout/basket.go", since: minutes(260), ...more });
export const toReview = () => [branch("pay/errors", "Explain declined cards", "lee", { time: minutes(130), pull: pull(27, "Explain declined cards", "changed", "jo") }),
  branch("docs/api", "Describe the stock API", "kim", { time: minutes(20), pull: pull(35, "Describe the stock API", "review") })];
const first = { by: "Jonathan", why: "customers can’t pay", time: minutes(2) };

const session = (person, n) => ({ name: n ? "claude-code" : "codex", session: `01a2b3c4-${person}-00${n}f7e` });

// busy is an ordinary moment with work in every stretch of the river.
export const busy = change => snapshot((d, o) => {
  const { soak, production, queue: q, at } = o;
  back(soak, 3, at(3));
  checking(soak, at(0), running("soak", 74));
  Object.assign(production.environment, { ready: "", newer: 0 });
  q.branches = [...drafts(), branch("search/recent", "Remember recent searches", "ann", { on: "search/filters" }),
    branch("fix/login", "Let people log in again", "kim", { hotfix: "production", commits: 1, lines: 20 })];
  q.requests = [request("cart/total", "Round totals in the cart", "sam", "checking"), request("fix/double", "Don’t charge twice", "kim", "waiting", { first, passed: checks, lines: 14 }),
    ...stack(), request("mail/queue", "Send mail from a queue", "kim", "waiting", { lines: 900, passed: ["format"] }), failed(), conflict()];
  q.worker.checks = [...all(["format", "vet"]), running("test", 40)];
  q.worker.pool = pool();
  // Most of it is by agents, and some of them did several things.
  [...q.requests, ...q.branches, ...d.commits].forEach((w, i) => { if (i % 5 !== 3) w.agents = [session(w.author, i % 3)]; });
  [...q.requests, ...q.branches].forEach((w, i) => { w.folders = [["checkout"], ["search"], ["checkout", "mail"], ["stock"]][i % 4]; });
  change?.(d, o);
});

// sessionsAt is work of n sessions, of which plan puts some at each place in the river.
const verbs = ["Add", "Fix", "Speed up", "Test", "Rename", "Simplify", "Log", "Document"], things = ["the basket total", "search filters", "card errors", "the price list", "stock imports", "mail retries", "the login page", "address lookup", "refunds", "invoice exports", "gift cards", "the order history", "delivery slots"];
const sessionsAt = (n, plan) => busy((d, { queue: q }) => {
  let made = 0;
  const names = [...people, "jo", "max"].slice(0, n < 10 ? 2 : 6);
  Object.assign(q, { branches: [], requests: [] });
  d.batchChecks = {};
  const batch = (key, passed) => { d.batchChecks[key] = checks.map((name, i) => i < passed ? { name, state: "passed" } : running(name, 40)); };
  const put = (state, i, more = {}) => {
    const k = made++, title = `${verbs[(k * 5 + i) % 8]} ${things[(k * 3 + i) % 13]}`, name = `${state}/${k}`, author = names[(i * 7 + (i >> 3)) % names.length];
    const o = { agents: [{ name: "claude-code", session: `01a2b3c4-${String(i).padStart(3, "0")}f7e` }], lines: [20, 80, 160, 900, 30][k % 5], folders: [things[i % 13].split(" ").at(-1)], ...more };
    if (state === "draft") q.branches.push(branch(name, title, author, o));
    else if (state === "review") q.branches.push(branch(name, title, author, { ...o, pull: pull(100 + k, title, "review") }));
    else q.requests.push(request(name, title, author, state, { ...state === "waiting" ? { passed: k % 3 ? checks : ["format"] } : state === "returned" ? { why: "test failed", checks: ["test"], since: minutes(3 + k) } : {}, ...o }));
    return name;
  };
  plan(put, batch);
  q.worker.pool = pool(crew(n < 10 ? 2 : 12));
});

const fewSessions = () => sessionsAt(4, (put, batch) => {
  const low = put("checking", 1, { since: ago(70) });
  put("draft", 0, { on: low });
  batch("r1", 2);
  batch("r2", 1);
  put("checking", 2, { run: "r1", among: 1, since: ago(300) });
  put("waiting", 3, { on: put("checking", 3, { run: "r2", among: 1, since: ago(200) }) });
});

// Four of them do a lot, and the others have a piece or two each.
const manySessions = () => sessionsAt(100, (put, batch) => {
  const large = [5, 23, 41, 77], seen = new Set();
  const each = (state, all, more) => all.forEach((i, k) => { seen.add(i); put(state, i, more?.(k)); });
  each("draft", [...Array.from({ length: 48 }, (_, i) => i * 2), ...large, 23, 77]);
  each("returned", [5, 12, 30, 58, 41]);
  each("review", [66, 77, 9]);
  each("waiting", [...Array.from({ length: 26 }, (_, i) => i * 2 + 1), 5, 41, 77]);
  for (const [k, run] of ["r1", "r2", "r3"].entries()) {
    batch(run, 2 - k);
    each("checking", Array.from({ length: 8 }, (_, i) => i === 3 ? large[k] : 53 + (k * 8 + i) * 2 % 47), () => ({ run, among: 8, since: ago(280 - 90 * k) }));
  }
  each("checking", Array.from({ length: 9 }, (_, i) => i === 4 ? 23 : 60 + i * 3), () => ({ since: ago(95) }));
  each("draft", Array.from({ length: 100 }, (_, i) => i).filter(i => !seen.has(i)));
});

const job = (check, kind, commit, seconds, more) => ({ check, kind, commit, since: ago(seconds), ...more });
export const pool = more => ({ wanted: 2, waiting: { fast: 1 }, next: [job("vet", "fast", "f".repeat(40), 12)], workers: [
  { name: "worker-7f9c", most: 3, take: { fast: 2, other: 1 }, jobs: [job("test", "fast", "e".repeat(40), 40, { tape: "test" }), job("test", "fast", "f".repeat(40), 31)] },
  { name: "worker-b21d", most: 3, take: { fast: 2, other: 1 }, jobs: [job("soak", "soak", "0001".repeat(10), 74)] }], ...more });

// crew is this many workers, of which every fifth has nothing to do, and one check seems stuck.
export const crew = n => ({ wanted: n, workers: Array.from({ length: n }, (_, i) => {
  const jobs = [["test", 400], ["lint", 7], ["vet", 3], ["test", 50], ["test", 22]].map(([check, seconds], k) => job(check, "fast", "f".repeat(40), i ? seconds % 60 + k : seconds));
  return { name: `worker-${(0x7f9c + i * 4099).toString(16)}`, most: 4 - i % 2, take: { fast: 3, other: 1 }, jobs: i % 5 === 4 ? [] : [jobs[i % 5], ...i % 3 ? [jobs[(i + 2) % 5]] : []],
    done: [["vet", 11, "passed"], ["test", 131, "failed"], ["test", 104, "passed"]].map(([check, seconds, state], k) => ({ ...job(check, "fast", "f".repeat(40), 500 + 200 * k), seconds, state })) };
}) });

export const pooled = more => snapshot((d, { queue }) => { queue.worker.pool = pool(more); });

const fix = (d, stage, fixes, more) => {
  const e = stage.environment, commits = ["a", "b"].map(c => c.repeat(40)), live = fixes.findIndex(f => f.live);
  Object.assign(e, { ready: "", newer: 0, running: live < 0 ? e.running : commits[live] });
  e.hotfix = { branch: `trib/hotfix/${stage.name}`, tip: fixes.length ? commits[0] : e.running, base: d.commits[stage.behind].sha, requests: [], ...more,
    fixes: fixes.map((f, i) => ({ sha: commits[i], title: ["Stop login from looping", "Refuse an empty password"][i], author: "kim", ...f })) };
};

// What trib finds behind a dial, in its own words.
const crowded = [
  { kind: "busy", what: "5 runs are being checked side by side, but the 2 workers have room only for 4 checks at once. So 13 checks wait.",
    do: "If nothing more is handed over, these are through in about 6m. If this happens often during failure isolation, lower -split-concurrency or add a worker.", show: "checking" },
  { kind: "turn", what: "2 pieces of work have passed their checks and wait for the run that is landing now, which has taken 1m 46s so far. Only one lands at a time.",
    do: "The next batch can use these results if the current batch lands as expected.", show: "checking" }];
const retried = { kind: "retrying", what: "trib keeps trying the same work and stops each time, 28 times so far. It says “context canceled”.",
  do: "Look for that message in the log of trib watch. If it isn’t about the work, starting trib watch again can help.", show: "checking" };
const triedAgain = { kind: "failing", what: "10 of the last 10 runs failed, so their work was tried again. test failed in 10 of them.",
  do: "Look at what test printed. If it says the same for different work, the cause is on the branch or on the workers.", show: "run 7c1" };
const soaking = { kind: "stage", what: "soak failed 3 times.", do: "Look at what it printed, below. Mend that on the branch, or take out the change that broke it.", show: "stage soak" };

// Each of these is one state of the whole project, by what is going on.
export const states = {
  environments: () => snapshot((d, { fast, soak, staging, production, at }) => {
    const dev = { ...staging, name: "dev", environment: { ...staging.environment, promotions: [] } };
    const qa = { ...staging, name: "qa", checks: all(["integration"]), environment: { running: at(1), behind: 1, after: "dev", deploys: true, ready: at(0), newer: 1 } };
    checking(back(qa, 2, at(2)), at(1), running("integration", 36));
    const uat = { ...staging, name: "uat", checks: all(["checkout"]), target: at(2), environment: { running: at(2), behind: 2, after: "qa", deploys: true } };
    const performance = { ...soak, name: "performance", checks: all(["backtest", "compare"]), target: at(2), timings: [] };
    Object.assign(production.environment, { after: "performance", ready: at(2), newer: 3 });
    d.stages = [fast, soak, dev, qa, back(uat, 2, at(2)), back(performance, 2, at(2)), production];
  }),
  drift: () => snapshot((d, { production, staging, at }) => {
    Object.assign(staging, { state: "stuck", checks: [], error: "The version endpoint didn’t answer." });
    Object.assign(staging.environment, { running: at(3), behind: 3, ready: at(0), newer: 3, promotions: [] });
    production.environment.strays = [{ service: "checkout", commit: at(1), wants: at(5), since: minutes(2) }];
  }),
  healthy: () => snapshot(),
  current: () => snapshot((d, { fast, production, at }) => {
    Object.assign(production, { state: "waiting", waiting: "the new version hasn’t landed work yet", target: at(0), checks: [] });
    Object.assign(production.environment, { running: at(0), behind: 0, ready: "", newer: 0 });
    Object.assign(production.environment.promotions[0], { commit: at(0), time: minutes(5), accepted: minutes(4), ended: minutes(2) });
    fast.flaky = ["test", "test-3", "page", "vet", "lint"].flatMap((check, i) =>
      Array.from({ length: 8 - i }, (_, j) => ({ check, by: "land", branch: "cart/total", commit: at(j), time: minutes(70 + j * 200), failed: 1 })));
  }),
  busy: () => busy(),
  fewSessions, manySessions,
  fourWorkers: () => busy((d, { queue }) => { queue.worker.pool = pool(crew(4)); }),
  manyWorkers: () => busy((d, { queue }) => { queue.worker.pool = pool(crew(16)); }),
  hugeCrew: () => busy((d, { queue }) => { queue.worker.pool = pool(crew(80)); }),
  batches: () => snapshot((d, { queue: q }) => {
    q.requests = [
      request("cart/total", "Round totals in the cart", "sam", "checking", { run: "land", since: minutes(12) }),
      request("mail/queue", "Send receipts from a queue", "kim", "checking", { run: "mail", among: 1, ahead: 1, on: "cart/total", since: ago(16) }),
      request("mail/plain", "Send plain text receipts", "kim", "waiting", { on: "mail/queue" })];
    q.worker.checks = [...all(["format", "vet"]), running("test", 60)];
    q.worker.pool = pool();
    d.batchChecks = { mail: [running("format", 6)] };
  }),
  recovery: () => snapshot((d, { queue: q }) => {
    q.requests = [
      request("cart/total", "Round totals in the cart", "sam", "checking", { run: "land", since: minutes(2) }),
      request("stock/api", "Read stock from the new API", "lee", "checking", { run: "stock", among: 2, since: minutes(4) }),
      request("search/index", "Index products by name", "ann", "checking", { run: "search", among: 1, since: minutes(3) }),
      request("stock/count", "Count items in the basket", "lee", "checking", { run: "stock", among: 2, since: minutes(4) })];
    q.worker.checks = [...all(["format", "vet"]), running("test", 60)];
    q.worker.pool = pool();
    d.batchChecks = { stock: [running("test", 30)], search: all(["test"]) };
  }),
  slow: () => busy(d => { d.dials = dials({ wait: { value: 1053, off: true, since: minutes(42), why: crowded[0].what, causes: crowded }, checks: { value: 206, limit: 342, causes: [crowded[0]] } }); }),
  outage: () => busy(d => {
    d.dials = dials({ landing: { value: 187200, off: true, since: minutes(3120), why: retried.what, causes: [retried] },
      wait: { value: 187500, off: true, since: minutes(3110) }, checks: { value: undefined }, first: { value: 0, off: true, since: minutes(3119), why: triedAgain.what, causes: [triedAgain] },
      ready: { value: 2460, off: true, since: minutes(41), why: soaking.what, causes: [soaking] } });
  }),
  idle: () => snapshot(d => { d.dials = dials({ landing: { value: 0 }, wait: { value: undefined }, checks: { value: undefined }, first: { value: undefined, of: undefined, limit: undefined } }); }),
  young: () => snapshot(d => { d.dials = [{ name: "landing", value: 40, limit: 900 }, { name: "wait", value: 95 }, { name: "checks", value: 61 }, { name: "first" }]; }),
  one: () => snapshot((d, { queue }) => { queue.requests = [request("cart/total", "Round totals in the cart", "sam", "waiting")]; }),
  silent: () => busy((d, { queue }) => { queue.worker = { state: "quiet", updated: minutes(7) }; }),
  unanswered: () => busy((d, { queue }) => { queue.requests[5] = request("mail/queue", "Send mail from a queue", "kim", "held", { tries: 3, since: minutes(4), why: "trib couldn’t tell whether this can land in 3 tries on 0001ab12, so other work goes first: test: no space left on device" }); }),
  waiting: () => snapshot((d, { fast, soak, at, queue }) => {
    back(fast, 2, at(2));
    checking(fast, at(0), ...all(["format", "vet"]), running("test", 40));
    back(soak, 4, at(4));
    Object.assign(soak, { state: "checking", target: at(2), checks: all(["soak"], "waiting") });
    queue.requests = [request("cart/total", "Round totals in the cart", "sam", "checking"), request("mail/queue", "Send mail from a queue", "kim", "waiting")];
  }),
  broken: () => snapshot((d, { fast, soak, staging, production, at }) => {
    for (const stage of [fast, soak, staging]) back(stage, 3, at(3));
    Object.assign(staging.environment, { running: at(3), behind: 3 });
    Object.assign(production.environment, { ready: at(3), newer: 2 });
    failing(fast, at(0), "test");
    fast.outages = [{ commit: at(0), checks: ["test"], began: minutes(5) }];
    fast.searches = [{ check: "test", among: 3 }];
  }),
  found: () => snapshot((d, { fast, at }) => {
    back(fast, 3, at(3));
    failing(fast, at(0), "test");
    fast.outages = [{ commit: at(0), checks: ["test"], began: minutes(9) }];
    fast.searches = [{ check: "test", among: 3, culprit: at(1), answer: `${at(1).slice(0, 8)} broke it` }];
  }),
  repaired: () => snapshot((d, { fast, at }) => {
    fast.outages = [{ commit: at(2), culprit: at(3), checks: ["test"], began: minutes(40), ended: minutes(20), fixed: at(1), why: "the cache kept old prices" }];
  }),
  quarantine: () => snapshot((d, { fast, at, queue }) => {
    d.commits[0].quarantined = [at(1), at(2), at(3)];
    fast.outages = [{ commit: at(1), checks: ["test"], began: minutes(14), ended: minutes(9), quarantine: at(0), among: 3 }];
    queue.quarantine = { commit: at(0), suspects: [at(1), at(2), at(3)], out: [] };
  }),
  stopped: () => snapshot((d, { at, queue }) => { queue.stopped = { checks: ["test"], commit: at(0), since: minutes(7) }; }),
  paused: () => {
    const d = busy();
    d.queue.pause = { landing: { by: "Ann", why: "moving the database", time: minutes(12) } };
    d.dials = d.dials?.map(m => m.name === "landing" ? { ...m, value: 0, off: false, causes: undefined } : m);
    return d;
  },
  pausedNew: () => snapshot((d, { queue }) => { queue.pause = { new: { by: "Ann", why: "last changes before the release", time: minutes(12) } }; }),
  pausedAll: () => snapshot((d, { queue }) => { queue.pause = { landing: { by: "Ann", why: "moving the database", time: minutes(12) }, new: { by: "Bob", time: minutes(3) } }; }),
  unverified: () => snapshot((d, { fast }) => Object.assign(fast, { state: "waiting", tagged: "", target: "", checks: all(checks, "waiting") })),
  stageFailed: () => snapshot((d, { soak, at }) => {
    back(soak, 4, at(4));
    failing(soak, at(0), "soak");
    soak.outages = [{ commit: at(0), checks: ["soak"], began: minutes(5) }];
    soak.searches = [{ check: "soak", among: 4 }];
  }),
  hotfix: () => snapshot((d, { production }) => fix(d, production, [{ live: true }], { merge: { state: "checking" } })),
  hotfixReady: () => snapshot((d, { production, at }) => {
    fix(d, production, [{ live: false, skipped: ["soak"], checks: [running("soak", 30)] }], { merge: { state: "checking" } });
    Object.assign(production.environment, { ready: at(0), newer: 5 });
  }),
  hotfixChecked: () => snapshot((d, { production, at }) => {
    fix(d, production, [], { requests: [{ sha: "c".repeat(40), branch: "fix/login", title: "Let people log in again", state: "checking", since: ago(50) }] });
    Object.assign(production.environment, { ready: at(0), newer: 5 });
  }),
  urgent: () => busy((d, { queue }) => {
    queue.requests = [failed({ state: "held", why: "test failed once merged with main; making sure that it isn’t because of the environment" }),
      request("trib/hotfix/production", "Stop login from looping", "kim", "waiting", { first }), request("mail/queue", "Send mail from a queue", "kim", "waiting")];
  }),
  hotfixStuck: () => snapshot((d, { production }) => fix(d, production, [{ live: true }], { merge: { state: "returned", why: "conflicts with main in login/session.go" } })),
  hotfixLanded: () => snapshot((d, { production, at }) => { fix(d, production, [{ live: true, in: at(2), how: "merged" }]); d.commits[2].hotfixes = ["a".repeat(40)]; }),
  lacks: () => snapshot((d, { production, at }) => {
    fix(d, production, [{ live: true }], { merge: { state: "checking" } });
    Object.assign(production.environment, { ready: at(0), newer: 5 });
  }),
  nothingReady: () => snapshot((d, { soak, production, at }) => { back(soak, 5, at(5)); checking(soak, at(0), running("soak", 74)); Object.assign(production.environment, { ready: "", newer: 0 }); }),
  deploying: () => snapshot((d, { production, at }) => { production.environment.promotions.unshift({ commit: at(0), from: at(5), by: "ann on the page", time: ago(42), accepted: ago(40), started: true, state: "deploying" }); }),
  together: () => snapshot((d, { soak, production, at }) => {
    checking(back(soak, 1, at(1)), at(0), running("soak", 74));
    production.environment.promotions.unshift({ commit: at(0), from: at(5), by: "ann on the page", time: ago(42), accepted: ago(40), started: true, state: "deploying" });
  }),
  goingBack: () => snapshot((d, { production, at }) => { production.environment.promotions.unshift({ commit: at(8), from: at(5), by: "ann on the page", time: ago(42), accepted: ago(40), started: true, state: "deploying" }); }),
  manyStages: () => busy((d, { fast, soak, staging, production, at }) => {
    const together = (name, checks) => ({ ...staging, name, checks: all(checks) });
    d.stages = [fast, soak, { ...soak, name: "performance", checks: all(["compare"]) }, staging, together("qa", ["integration"]), together("demo", ["opens"]), together("canary", ["errors"]), production];
    production.environment.after = "canary";
    production.environment.promotions.unshift({ commit: at(0), from: at(5), by: "ann on the page", time: ago(42), accepted: ago(40), started: true, state: "deploying" });
  }),
  deployFailed: () => snapshot((d, { production, at }) => { production.environment.promotions.unshift({ commit: at(0), from: at(5), by: "ann on the page", time: minutes(8), accepted: minutes(8), started: true, ended: minutes(6), state: "failed", why: "the new version never answered" }); }),
  flaky: () => busy(d => {
    d.stages[0].clean = { commit: d.stages[0].tagged, time: minutes(12), random: ["test (TestCartKeepsItsPrices) fails at random: it failed 2 of 3 times from nothing"] };
    d.stages[0].flaky = [70, 300, 2000].map((n, i) => ({ check: "test", by: i ? "commit" : "land", branch: i ? "" : "cart/total", commit: d.commits[i].sha, time: minutes(n), failed: 1, output: i ? "" : "--- FAIL: TestCartKeepsItsPrices (5.01s)\n    cart_test.go:88: timed out waiting until the cart is saved" }));
  }),
  times: () => snapshot((d, { fast, at, queue }) => {
    fast.outages = [{ commit: at(2), culprit: at(3), checks: ["test"], began: minutes(400), ended: minutes(380), fixed: at(1), why: "the cache kept old prices" }];
    fast.flaky = [{ check: "test", by: "land", branch: "cart/total", commit: at(1), time: minutes(70) }, { check: "test", by: "commit", commit: at(4), time: minutes(300) }];
    queue.landed = [0, 1, 2].map(i => ({ commit: at(i), title: d.commits[i].title, waited: d.commits[i].waited, together: i === 1 ? 3 : 1, time: d.commits[i].time }));
  }),
};

// marks has one piece of work for each look that a dot can have.
export const marks = [
  ["Not handed over", { state: "draft" }], ["Nothing new for over a day", { state: "draft", dormant: true }], ["For a person to approve", { state: "review" }],
  ["Handed back", { state: "back" }], ["Failed, or conflicts", { state: "back", trouble: "test failed" }], ["Set aside, until nothing else is to blame", { state: "aside", trouble: "test failed" }], ["Held, until something else lands", { state: "held" }],
  ["Queued", { state: "ready" }], ["Being checked", { state: "checking" }], ["Put first", { state: "ready", first }], ["Hotfix", { state: "ready", mends: "hotfix" }],
  ["Hotfix that was put first", { state: "ready", mends: "hotfix", first }], ["1 of 3 checks passed", { state: "ready", ring: { passed: 1, of: 3 } }],
  ["All checks passed", { state: "ready", ring: { passed: 3, of: 3 } }], ["Up to 50 lines", { state: "ready", lines: 10 }], ["Up to 400 lines", { state: "ready", lines: 200 }], ["More lines", { state: "ready", lines: 900 }],
].map(([name, piece]) => ({ name, piece: { lines: 200, ...piece } }));

// What happened, newest first.
let count = 0;
const event = (kind, minute, text, more) => ({ n: ++count, time: minutes(minute), kind, text, ...more });
const newest = events => events.toSorted((a, b) => b.n - a.n);
const landed = "0001".repeat(10);
export const events = {
  single: newest([
    event("work-dropped", 70, "dropped: Try a darker theme (old/theme)", { title: "Try a darker theme", by: "sam", branch: "old/theme" }),
    event("work-returned", 34, "handed back: Read stock from the new API (stock/api): test failed", { title: "Read stock from the new API", by: "lee", branch: "stock/api" }),
    event("work-started", 21, "started: Pay with a phone (pay/wallet)", { title: "Pay with a phone", by: "kim", branch: "pay/wallet" }),
    event("environment-changed", 12, "staging: runs 00010001 now", { commit: landed, stage: "staging" }),
    event("stage-failed", 4, "soak: 00010001 failed soak", { commit: landed, stage: "soak" })]),
  steps: newest([
    event("stage-checking", 9, "soak: checking 00010001", { stage: "soak", commit: landed }),
    event("check-started", 9, "soak: soak started", { stage: "soak", check: "soak", commit: landed }),
    event("check-failed", 7, "soak: soak failed in 1m52s", { stage: "soak", check: "soak", commit: landed }),
    event("check-started", 7, "soak: soak started", { stage: "soak", check: "soak", commit: landed }),
    event("check-passed", 4, "soak: soak passed in 2m58s", { stage: "soak", check: "soak", commit: landed }),
    event("stage-passed", 4, "soak: 00010001 passed", { stage: "soak", commit: landed })].map(e => ({ ...e, of: [`stage soak ${landed}`] }))),
  runs: newest([
    ...[["cart/total", "Round totals in the cart", "sam"], ["stock/api", "Read stock from the new API", "lee"]].map(([branch, title, by]) => event("work-checking", 16, `checking: ${title}`, { run: "1", branch, title, by, base: "0002".repeat(10), among: 2 })),
    event("check-started", 16, "test started", { run: "1", branch: "cart/total", check: "test" }), event("check-passed", 15.6, "vet passed in 12s", { run: "1", branch: "cart/total", check: "vet", seconds: 12 }),
    event("check-failed", 14, "test failed in 1m40s", { run: "1", branch: "cart/total", check: "test", seconds: 100 }), event("run-ended", 14, "2 together failed test", { run: "1", branch: "cart/total", state: "split", checks: ["test"], why: "test failed" }),
    event("work-checking", 13, "checking: Round totals in the cart", { run: "2", from: "1", branch: "cart/total", title: "Round totals in the cart", by: "sam", base: "0002".repeat(10) }),
    event("check-started", 13, "test started", { run: "2", branch: "cart/total", check: "test" }), event("check-passed", 11, "test passed in 1m38s", { run: "2", branch: "cart/total", check: "test", seconds: 98 }),
    event("work-landed", 11, "landed: Round totals in the cart", { run: "2", branch: "cart/total", title: "Round totals in the cart", by: "sam", commit: landed }),
    event("work-checking", 1, "checking: Send mail from a queue", { run: "3", branch: "mail/queue", title: "Send mail from a queue", by: "kim", base: landed }),
    event("check-started", 1, "test started", { run: "3", branch: "mail/queue", check: "test" })].map(e => ({ ...e, of: [`run ${e.run}`] }))),
};

// manifest is what a promotion to production would change.
export function manifest(data, more) {
  const proof = (test = "commit") => [...checks.slice(0, 2).map(name => ({ name, by: "commit" })), { name: "test", by: test }];
  const change = (c, i) => ({ ...c, made: i ? [c.author] : [c.author, "an agent"], files: ["checkout/basket.go", "checkout/basket_test.go"].slice(i % 2), added: 40 - 9 * i, cut: 6 * i, proof: i === 2 ? [...proof(), { name: "opens", by: "none" }] : proof(i ? "land" : "commit") });
  const { ready, after, running } = data.stages.find(s => s.name === "production").environment;
  const start = Math.max(0, data.commits.findIndex(c => c.sha === ready));
  const changes = data.commits.slice(start, 5).map(change), to = data.commits[start];
  const current = running === to.sha ? { changes: [], look: [] } : {};
  return { version: 1, stage: "production", after, from: running, to, changes, files: 7, added: 106, cut: 36, verification: "verified",
    proof: [...proof("land"), { name: "soak", by: "run" }, { name: "opens", by: "run" }], look: ["deploy/Dockerfile changed, which says how this is deployed", "1 change has a check that nothing says passed"],
    choices: [{ ...to, verification: "verified" }, { ...data.commits[start + 1], verification: "verified" }], ...current, ...more };
}

// released is what went to production: a hotfix and its way back, a failed try, and routine ones.
export function released(data, more) {
  const [a, b, c, d, e, f] = data.commits, fix = { ...a, sha: "e".repeat(40), title: "Stop login from looping", author: "kim" };
  const change = (o, i, more) => ({ ...o, made: i ? [o.author] : [o.author, "an agent"], files: ["checkout/basket.go", "checkout/basket_test.go"].slice(i % 2), added: 40 - 9 * i, cut: 6 * i, proof: [], ...more });
  const release = (n, hours, to, from, more) => ({ id: `p${n}`, commit: to.sha, title: to.title, from: from?.sha ?? "", by: "ann on the page", state: "done", time: minutes(hours * 60 + 3), accepted: minutes(hours * 60 + 2), ended: minutes(hours * 60), changes: [], removed: [], ...more });
  return { stage: "production", older: 31, releases: [
    release(7, 3, b, fix, { runs: true, rollout: { parts: ["package", "release"], done: 2, given: { package_version: "2026.12.1", package_digest: "18ff03a7".repeat(8), release_url: "https://deploy.example.com/7" } }, changes: [change(b, 0), change(c, 1, { had: true }), change(d, 2, { gone: `reverted in ${b.sha.slice(0, 8)}` })] }),
    release(6, 5, b, fix, { state: "failed", why: "page is crashed", changes: [change(b, 0), change(c, 1)] }),
    release(5, 27, fix, e, { hotfix: true, changes: [change(fix, 1)] }),
    release(4, 28, e, d, { removed: [change(d, 1)] }),
    release(3, 29, d, e, { changes: [change(d, 0)] }),
    release(2, 80, e, e),
    release(1, 81, e, f, { unknown: `${f.sha.slice(0, 8)} isn't in this repository any more` })], ...more };
}

export const diff = `diff --git a/checkout/basket.go b/checkout/basket.go
--- a/checkout/basket.go
+++ b/checkout/basket.go
@@ -12,4 +12,5 @@ func (b Basket) Total() Money {
 	var sum Money
-	for _, i := range b.Items {
+	for _, i := range b.Sorted() {
+		// Each line is rounded, as on the receipt.
 		sum += i.Price
`;

// tested is what tests.json has. The names are long, as they are in many projects.
export function tested(more) {
  const past = (n, usual, failed) => Array.from({ length: n }, (_, i) => ({ time: minutes((n - i) * 45), seconds: failed.includes(i) ? usual * 2.4 : usual * (.9 + (i * 7 % 10) / 40), failed: failed.includes(i) || undefined }));
  const one = (name, check, more) => ({ check, group: "shop/cart", name, runs: 412, failed: 0, flaky: 0, ...more });
  return { updated: minutes(4), known: 774, runs: 412, flaky: 6, wasted: 4980, checks: ["page", "test", "vet"].map(name => ({ name, known: 258, runs: 138, flaky: 2, wasted: 1660 })),
    muted: [
      one("TestCartWaitsForAPrice", "test", { failed: 5, flaky: 3, let: 2, wasted: 1260, past: past(50, 3, [4, 19, 30, 41, 46]), mute: { check: "test", group: "shop/cart", name: "TestCartWaitsForAPrice", by: "Kim on the page", why: "waits for a real clock, mended in cart/clock", time: minutes(2 * 1440), until: minutes(-5 * 1440) }, last: { time: minutes(200), on: "linux/amd64", branch: "mail/queue", title: "Send mail from a queue", said: "price_test.go:31: no price after 2s" } }),
      one("TestMailGoesOut", "test", { failed: 1, flaky: 1, mute: { check: "test", group: "shop/cart", name: "TestMailGoesOut", by: "Claude for Ann", why: "the test server is slow to start", time: minutes(6.6 * 1440), until: minutes(-.4 * 1440) }, last: { time: minutes(9500), title: "Send mail from a queue" } })],
    random: [
      one("TestWorkAloneIsTriedUntilThereIsAnAnswer", "test", { failed: 4, flaky: 4, wasted: 1920, past: past(60, 5, [11, 30, 44, 57]), last: { time: minutes(95), on: "linux/amd64", branch: "cart/total", title: "Round totals in the cart", said: "tired_test.go:88: timed out waiting for the second try" } }),
      one("TestAJobSurvivesItsWorker", "test", { failed: 3, flaky: 2, wasted: 1740, past: past(60, 4, [20, 52, 53]), last: { time: minutes(310), on: "linux/amd64", commit: "0002".repeat(10), title: "Send mail from a queue", said: "worker_test.go:141: the job ran twice" } }),
      one("cart > keeps what somebody put in it > after they signed in on another machine", "page", { failed: 1, flaky: 1, wasted: 1320, past: past(9, 2, [0]), last: { time: minutes(1900), title: "Index products by name" } })],
    slower: [one("TestSimulatedCheckouts", "test", { lately: 28.4, usually: 17.1 })],
    skipped: [one("TestPrintsAReceipt", "test", { why: "needs a printer" }), one("TestOldPrices", "test")], ...more };
}
