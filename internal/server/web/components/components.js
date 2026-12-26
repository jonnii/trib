// Shows every part of the page by itself, with made-up reports from samples.js. All of it is
// drawn by the code and the style sheet of the page, so what is here is what people get.
//
// To add something, give it an entry in components. An example has a name and a function that
// draws it: it returns nodes, or puts them in the box that it is given if it has to measure them.
import * as environments from "../environments.js";
import * as events from "../events.js";
import { dot } from "../flow.js";
import * as away from "../away.js";
import * as releases from "../releases.js";
import * as tests from "../tests.js";
import * as behind from "../behind.js";
import { dialsOf } from "../dials.js";
import { dials as drawDials, explain } from "../parts/dials.js";
import { headline as drawHeadline } from "../parts/headline.js";
import { icon, icons } from "../parts/icon.js";
import { dot as sign, line } from "../parts/line.js";
import { stats } from "../parts/stats.js";
import { listMatches, listStretch, matcher, overview } from "../lists.js";
import { logOf } from "../log.js";
import { strandedFixes } from "../hotfixes.js";
import { fill } from "../output.js";
import { askedShort, asks, checksOf, offered, offeredShort, put, row, times } from "../parts.js";
import { act, offers, open as openPromotion, view as promotion } from "../promote.js";
import { colorLevels, drawRiver } from "../river.js";
import { headline, rows } from "../rows.js";
import { groupsFor, lanesOf, listOf } from "../groups.js";
import { drawStream, tipOf, upperOf } from "../stream.js";
import { links } from "../sections.js";
import { view } from "../view.js";
import { needs, piecesOf } from "../work.js";
import { el } from "../words.js";
import { places, view as workers } from "../workers.js";
import { faultsOf, report, styleFaults } from "./design.js";
import { answered, ago, busy, crew, diff, events as happened, manifest, marks, landedBefore, missed, pool, pooled, released, snapshot, states, tested, toReview } from "./samples.js";

const text = async path => (await fetch(path)).text();
const [css, html] = await Promise.all([text("../page.css"), text("../index.html")]);
// A sheet made here leaves out what page.css imports, so those are put before it.
const imported = await Promise.all([...css.matchAll(/^@import "(.+)";$/gm)].map(([, path]) => text(`../${path}`)));
const sheets = [...imported, css.replace(/^@import .*$/gm, "")].map(rules => {
  const made = new CSSStyleSheet();
  made.replaceSync(rules);
  return made;
}), sheet = sheets.at(-1);
const alone = new CSSStyleSheet();
alone.replaceSync(".alone > :first-child:not(#output) { margin-top: 0; } .alone > :is(#state:not(.bad), #away) { padding-top: 0; border-top: 0; } .alone > #pane > #list > :first-child > :first-child { margin-top: 0; }");
const page = new DOMParser().parseFromString(html, "text/html");
for (const image of page.images) image.setAttribute("src", `../${image.getAttribute("src")}`);

// What the parts ask trib serve for is answered here, so nothing leaves this page.
const answers = {};
globalThis.fetch = async path => {
  const answer = answers[String(path).split("?")[0].split("/").at(-1)];
  return answer == null ? new Response("can’t read the repository", { status: 500 }) : new Response(typeof answer === "string" ? answer : JSON.stringify(answer));
};

// As the page is when it opens, except for what an example says.
const looking = (change, make) => {
  Object.assign(view, { show: "", track: "", stage: "", commit: "", find: "", by: "", me: "", open: new Set(), unfold: new Set() }, change);
  return make();
};
const place = (tag, id, ...children) => Object.assign(el(tag, "", ...children), { id });
const svg = id => Object.assign(document.createElementNS("http://www.w3.org/2000/svg", "svg"), { id });
const opened = (selector, nodes) => {
  for (const n of nodes.filter(Boolean)) for (const d of [n, ...n.querySelectorAll("details")].filter(d => d.matches("details"))) if (d.matches(selector)) d.open = true;
  return nodes;
};
// A part of index.html, with what the page would put in it.
const own = (selector, change = () => {}) => {
  const node = document.importNode(page.querySelector(selector), true);
  node.hidden = false;
  change(node);
  return node;
};
const output = (check, text, state = "") => () => own("#output", n => fill(n, check && { name: "test", for: "fast", on: "worker-7f9c", started: ago(40), ...check }, text, state));
const listed = nodes => place("section", "pane", place("div", "list", ...nodes.filter(Boolean)));

