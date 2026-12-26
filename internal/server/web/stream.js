// Draws the river as a whole: the dots of all work on its water, the names of the stretches
// beside them, and the branch below with its stages.
import { checksText, drawFlow, inOrder, layout, reach } from "./flow.js";
import { sign } from "./groups.js";
import { lanesOf } from "./lanes.js";
import { matcher } from "./lists.js";
import { foldLabels, logLine, rowsOf } from "./log.js";
import { put } from "./parts.js";
import { view } from "./view.js";
import { holder, sizeOf, stretches } from "./work.js";
import { places } from "./workers.js";
import { age, el, plural, since } from "./words.js";

// upperOf lists the stretches above the branch. Where work stops is only there if some did,
// or if people are looking at it.
export function upperOf(data, pieces, shown) {
  if (!data.queue) return [];
  const upper = stretches(data, pieces).filter(s => !(s.side || s.batches) || s.pieces.length || s.key === shown);
  // The workers run the checks, so they are shown with them.
  const checking = upper.find(s => s.key === "checking"), machines = places(data, shown);
  if (machines) Object.assign(checking, { places: machines.nodes, least: 42 + machines.tall + (checking.note ? 17 : 0) });
  // One without work takes a row, so that a quiet river is short. If nothing can land, each says so.
  if (!data.queue.stopped && !data.queue.error && !data.queue.pause?.landing) for (const s of upper) if (!s.side && !s.batches && !s.pieces.length && !s.places) s.folded = true;
  return upper;
}

const title = b => el("b", "", b.name, el("span", "number", ` ${b.pieces.length}${b.elapsed ? ` · ${b.elapsed}` : ""}`));

// head says whose lane is below it. Its number and color are those in the list.
const named = c => c.width > 48;
function head(c) {
  const node = el("button", "lane", named(c) ? el("span", "detail", c.name) : null, sign(c.number ?? "+", c.color));
  node.type = "button";
  node.title = c.name;
  node.setAttribute("aria-label", `${c.name}, ${plural(c.of.length, "piece")} of work`);
  node.dataset.lane = c.key;
  node.dataset.key = `lane ${c.key || c.name}`;
  node.setAttribute("aria-pressed", String(c.key !== "" && view.open.has(c.key)));
  Object.assign(node.style, { left: `${c.left}px`, width: `${c.width}px` });
  return node;
}

function band(b) {
  const node = el("button", b.bad ? "band bad" : "band", title(b), b.note && !b.folded ? el("span", "detail", b.note) : null, ...b.places ?? []);
  if (b.batches) {
    node.classList.add("batches");
    b.batches.forEach(({ text, bad }, i) => {
      const label = el("span", bad ? "detail trouble" : "detail", text);
      label.style.top = `${b.centers[i]}px`;
      node.append(label);
    });
  }
  node.type = "button";
  node.dataset.key = node.dataset.show = b.key;
  if (b.pieces.length) node.setAttribute("aria-label", `${[...node.children].map(n => n.textContent).join(". ")}. Use left and right arrows to choose a branch.`);
  node.style.height = `${b.height}px`;
  node.setAttribute("aria-pressed", String(b.key === view.show && !matcher(view.find)));
  return node;
}

// drawStream draws it all in the nodes that it is given, and returns where everything is.
// Chosen is what people look at, spotted the line that an event points to, and lit says which
// dots stand out, if not all do. Lanes split the river, and their names go in heads.
export function drawStream({ flow, dots, bands, log: lines, heads }, data, upper, log, { chosen, spotted, lit, lanes } = {}) {
  // The heading can wrap. Measure it in the same column before aligning
  // each batch label with the center of its own block of dots.
  const groups = upper.filter(b => b.batches);
  if (groups.length) {
    const probe = el("div", "band batches", ...groups.map(title));
    probe.style.visibility = "hidden";
    bands.append(probe);
    groups.forEach((b, i) => { b.heading = probe.children[i].offsetHeight; });
    probe.remove();
  }
  const plan = layout(flow.clientWidth, upper, { top: bands.offsetTop, lanes });
  if (heads) {
    put(heads, plan.columns.map(head));
    heads.parentNode.classList.toggle("named", plan.columns.some(named));
  }
  bands.style.paddingBottom = `${plan.tail}px`;
  // With no work, notices or worker slots, all three controls fit on one line on a phone.
  plan.compact = matchMedia("(max-width: 899px)").matches && upper.length > 0 && upper.every(b => b.folded);
  bands.classList.toggle("compact", plan.compact);
  put(bands, plan.bands.map(band));
  plan.lanes = inOrder(lanesOf(data).filter(l => log.some(line => line.labels?.some(o => o.key === `next ${l.name}`))));
  // Labels get about a third of the width, so that the titles keep the rest.
  const room = Math.min(lines.clientWidth * .36, 200), wide = measureIn(lines);
  log = log.map(line => line.labels ? { ...line, folded: view.open.has("labels") ? [] : foldLabels(line.labels, wide, room, chosen), all: view.open.has("labels") && foldLabels(line.labels, wide, room).length > 0 } : line);
  // What is at a commit already is above what is on its way there.
  for (const lane of plan.lanes) lane.down += rowsOf(log.find(line => line.labels?.some(o => o.key === `next ${lane.name}`)));
  lines.style.setProperty("--more", Math.max(0, plan.lanes.length - 1) + (log.some(l => l.side) ? 1 : 0));
  put(lines, log.map(line => logLine(line, chosen, line.key === spotted?.key, plan.lanes)));
  // The labels are left of the lines, so the longest says where those run.
  plan.gutter = Math.max(0, ...[...lines.querySelectorAll(".here, .tags .next")].map(b => b.offsetWidth - reach(plan.lanes[b.dataset.lane] ?? { out: 0 })));
  lines.style.setProperty("--gutter", `${plan.gutter}px`);
  // How high a line is depends on its text.
  plan.log = log.map((line, i) => ({ ...line, y: lines.offsetTop + lines.children[i].offsetTop, height: lines.children[i].offsetHeight }));
  drawFlow(dots, plan, lit, view.track, view.me);
  return plan;
}

// measureIn returns how wide a label with some words is in a place, without drawing it there.
let pen;
function measureIn(place) {
  const style = getComputedStyle(place), size = parseFloat(style.getPropertyValue("--label")) * parseFloat(getComputedStyle(document.documentElement).fontSize);
  pen ??= document.createElement("canvas").getContext("2d");
  pen.font = `700 ${size}px ${style.fontFamily}`;
  return words => Math.min(128, pen.measureText(words).width + 8);
}

// tipOf says what a dot is.
export function tipOf(dot, plan) {
  const p = dot.piece, held = holder(p.group ?? [p]), band = plan.bands.find(b => b.key === dot.band);
  return [el("b", "", p.title), el("span", "", [`${p.author}, ${age(since(p.at))} ago`, p.mends, p.putFirst, p.madeWay, p.trouble, p.group || p.stack ? `stack of ${sizeOf(p.group ?? [p])}${held ? `, ${held.why}` : ""}` : "", checksText(p), p.lines ? `${plural(p.lines, "line")} changed` : "", band.name, band.note].filter(Boolean).join(" · "))];
}