const state = data => () => {
  const h = headline(data()), node = place("section", "state", ...drawHeadline(h).filter(Boolean));
  if (h.bad) node.className = "bad";
  return node;
};
const measured = data => () => place("section", "dials", ...drawDials(dialsOf(data())));
const pointed = (dial, data) => () => {
  const node = place("div", "explain", ...explain(dialsOf(data()).find(d => d.key === dial)));
  Object.assign(node.style, { position: "static", maxWidth: "min(22rem, 100%)" });
  return node;
};
const deep = (dial, data = states.times, was = landedBefore) => () => {
  const box = place("div", "list"), d = data();
  behind.show(was());
  box.append(...behind.view(d, dial));
  return place("section", "pane", box);
};
const absent = (data, was = missed) => () => looking({}, () => { const d = data(), a = was(); return place("section", "away", ...away.draw(a.from, away.factsOf(a, d))); });
const offer = (data, draw = offered) => () => place("div", "offers", ...offers(data()).map(draw));
const attention = (data, change, draw = asks) => () => looking(change, () => {
  const d = data(), stranded = strandedFixes(d);
  return place("section", "asks", ...draw([...stranded, ...needs(d, piecesOf(d))]).filter(Boolean));
});
const stream = (data, options = {}) => box => looking(options.view, () => {
  const d = data(), lanes = place("div", "lanes", place("div", "heads")), flow = place("div", "flow", ...options.by ? [lanes] : [], svg("dots"), place("div", "bands"), place("div", "log"), Object.assign(place("p", "tip"), { hidden: true }));
  flow.style.maxWidth = "27rem";
  box.append(flow);
  const [dots, bands, log, tip] = [...flow.children].slice(options.by ? 1 : 0), pieces = piecesOf(d), upper = options.upper === false ? [] : upperOf(d, pieces, view.show);
  const plan = drawStream({ flow, dots, bands, log, heads: lanes.firstChild }, d, upper, logOf(d, view.me), { chosen: view.show || null, lit: options.lit, lanes: options.by && lanesOf(groupsFor(d, pieces, options.by), options.by) });
  const under = plan.dots.find(o => o.name === options.tip);
  if (!under) return;
  under.node.classList.add("pointed");
  tip.hidden = false;
  tip.replaceChildren(...tipOf(under, plan));
  Object.assign(tip.style, { left: `${Math.min(under.x + 10, flow.clientWidth - tip.offsetWidth)}px`, top: `${under.y + 12}px` });
});
const by = (what, open, data = states.busy) => () => looking({}, () => {
  const d = data(), nodes = listOf(groupsFor(d, piecesOf(d), what), what, d);
  return listed(open ? opened(open, nodes) : nodes);
});
const stretch = (key, open, change, data = states.busy) => () => looking({ show: key, ...change }, () => {
  const d = data(), pieces = piecesOf(d);
  return listed(opened(open ? `[data-key="piece ${open}"]` : ".none", listStretch(d, upperOf(d, pieces, key).find(s => s.key === key), pieces, view.by)));
});
const shorter = d => ({ ...d, commits: d.commits.slice(0, 8) });
const past = (data, show = "", unfold = []) => box => looking({ show, unfold: new Set(unfold) }, () => {
  const d = shorter(data()), lines = rows(d, view.unfold), river = place("div", "river", svg("water"), place("div", "rows"));
  river.classList.toggle("beside", lines.some(r => r.lane > 0 || r.shape === "quarantine"));
  box.append(place("section", "pane", river));
  put(river.lastChild, lines.map(r => row(d, r)));
  drawRiver(river.firstChild, river.lastChild, lines);
});

// list asks for events as the page does, so it takes a moment until they are there.
const list = (answer, { find = "", open = "", spot, more = false, breaks = false } = {}) => async () => {
  answers["events.json"] = { events: answer, more };
  view.find = find;
  events.look({ stage: "nothing" }, () => {});
  await new Promise(done => events.look({}, done));
  if (breaks) {
    delete answers["events.json"];
    await new Promise(done => events.older(done));
  }
  return place("div", "happened", ...opened(open || ".none", events.draw(spot).filter(Boolean)));
};
const review = (data, more, ...acts) => async () => {
  const d = data();
  Object.assign(answers, { "manifest.json": manifest(d, more), "diff.txt": diff });
  await new Promise(done => openPromotion("production", null, done));
  for (const what of acts) {
    act(what);
    await new Promise(done => setTimeout(done, 20));
  }
  return listed(opened("[data-key^='diff ']", promotion(d)));
};
const went = (more, open = ".none", diffed) => () => looking({}, async () => {
  const d = quiet(), all = released(d, more);
  Object.assign(answers, { "releases.json": all, "diff.txt": diff });
  await releases.follow("production", d, () => {});
  if (diffed) await releases.act(diffed, () => {});
  return listed(opened(open, releases.listOf(all)));
});
const all = (more, open = ".none", data = { mutes: true }) => () => looking({}, () => listed(opened(open, tests.listOf(tested(more), data))));
// asking is what a test is like once somebody pressed Mute, or sent it.
const asking = (what, answer) => async () => {
  const { check, group, name } = tested().random[0];
  answers.mute = answer;
  await tests.act({ do: what, about: JSON.stringify({ check, group, name }) }, "mended in cart/clock", () => {});
  const node = all({ muted: [], slower: [], skipped: [] }, "[data-key^='test test TestWork']")();
  await tests.act({ do: "no", about: "" }, "", () => {});
  return node;
};
const button = (className, label, change) => Object.assign(el("button", className, label), { type: "button", ...change });

const lined = what => () => listed([line("div", what)]);

const quiet = snapshot;
const manyLeft = () => busy((d, { queue }) => { for (const r of queue.requests) if (r.state === "returned") r.since = ago(20000); queue.branches.push(...toReview()); });

const components = [
  ["Basics", [
    { name: "Colors", about: "The variables at the top of page.css, light on the left and dark on the right. A stage is gray, and the last one with an environment is black.", draw: colors },
    { name: "Text", about: "Five sizes, and one for code. Who made something, how many and how long are gray, so that names stand out.", examples: [["", sizes]] },
    { name: "Gaps", about: "The closer two things are, the more they belong together.", examples: [["", gaps]] },
    { name: "Corners", about: "Boxes, buttons, fields and labels share one.", code: "--round", examples: [["", () => { const node = el("div", ""); Object.assign(node.style, { width: "8rem", height: "4rem", background: "var(--shoal)", borderRadius: "var(--round)" }); return node; }]] },
    { name: "Buttons", about: "Only a promotion is a filled button, so that it stands out. Everything else is a quiet one or a link.", code: ".go .fold", examples: [
      ["Promotion", () => button("go", "Promote 00010001")],
      ["Quiet", () => place("section", "asks", button("go", "See why"))],
      ["Link", () => button("fold", "Other versions")],
      ["Link that can’t be used", () => button("fold", "Following pay/wallet · No recent activity", { disabled: true })]] },
    { name: "Fields", code: "#find #me #by #choice", examples: [
      ["Search", () => own("#browse")],
      ["Search, filled in", () => own("#browse", n => { n.querySelector("input").setAttribute("value", "basket"); })],
      ["Whose work stands out", () => own("#me", n => n.append(new Option("Highlight my work"), new Option("Highlight ann")))],
      ["Order of a list", () => own("#by")]] },
    { name: "Line", about: "One thing in a list. It takes one row where there is room, and two if somebody should read what it says.", code: "parts/line.js", examples: [
      ["Quiet", lined({ sign: sign("ready"), title: "Send mail from a queue", by: "kim · 2 commits", time: "6m" })],
      ["Loud", lined({ sign: sign("back trouble"), title: "Read stock from the new API", by: "lee · test failed", time: "12m", loud: true })],
      ["With something to press", () => place("section", "asks", line("div", { sign: sign("review"), title: "Add a search box to the header", heading: true, by: "ann · waiting 40m", end: button("go", "Review #32"), loud: true }))],
      ["Too long for its row", lined({ sign: sign("draft"), title: "Let people pay with their phone at checkout, in every country where we sell something", by: "kim · started · pay/wallet", time: "10:46 AM" })]] },
    { name: "Folded text", about: "What is hidden until people ask for it.", code: "lists.js more", examples: [
      ["Closed", () => own("#key")], ["Open", () => own("#key", n => { n.open = true; })]] },
    { name: "Icons", about: "For places, for kinds of things that happen, for how a check went and for what a button does. Work itself is always a dot. The words beside an icon say the same.", code: "parts/icon.js", examples: [["", () => {
      const all = el("ul", "", ...icons.map(name => el("li", "", icon(name), el("span", "detail", name))));
      Object.assign(all.style, { display: "grid", gridTemplateColumns: "repeat(auto-fill, minmax(8rem, 1fr))", gap: "var(--between)" });
      for (const li of all.children) Object.assign(li.style, { display: "flex", alignItems: "center", gap: "var(--beside)" });
      return all;
    }]] },
    { name: "Checks", about: "Beside each other, because most of them only passed.", code: "parts.js checksOf", examples: [["All states", () => checksOf([
      { name: "vet", state: "passed", seconds: 12 }, { name: "format", state: "passed", evidence: "0002".repeat(10) }, { name: "test", state: "running", started: ago(74) }, { name: "soak", state: "waiting" }, { name: "lint", state: "failed", seconds: 41 }])]] },
  ]],
  ["Top of the page", [
    { name: "Header", code: "index.html", examples: [["", () => own("header", n => {
      n.querySelector("#repo").textContent = "shop";
      n.querySelector("#fresh").textContent = "Live";
      n.querySelector("#me").append(new Option("Highlight my work"));
    })], ["Somebody signed in", () => own("header", n => {
      n.querySelector("#repo").textContent = "shop";
      n.querySelector("#fresh").textContent = "Live";
      n.querySelector("#me").append(new Option("Highlight my work"));
      n.querySelector("#person").hidden = false;
      n.querySelector("#person span").textContent = "ann";
    })]] },
    { name: "Sections", about: "Where people can go. Each opens beside the river, or over it on a phone, and only shows if there is something in it.", code: "sections.js", examples: [
      ["In the river", () => place("nav", "sections", ...links({ data: states.busy(), measured: dialsOf(states.busy()) }, "events"))],
      ["Behind a dial", () => place("nav", "sections", ...links({ data: states.busy(), measured: dialsOf(states.busy()) }, "dial wait"))],
      ["Without environments, dials or workers", () => place("nav", "sections", ...links({ data: { stages: [] }, measured: [] }, "main").filter(Boolean))]] },
    { name: "Notices", about: "About the page itself, above everything else.", code: "#outdated #signed-out #problem #tracking", examples: [
      ["The page is out of date", () => own("#outdated")],
      ["The sign-in ended", () => own("#signed-out")],
      ["Something went wrong", () => own("#problem", n => { n.textContent = "git fetch: could not read from the remote repository"; })],
      ["Following a branch", () => place("div", "tracking", button("fold", "Following pay/wallet · In progress"), button("fold", "Stop following"))]] },
    { name: "Headline", about: "How things are, in a few words. It is red if work can’t go on by itself, and not if it is only slow.", code: "parts/headline.js, rows.js headline", examples: [
      ["Healthy", state(states.healthy)], ["Work on its way", state(states.busy)], ["Broken", state(states.broken)], ["Broken, and the cause is known", state(states.found)], ["A later stage failed", state(states.stageFailed)],
      ["Work waits long", state(states.slow)], ["Nothing lands", state(states.outage)], ["Trib watch is away", state(states.silent)], ["In quarantine", state(states.quarantine)], ["The line is stopped", state(states.stopped)], ["A person paused landing", state(states.paused)], ["New work is paused", state(states.pausedNew)], ["Both are paused", state(states.pausedAll)], ["Nothing verified yet", state(states.unverified)]] },
    { name: "While you were away", about: "For somebody who didn’t look for half an hour: what landed, and what went wrong and was fixed. What needs them is right below. It goes once they have seen it.", code: "away.js, parts/away.css", examples: [
      ["Something went wrong", absent(states.busy)], ["All went well", absent(states.nothingReady, () => missed(true))], ["All that happened", () => listed(away.listOf(missed(), states.busy()))],
      ["A session opened", () => looking({}, () => listed(opened("[data-key]:not([data-key='away rest'])", away.listOf(missed(true), states.busy()))))],
      ["They were away for longer than trib knows", () => listed(away.listOf({ ...missed(true), landed: [] }, states.busy(), ago(9e5)))]] },
    { name: "Dials", about: "Whether work goes through as it should. The bar is the normal range, and the dot is how it is now. One out of its range is orange, or red if it is by far or something is broken.", code: "dials.js, parts/dials.js", examples: [
      ["All in range", measured(states.healthy)], ["Work waits long", measured(states.slow)], ["Nothing lands", measured(states.outage)], ["Nothing happened lately", measured(states.idle)], ["A new project, where nothing is usual yet", measured(states.young)]] },
    { name: "A dial explained", about: "What a dial says to somebody who points at it: what it measures, how that is now, and what matters most about it.", code: "parts/dials.js explain", examples: [
      ["In range", pointed("landing", states.healthy)], ["Off", pointed("wait", states.slow)], ["Near its limit", pointed("checks", states.slow)], ["Nothing to measure", pointed("wait", states.idle)], ["Nothing is usual yet", pointed("wait", states.young)]] },
    { name: "Behind a dial", about: "What somebody gets who picks one: what it comes from now and what to do, and how it was before.", code: "behind.js, parts/causes.js, history.js, parts/chart.js", examples: [
      ["Since queue moved", deep("landing", states.broken)], ["Time to land", deep("wait")], ["Time to land is off", deep("wait", states.slow)], ["Nothing lands", deep("landing", states.outage)], ["Check duration", deep("checks")], ["Only later checks ran", deep("checks", states.times, () => ({ ...landedBefore(), landings: [] }))], ["Runs that landed", deep("first")], ["What is flaky", deep("first", states.flaky)], ["Newest version", deep("ready", states.stageFailed)], ["Newest version, being checked", deep("ready", states.busy)],
      ["A new project", deep("wait", states.young, () => ({ landings: landedBefore().landings.slice(-1), checks: ["test"], later: [], failed: [] }))], ["Nothing landed yet", deep("checks", states.idle, () => ({ landings: [], checks: ["test"], later: [], failed: [] }))], ["It can’t be had", deep("wait", states.healthy, () => null)]] },
    { name: "Environments", about: "Where each version runs, what comes next and which checks it needs.", code: "environments.js", examples: [
      ["Four environments", () => listed(environments.view(states.environments()))],
      ["Requirements", () => listed(opened("details", environments.view(states.environments())))],
      ["Deployment in progress", () => listed(environments.view(states.deploying()))],
      ["A service differs and staging stopped answering", () => listed(environments.view(states.drift()))],
      ["A hotfix and main are ready", () => listed(environments.view(states.hotfixReady()))],
      ["The candidate lacks a live hotfix", () => listed(environments.view(states.lacks()))]] },
    { name: "Promote", about: "What runs in an environment and what can go there next.", code: "parts.js offered, offeredShort", examples: [
      ["Up to date", offer(states.current)], ["Ready", offer(states.healthy)], ["An earlier commit passed", offer(states.broken)], ["A hotfix and main are ready", offer(states.hotfixReady)], ["A promotion would send back a hotfix", offer(states.hotfixChecked)], ["Nothing is ready", offer(states.nothingReady)], ["It lacks a hotfix", offer(states.lacks)],
      ["Deploying", offer(states.deploying)], ["Deploying failed", offer(states.deployFailed)],
      ["On a phone, up to date", offer(states.current, offeredShort)], ["On a phone, ready", offer(states.hotfixReady, offeredShort)], ["On a phone, nothing is ready", offer(states.nothingReady, offeredShort)], ["On a phone, deploying failed", offer(states.deployFailed, offeredShort)]] },
    { name: "Needs attention", about: "What only a person can move on. The biggest blocker comes first.", code: "parts.js asks, askedShort", examples: [
      ["Only flaky checks", attention(states.current)], ["A few", attention(states.busy)], ["Many", attention(manyLeft)], ["A hotfix that can’t get into main", attention(states.hotfixStuck)], ["A flaky check, after all the rest", attention(states.flaky, { open: new Set(["asks"]) })],
      ["On a phone", attention(states.busy, {}, askedShort)], ["On a phone, only one", attention(states.hotfixStuck, {}, askedShort)]] },
  ]],
  ["River", [
    { name: "Dots", about: "A dot is a piece of work. It is hollow until it is handed over, and larger if it changes more. The ring fills up with the checks that passed.", code: "flow.js dot", examples: [["", dots]] },
    { name: "River", about: "All work on its way, over the branch and its stages.", code: "stream.js drawStream", narrow: true, examples: [
      ["Busy", stream(states.busy)], ["One batch ahead", stream(states.batches)], ["Finding the cause", stream(states.recovery)], ["A hotfix goes first, and a check failed", stream(states.urgent)], ["Nothing is on its way", stream(states.healthy)], ["One piece is queued", stream(states.one)], ["Nothing can land", stream(states.stopped)], ["One stretch is picked", stream(states.busy, { view: { show: "line" } })],
      ["What a search finds stands out", stream(states.busy, { lit: matcher("search") })], ["One person’s work stands out", stream(states.busy, { view: { me: "ann" } })],
      ["A lane for each session", stream(states.fewSessions, { by: "session" })], ["100 sessions, of which 4 have a lane", stream(states.manySessions, { by: "session" })], ["Lanes with failed, prioritized and hotfix work", stream(states.busy, { by: "session" })], ["A lane for each person", stream(states.batches, { by: "author" })], ["A lane for each folder", stream(states.urgent, { by: "folder" })],
      ["Pointing at a dot", stream(states.busy, { tip: "search/box" })], ["Landing is paused", stream(states.paused)]] },
    { name: "Branch and stages", about: "Like git log with its tags. A label shows what a stage has got to, and a dashed one where it is going.", code: "log.js logLine", narrow: true, examples: [
      ["Checking", stream(states.waiting, { upper: false })], ["Deploying", stream(states.deploying, { upper: false })], ["Two on their way to the same commit", stream(states.together, { upper: false })], ["Going back to an earlier commit", stream(states.goingBack, { upper: false })], ["Many stages", stream(states.manyStages, { upper: false })], ["All of them", stream(states.manyStages, { upper: false, view: { open: new Set(["labels"]) } })], ["Broken", stream(states.broken, { upper: false })], ["A stage failed", stream(states.stageFailed, { upper: false })],
      ["In quarantine", stream(states.quarantine, { upper: false })], ["Production runs a hotfix", stream(states.hotfix, { upper: false })], ["The hotfix is in main", stream(states.hotfixLanded, { upper: false })],
      ["The hotfix can’t get into main", stream(states.hotfixStuck, { upper: false })], ["A stage is picked", stream(states.healthy, { upper: false, view: { show: "stage production" } })]] },
    { name: "Workers", about: "A square for each check that can run at once, those of one worker together. It fills up until the check has run for as long as it usually does.", code: "workers.js places", examples: [
      ["Busy", worker(pooled)], ["Four workers, one is very slow", worker(() => pooled(crew(4)))], ["Sixteen", worker(() => pooled(crew(16)))], ["Sixty, a square for each", worker(() => pooled(crew(60)))], ["More than can be drawn", worker(() => pooled(crew(200)))],
      ["One is starting", worker(() => pooled({ workers: pool().workers.slice(1), waiting: {} }))], ["None", worker(() => pooled({ wanted: undefined, workers: [] }))]] },
  ]],
  ["Lists", [
    { name: "Work", about: "A line for each piece of work. A stack is one thing, with a bar for how far it has got and all its steps.", code: "lists.js listStretch", examples: [
      ["In progress", stretch("drafts")], ["Queued, with a stack and work that was put first", stretch("line")], ["Handed back, one opened", stretch("back", "stock/api")], ["To approve", stretch("review")], ["A hotfix goes first", stretch("line", "", {}, states.urgent)], ["A check failed", stretch("aside", "stock/api", {}, states.urgent)], ["No answer about it, opened", stretch("aside", "mail/queue", {}, states.unanswered)], ["Landing, opened", stretch("checking", "cart/total")],
      ["Finding the cause", stretch("recovery", "stock/api", {}, states.recovery)], ["Checking ahead", stretch("ahead", "mail/queue", {}, states.batches)],
      ["By author", stretch("drafts", "", { by: "author" })], ["What a search finds", () => looking({ find: "search" }, () => { const d = busy(); return listed(listMatches(upperOf(d, piecesOf(d)), matcher("search"), "")); })],
      ["A search without matches", () => looking({ find: "x" }, () => listed(listMatches([], () => false, "")))],
      ["All work at a glance", () => looking({}, () => { const d = busy(), pieces = piecesOf(d); return listed(overview(upperOf(d, pieces), pieces, new Set())); })]] },
    { name: "Groups", about: "All work by person, agent session or folder. The number is that of its lane in the river, and the one that is open stands out there.", code: "groups.js listOf", examples: [
      ["By session", by("session")], ["A session opened", by("session", "[data-key^='session ']")], ["Nobody used an agent", by("session", "", states.stageFailed)], ["By person", by("author")], ["By folder", by("folder")], ["Nothing is on its way", by("folder", "", states.healthy)]] },
    { name: "History", about: "What happened on the branch, a line for each commit.", code: "parts.js row, river.js", examples: [
      ["Healthy", past(quiet)], ["A commit is picked", past(quiet, `commit ${quiet().commits[1].sha}`)], ["A stage is picked", past(quiet, "stage production")], ["Being checked", past(states.waiting)], ["Broken", past(states.broken)], ["The cause is known", past(states.found)],
      ["Repaired", past(states.repaired)], ["In quarantine", past(states.quarantine)], ["Production runs a hotfix", past(states.hotfix)]] },
    { name: "Events", about: "What happened, newest first. An icon says what sort of thing it is, and is red if that failed. Its words are like all others, because it is over.", code: "events.js draw", examples: [
      ["Single ones, one picked", list(happened.single, { spot: { n: happened.single[2].n, found: true } })], ["Something with steps", list(happened.steps)], ["Its steps", list(happened.steps, { open: "details" })],
      ["Landing runs", list(happened.runs)], ["A run that failed, opened", list(happened.runs, { open: `[data-key="event run 1"]` })], ["There are older ones", list(happened.single.slice(0, 2), { more: true })],
      ["None yet", list([])], ["A search without matches", list([], { find: "x" })], ["More can’t be loaded", list(happened.single.slice(0, 2), { more: true, breaks: true })]] },
    { name: "Worker list", about: "What each worker runs, and what waits.", code: "workers.js view", examples: [
      ["Busy", () => listed(workers(pooled()))], ["Sixteen workers", () => listed(workers(pooled(crew(16))))], ["More parts than workers", () => listed(workers(pooled({ crowded: 4, room: 2 })))], ["No worker takes a check", () => listed(workers(pooled({ waiting: { soak: 1 }, no_taker: ["soak"], next: [{ check: "soak", kind: "soak", commit: "", since: ago(131) }] })))],
      ["No workers", () => listed(workers(pooled({ wanted: undefined, workers: [] })))]] },
    { name: "Output of a check", about: "What a check prints while it runs. It is there once somebody picks the check’s name.", code: "output.js fill", examples: [
      ["Running", output({ state: "running" }, "=== RUN   TestCart\n--- PASS: TestCart (0.02s)\n=== RUN   TestCheckout\n    waiting for the payment service\n")],
      ["Nothing yet", output({ state: "running" }, "")], ["It failed", output({ state: "failed", seconds: 41 }, "--- FAIL: TestCheckout (30.00s)\n    no answer from the payment service\nFAIL\n")],
      ["Trib watch is away", output({ state: "running" }, "=== RUN   TestCart\n", "away")], ["It isn’t kept any more", output(null, "", "gone")]] },
    { name: "Size of a change", about: "Its files, and the lines that it adds and cuts, in the colors of a diff. What is zero is left out.", code: "parts/stats.js", examples: [
      ["In a list", () => listed([[8, 178, 28], [1, 6, 6], [1, 2, 0], [3, 0, 41], [2, 0, 0], [127, 12345, 9876]].map(([files, added, cut]) => line("div", { title: "Share deployment comparisons between promotion previews", by: [stats({ files, added, cut })], time: "7m" })))],
      ["In a sentence", () => el("p", "detail", "5 changes · ", stats({ files: 32, added: 371, cut: 184 }))]] },
    { name: "Promotion review", about: "What a promotion would change, and the last question before it happens.", code: "promote.js view", examples: [
      ["Current version", review(states.current)], ["To decide", review(quiet)], ["Asking once more", review(quiet, {}, "sure")], ["With the diff", review(quiet, {}, "diff")], ["It can’t be promoted", review(quiet, { refused: "0001 didn’t pass soak", changes: [] })],
      ["A hotfix, with what its maker answered", async () => { const d = states.hotfixReady(), [f] = d.stages.at(-1).environment.hotfix.fixes; return review(() => d, { verification: "hotfix", ...answered(f) })(); }],
      ["Going back", review(quiet, { back: true, look: [] })], ["Loading failed", async () => { answers["manifest.json"] = null; await new Promise(done => openPromotion("production", null, done)); return listed(promotion(quiet())); }]] },
    { name: "Releases", about: "What went to an environment, newest first, and what each promotion changed there. The black dot is what people use now.", code: "releases.js listOf", examples: [
      ["All", went()], ["One opened, with its diff", went({}, "[data-key='release p7'], [data-key^='release p7 diff ']", "p7")], ["Went back, and a hotfix", went({ older: 0 }, "[data-key='release p4'], [data-key='release p5']")],
      ["It failed, or can’t be told", went({ older: 0 }, "[data-key='release p6'], [data-key='release p1']")], ["None yet", went({ older: 0, releases: [] })]] },
    { name: "Single tests", about: "Those that need a look, by what somebody would do about them. In the chart each dot is a run, and those that failed are black.", code: "tests.js listOf", examples: [
      ["All", all()], ["One opened", all({}, "[data-key^='test test TestWork']")], ["A muted one opened", all({}, "[data-key^='test test TestCart']")],
      ["Asking why", asking("why")], ["It was refused", asking("mute", null)], ["Waiting for trib watch", all({ muted: [] }, "[data-key^='test test TestWork']", { mutes: true, muting: [tested().random[0]] })], ["No trib watch asks", all({}, "[data-key^='test test TestWork'], [data-key^='test test TestCart']", {})],
      ["Nothing to do", all({ flaky: 0, wasted: 0, muted: [], random: [], slower: [], skipped: [] })]] },
    { name: "How long things took", about: "Bars, with the longest at full width.", code: "parts.js times", examples: [["", () => place("div", "times", ...times(states.times()).filter(Boolean))]] },
  ]],
];

function dots() {
  return el("ul", "swatches", ...marks.map(m => {
    const node = svg("dots");
    node.setAttribute("viewBox", "-9 -9 18 18");
    Object.assign(node.style, { position: "static", width: "36px", height: "36px", flex: "none" });
    node.append(dot(m.piece));
    const li = el("li", "", node, el("span", "", m.name));
    Object.assign(li.style, { display: "inline-flex", alignItems: "center", gap: ".5rem", width: "15rem", padding: ".25rem 0", fontSize: "var(--text)" });
    return li;
  }));
}

function worker(data) {
  return () => {
    const band = el("div", "band", ...places(data()).nodes);
    band.style.cursor = "default";
    return band;
  };
}

// What each variable is for. One that is missing here still shows up, without a text.
const uses = { ground: "Behind everything", ink: "Text", quiet: "Text that says more about something", line: "Lines between things", edge: "Around what people can press or type in", bed: "The line of events, empty bars and places", shoal: "The river, and notices", hollow: "Work that isn’t handed over",
  picked: "Behind what is picked or pointed at", new: "Commits that no stage has passed", water: "What is running or queued", done: "What has landed or passed", tag: "Behind the name of a stage", link: "Links", good: "Added lines, in a diff or as a number, and only those",
  first: "Work that was put first", hotfix: "Hotfixes", bad: "Failed", "bad-ground": "Behind what failed", press: "The filled button", "on-press": "The words on it",
  "hotfix-fill": "Behind the name of a hotfix", "bad-fill": "Behind the name of a stage that failed", rim: "The ring of a dot, where checks haven’t passed yet", "lane-1": "Whose work it is, first of four", "lane-2": "Whose work it is, second of four", "lane-3": "Whose work it is, third of four", "lane-4": "Whose work it is, last of four", used: "What people use now, in the history",
  late: "Slow, but not broken", "late-ground": "Behind what is slow" };

function colors(box) {
  const root = sheet.cssRules[0].style, names = [...root].filter(n => n.startsWith("--") && root.getPropertyValue(n).includes("light-dark("));
  const levels = snapshot().stages.map((s, i) => [`--level-${i}`, `Level of ${s.name}`, ""]);
  box.append(el("div", "swatches", ...[...names.map(n => [n, uses[n.slice(2)] ?? "Not described yet", root.getPropertyValue(n).replace(/^\s*light-dark\((.*)\)$/, "$1")]), ...levels].map(([name, use, value]) => {
    const paint = el("div", "paint", el("i", "light"), el("i", "dark"));
    paint.style.setProperty("--paint", `var(${name})`);
    return el("div", "swatch", paint, el("b", "", name), el("div", "", use), value ? el("code", "", value) : null);
  })));
}

function gaps(box) {
  const lines = [["--near", "Within a line, or from a heading to its list"], ["--beside", "Above and below each line of a list"], ["--between", "Between things in a row"], ["--around", "Around and between boxes"], ["--apart", "Between groups"], ["--far", "Between sections"], ["--indent", "From the edge to the text, with the dot in between"]].map(([name, use]) => {
    const bar = el("i", ""), li = el("li", "", el("code", "", name), bar, el("span", "detail", use));
    Object.assign(li.style, { display: "grid", gridTemplateColumns: "9rem 3.5rem 1fr", alignItems: "center", padding: "var(--beside) 0" });
    Object.assign(bar.style, { width: `var(${name})`, height: "1rem", background: "var(--water)" });
    return li;
  });
  box.append(el("ul", "", ...lines));
  for (const li of lines) li.firstChild.append(`, ${li.children[1].offsetWidth}px`);
}

function sizes(box) {
  const lines = [["#state h2", place("div", "state", el("h2", "", "main is healthy"))], ["h2", el("h2", "", "Needs attention")], ["--text", el("h3", "", "Show delivery dates in the basket")],
    ["--small", el("span", "detail", "waited 2m 30s to land")], ["code", el("code", "", "0001ab12 checkout/basket.go")]].map(([name, node]) => {
    const li = el("li", "", el("code", "", name), node);
    Object.assign(li.style, { display: "flex", alignItems: "baseline", gap: "1.5rem", padding: ".5rem 0" });
    Object.assign(li.firstChild.style, { flex: "none", width: "9rem", color: "var(--quiet)" });
    return li;
  });
  box.append(el("ul", "", ...lines));
  for (const li of lines) li.firstChild.append(`, ${getComputedStyle(li.lastChild.firstElementChild ?? li.lastChild).fontSize}`);
}

const settings = new URLSearchParams(location.search), chosen = { theme: settings.get("theme") ?? "", width: settings.get("width") ?? "" };
const checking = settings.has("check"), faults = [];
// The style sheet of the page knows some ids, such as work.
const idOf = name => `about-${name.toLowerCase().replaceAll(" ", "-")}`;

function example([name, make]) {
  const frames = el("div", "frames"), node = el("figure", "example", name ? el("figcaption", "", name) : null, frames);
  return [node, async () => {
    for (const theme of chosen.theme === "both" ? ["light", "dark"] : [chosen.theme]) {
      const frame = el("div", `frame ${theme}`.trim()), root = frame.attachShadow({ mode: "open" }), box = el("div", "");
      root.adoptedStyleSheets = [...sheets, alone];
      root.append(box);
      // What is above a part on the page isn’t here, so neither is the gap to it.
      box.className = "alone";
      frames.append(frame);
      try {
        const made = await make(box);
        if (made) box.append(made);
        if (checking) faults.push(...faultsOf(box).map(f => `${node.closest("section").id.slice(6)}, ${name || "example"}: ${f}`));
      } catch (err) {
        console.error(name, err);
        faults.push(`${name}: this can’t be drawn: ${err.message}`);
        frame.replaceWith(el("p", "failure", `This can’t be drawn: ${err.message}`));
      }
    }
  }];
}

// People look at one part at a time. The check, and whoever picks Everything, get all of them.
function shown() {
  const all = components.flatMap(([, of]) => of), asked = decodeURIComponent(location.hash.slice(1));
  if (checking || asked === "everything") return all;
  return [all.find(c => idOf(c.name) === asked) ?? all[0]];
}

let drawing = 0;
async function draw() {
  const mine = ++drawing, main = document.querySelector("main");
  document.documentElement.className = [chosen.theme, chosen.width].join(" ").trim();
  for (const b of document.querySelectorAll(".choices button")) b.setAttribute("aria-pressed", String(chosen[b.parentElement.dataset.choice] === b.value));
  const later = [], sections = [];
  for (const c of shown()) {
    const node = el("section", "component", el("h2", "", c.name), el("p", "", c.about ?? "", c.about && c.code ? " " : "", c.code ? el("code", "", c.code) : null));
    node.id = idOf(c.name);
    const examples = el("div", c.narrow ? "examples narrow" : "examples");
    node.append(examples);
    for (const e of c.examples ?? []) {
      const [figure, fill] = example(e);
      examples.append(figure);
      later.push(fill);
    }
    c.draw?.(node);
    sections.push(node);
  }
  main.replaceChildren(...sections);
  for (const a of document.querySelectorAll("nav a[href^='#']")) a.setAttribute("aria-current", String(decodeURIComponent(a.hash) === location.hash || !location.hash && a.hash === `#${sections[0].id}`));
  // One after the other, because the parts of the page share what people look at.
  for (const fill of later) {
    if (mine !== drawing) return;
    await fill();
  }
  document.documentElement.dataset.drawn = mine;
}

colorLevels(document.documentElement, snapshot().stages);
const called = name => name.replace(/[A-Z]/g, c => ` ${c.toLowerCase()}`);
document.querySelector("nav").append(Object.assign(el("a", "", "Everything"), { href: "#everything" }), ...components.flatMap(([title, of]) => [el("h2", "", title), ...of.map(c => Object.assign(el("a", "", c.name), { href: `#${idOf(c.name)}` }))]),
  el("h2", "", "Whole page"), ...Object.keys(states).map(name => Object.assign(el("a", "", called(name).replace(/^./, c => c.toUpperCase())), { href: `whole.html?state=${name}` })));
document.querySelector("header").addEventListener("click", e => {
  const b = e.target.closest(".choices button");
  if (!b) return;
  chosen[b.parentElement.dataset.choice] = b.value;
  const said = String(new URLSearchParams(Object.entries(chosen).filter(([, value]) => value)));
  history.replaceState(null, "", `${location.pathname}${said && `?${said}`}${location.hash}`);
  draw();
});
// On a phone the list of parts is above the one that was picked.
const toPart = () => { if (location.hash) document.querySelector("main").scrollIntoView(); };
await draw();
toPart();
if (checking) {
  const root = sheet.cssRules[0].style, unnamed = [...root].filter(n => n.startsWith("--") && root.getPropertyValue(n).includes("light-dark(") && !uses[n.slice(2)]);
  report([...faults, ...styleFaults([...imported, css]), ...unnamed.map(n => `Repetition: ${n} is a color, and Colors on this page doesn’t say what for`)]);
}
addEventListener("hashchange", async () => {
  await draw();
  toPart();
});
