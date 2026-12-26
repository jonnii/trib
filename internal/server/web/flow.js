import { personOf } from "./words.js";

// Draws the river of all work: a dot for each piece, on water that is as wide as the work
// in it. It narrows into the branch, which runs down beside the lines of log.js.
//
// A dot is hollow until its work is handed over, and larger if it changes more. The ring
// around it fills up with the checks that passed. Red with a cross is work that failed or
// that conflicts, and nothing else is red. What people put first and
// hotfixes have colors of their own, and a hotfix that was put first has both.
// Dots are as close as rings allow.
const step = 18, sizes = [3, 4.25, 5.5], ring = 2.25, thick = 1.5, gap = 8, trunk = 4, folded = 30, laneAt = 15, apart = 14, stacked = 28, bend = 24;
// Changes of up to this many lines are small, and up to that many middling.
const small = 50, middling = 400;
const mostFar = 8;
const inks = { draft: ["--hollow"], review: ["--ink", true], back: ["--ink", true], aside: ["--ink", true], held: ["--water"], ready: ["--water", true], checking: ["--water", true] };

const svgNode = (tag, attributes) => {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  return node;
};

// dotsOf returns the dots of a piece of work: one, or one for each pull request that lands
// with it. The last has the name of the work itself.
function dotsOf(piece) {
  const before = (piece.stack?.members ?? []).slice(0, -1).map(m => ({ piece, name: `${piece.name} ${m.branch}`, look: { ...piece, lines: 0, ring: null, trouble: "" } }));
  return [...before, { piece, name: piece.name, look: piece }].map((dot, i, all) => ({ ...dot, below: i ? all[i - 1].name : piece.below?.name }));
}

// rowsOf splits work into rows of dots. A stack that fits on one row isn't broken up.
function rowsOf(pieces, per) {
  const rows = [[]], block = pieces.flatMap(dotsOf);
  for (let i = 0; i < block.length;) {
    let end = i + 1;
    while (block[end] && (block[end].piece === block[i].piece || block[end].piece.group && block[end].piece.group === block[i].piece.group)) end++;
    const some = block.slice(i, end);
    i = end;
    if (some.length <= per && rows.at(-1).length + some.length > per) rows.push([]);
    for (const dot of some) {
      if (rows.at(-1).length === per) rows.push([]);
      rows.at(-1).push(dot);
    }
  }
  return rows.filter(r => r.length);
}

// tiesOf joins each dot to the one that it builds on, wherever that is.
function tiesOf(dots, batches) {
  const at = new Map(dots.map(d => [d.name, d]));
  return dots.flatMap(b => {
    const a = at.get(b.below);
    if (!a || a === b) return [];
    const beside = a.y === b.y && Math.abs(a.x - b.x) <= step, mid = (a.y + b.y) / 2;
    let d = a.y === b.y ? beside ? `M${a.x} ${a.y}H${b.x}` : `M${a.x} ${a.y}Q${(a.x + b.x) / 2} ${a.y - 15} ${b.x} ${b.y}` : `M${a.x} ${a.y}C${a.x} ${mid} ${b.x} ${mid} ${b.x} ${b.y}`;
    // A stack can skip entire batches. Route its line around those dots,
    // or an unrelated batch in the middle looks like part of the stack.
    // In a lane, only what is in that lane is in the way.
    const between = batches.filter(row => (row.lane == null || row.lane === a.lane && row.lane === b.lane) && row.y > Math.min(a.y, b.y) && row.y < Math.max(a.y, b.y));
    if (between.length) {
      const x = Math.min(Math.max(...between.map(row => row.right)) + gap, ...between.map(row => row.most ?? Infinity));
      const [top, bottom] = a.y < b.y ? [a, b] : [b, a];
      const enter = between[0].y - step / 2, leave = between.at(-1).y + step / 2;
      d = `M${top.x} ${top.y}C${top.x} ${enter} ${x} ${top.y} ${x} ${enter}V${leave}C${x} ${bottom.y} ${bottom.x} ${leave} ${bottom.x} ${bottom.y}`;
    }
    return [{ d, a: a.piece, b: b.piece, far: a.band !== b.band }];
  });
}

// Lanes end this far above where the river narrows. Trib checks and lands work of several groups
// together, so from there on it is in one place, and only its color says whose it is.
const mouth = 30, crowded = 12, together = ["aside", "ahead", "recovery", "checking"];

// columnsOf gives each lane its part of the river. One that a lot of work shares is wider.
function columnsOf(lanes, left, room) {
  const last = lanes.at(-1), each = room / (last.wide && last.of.length > crowded ? 8 : lanes.length);
  return lanes.map((l, i) => ({ ...l, left: left + i * each, width: l.wide ? room - i * each : each }));
}

// layout says how high each stretch is and where its dots go, in a river of this width that starts
// this far down. As far as lanes go, the river is as wide as it can be, and each dot is in its lane.
export function layout(width, bands, { top = 0, lanes = [] } = {}) {
  const label = width > 400 ? 156 : 134, room = width - label - 8, middle = label + room / 2, dots = [], batches = [];
  const columns = lanes.length ? columnsOf(lanes, label, room) : [], split = b => columns.length > 0 && !together.includes(b.key);
  const colors = new Map(lanes.flatMap(l => l.of.map(p => [p, l.color])));
  let y = top;
  const placed = bands.map((b, i) => {
    if (split(b)) return inLanes(b, bands[i + 1]);
    const left = b.side ? middle + 26 : label + 10, per = Math.max(1, Math.floor((b.side ? label + room - left - 2 : room - 20) / step));
    const blocks = b.blocks.map(block => rowsOf(block, per)), lines = blocks.reduce((n, rows) => n + rows.length, 0);
    // Leave room for the heading above a column of batch labels.
    const heading = b.heading ?? 0;
    const tall = Math.max(0, lines * step + (b.blocks.length - 1) * gap), height = b.folded ? folded : Math.max(b.least ?? 56, heading + tall + 26);
    let at = y + (height + heading - tall) / 2 + step / 2, widest = 0;
    const centers = [];
    for (const rows of blocks) {
      centers.push(at - y + (rows.length - 1) * step / 2);
      for (const line of rows) {
        const start = b.side ? left + step / 2 : middle - (line.length - 1) * step / 2;
        if (b.batches) batches.push({ y: at, right: start + (line.length - .5) * step });
        widest = Math.max(widest, line.length * step);
        line.forEach((dot, j) => dots.push({ ...dot, band: b.key, x: start + j * step, y: at, pool: b.bad ? "--bad-ground" : "--shoal" }));
        at += step;
      }
      at += gap;
    }
    const band = { ...b, y, height, left, tall, widest, centers, half: b.folded ? 6 : b.side ? 11 : Math.max(11, widest / 2 + 9) };
    y += height;
    return band;
  });
  for (const dot of dots) dot.color = colors.get(dot.piece);
  const last = placed.findLast(b => b.ends);
  // If nothing is below the lanes, the river goes on for a bit so that they can end.
  const tail = last && last === placed.at(-1) ? mouth : 0;
  return { bands: placed, columns, dots, ties: tiesOf(dots, batches), middle, height: y + tail, tail, ends: last?.ends };

  // inLanes places the dots of a stretch. Blocks stay apart from each other, across all lanes.
  function inLanes(b, next) {
    const heading = b.heading ?? 0;
    const blocks = b.blocks.map(block => columns.map(c => rowsOf(block.filter(p => c.of.includes(p)), Math.max(1, Math.floor((c.width - (c.wide ? 14 : 4)) / step))))), high = blocks.map(block => Math.max(1, ...block.map(rows => rows.length)));
    const tall = blocks.length ? high.reduce((n, h) => n + h, 0) * step + (blocks.length - 1) * gap : 0, height = b.folded ? folded : Math.max(b.least ?? 56, heading + tall + 26);
    let at = y + (height + heading - tall) / 2 + step / 2;
    const centers = [];
    blocks.forEach((block, n) => {
      centers.push(at - y + (high[n] - 1) * step / 2);
      block.forEach((rows, i) => rows.forEach((line, k) => {
        batches.push({ lane: i, y: at + k * step, right: columns[i].left + (columns[i].width + line.length * step) / 2, most: columns[i].left + columns[i].width - 3 });
        const start = columns[i].left + (columns[i].width - (line.length - 1) * step) / 2;
        line.forEach((dot, j) => dots.push({ ...dot, lane: i, band: b.key, x: start + j * step, y: at + k * step, pool: b.bad ? "--bad-ground" : "--shoal" }));
      }));
      at += high[n] * step + gap;
    });
    const band = { ...b, side: false, y, height: height + (next && !split(next) ? mouth : 0), tall, centers, half: room / 2, ends: y + height };
    y += band.height;
    return band;
  }
}

// banks draws the water, as wide as the dots on it.
function banks({ bands, middle: x, height, ends }) {
  const inset = b => b.folded ? 4 : 8, edge = [...bands.map(b => [b.y + inset(b), b.ends && b.ends === ends ? ends : b.y + b.height - inset(b), b.half]), [height, height, trunk]];
  const bend = (from, to, y1, y2) => `C${from} ${(y1 + y2) / 2} ${to} ${(y1 + y2) / 2} ${to} ${y2}`;
  let right = "", left = "";
  edge.forEach(([top, bottom, half], i) => {
    const next = edge[i + 1], before = edge[i - 1];
    right += `V${bottom}` + (next ? bend(x + half, x + next[2], bottom, next[0]) : "");
    left = (i ? `V${top}` : `V${top + 10}`) + (before ? bend(x - half, x - before[2], top, before[1]) : "") + left;
  });
  const [top, , half] = edge[0], round = Math.min(10, half);
  return `M${x} ${top}H${x + half - round}q${round} 0 ${round} 10${right}H${x - trunk}${left}Q${x - half} ${top} ${x - half + round} ${top}Z`;
}

const drawn = new WeakMap(); // the dots of each river, by piece

// inOrder says which line runs where, from the left. The higher up a stage leaves the branch,
// the closer to it its line runs, so none cross. Lines that go to the same commit have their
// labels below each other.
export function inOrder(lanes) {
  const from = l => l.from ?? Infinity, sorted = lanes.toSorted((a, b) => from(b) - from(a));
  return sorted.map((lane, out) => ({ ...lane, out, down: sorted.slice(out + 1).filter(l => l.to === lane.to).length }));
}

// reach says how far the label of a line can go to the right before the log needs a gutter.
export const reach = lane => laneAt + apart * lane.out - 9;

// branchOf says where the branch runs. The lines of stages that are under way are left of it,
// and there is always room for one, so that the page rarely moves.
const branchOf = plan => plan.gutter + laneAt + 16 + apart * Math.max(0, plan.lanes.length - 1);

const still = matchMedia("(prefers-reduced-motion: reduce)");

// drawFlow draws a layout. Dots move to where they are now, and those that are gone run
// into the branch. Lit says which ones stand out, if not all do, and track is the one that
// people follow. The work of me has a rim.
export function drawFlow(svg, plan, lit, track, me) {
  const { bands, dots, ties, middle, log } = plan, branchAt = branchOf(plan), sideAt = branchAt + 16, water = [], commits = log.filter(l => !l.nowhere && !l.side);
  const spot = l => l.y + (l.labels ? 22 : 13), head = spot(commits[0]);
  const flow = (d, stroke, width, more) => water.push(svgNode("path", { d, fill: "none", stroke, "stroke-width": width, ...more }));
  if (bands.length && !plan.compact) {
    water.push(svgNode("path", { d: banks(plan), fill: "var(--shoal)" }));
    if (plan.columns.length) {
      const left = plan.columns[0].left, right = 2 * middle - left;
      for (const b of bands.filter(b => b.bad)) for (const c of plan.columns.filter((_, i) => dots.some(d => d.band === b.key && d.lane === i)))
        water.push(svgNode("rect", { x: c.left + 4, y: b.y + 6, width: c.width - 8, height: b.height - 12, rx: 8, fill: "var(--bad-ground)" }));
      for (const c of plan.columns.slice(1)) flow(`M${c.left} ${bands[0].y}V${plan.ends}`, "var(--ground)", 2);
      for (const b of bands.slice(1).filter(b => b.ends)) flow(`M${left} ${b.y}H${right}`, "var(--ground)", 2, { "stroke-dasharray": "2 4" });
    }
    // It is level above the first labels, not behind them.
    const y = plan.height - 1, end = spot(log[0]) - 12, half = (y + end) / 2;
    flow(`M${middle} ${y}C${middle} ${half + 4} ${branchAt} ${half - 8} ${branchAt} ${end}V${head}`, "var(--shoal)", 2 * trunk);
  }
  const colorOf = l => l.water === "bad" ? "var(--bad)" : l.level < 0 ? "var(--new)" : `var(--level-${l.level})`;
  commits.forEach((l, i) => {
    const y = spot(l), last = i === commits.length - 1, d = `M${branchAt} ${y}V${last ? y + 26 : spot(commits[i + 1])}`;
    // Below the last stage the branch goes on, but there is nothing to say about it.
    flow(d, colorOf(l), last ? 3 : 2 * trunk, last ? { "stroke-dasharray": "3 5" } : {});
  });
  // A hotfix leaves the branch where the environment was, and comes back to it if it can.
  for (const line of new Set(log.filter(l => l.fix).map(l => l.line))) {
    const on = log.filter(l => l.line === line), at = i => spot(commits.find(l => i >= l.from && i <= l.to)), landed = on.filter(l => !l.fix.pending);
    const up = (from, to, more) => flow(`M${sideAt} ${from}V${to + 26}C${sideAt} ${to + 10} ${branchAt} ${to + 18} ${branchAt} ${to}`, "var(--hotfix)", 3, more);
    const top = spot(landed[0] ?? on[0]), dotted = { "stroke-dasharray": "1.5 5", "stroke-linecap": "round" };
    flow(`M${branchAt} ${at(line.base)}C${branchAt} ${at(line.base) - 16} ${sideAt} ${at(line.base) - 12} ${sideAt} ${at(line.base) - 28}V${top}`, "var(--hotfix)", 3, landed.length ? {} : dotted);
    if (landed.length && landed[0] !== on[0]) flow(`M${sideAt} ${top}V${spot(on[0])}`, "var(--hotfix)", 3, dotted);
    if (line.to != null) up(top, at(line.to), {});
    else if (line.coming && line.base) up(top, head, dotted);
    for (const l of on) water.push(svgNode("circle", { cx: sideAt, cy: spot(l), r: l.fix.runs ? 7 : 5, fill: "var(--ground)", stroke: l.fix.bad ? "var(--bad)" : "var(--hotfix)", "stroke-width": l.fix.runs ? 3 : 2.5 }));
  }
  for (const l of log.filter(l => l.side && !l.fix)) {
    flow(`M${branchAt} ${head}C${branchAt} ${spot(l) - 8} ${sideAt} ${head + 12} ${sideAt} ${spot(l)}`, "var(--bad)", 3);
    water.push(svgNode("circle", { cx: sideAt, cy: spot(l), r: 5, fill: "var(--ground)", stroke: "var(--bad)", "stroke-width": 2.5 }));
  }
  for (const lane of plan.lanes) water.push(...laneNodes(lane, plan.lanes, plan.gutter + laneAt + apart * lane.out, branchAt, commits, spot));
  for (const l of commits) {
    if (l.more) flow(`M${branchAt} ${spot(l) - 7}v14`, "var(--ground)", 3, { "stroke-dasharray": "3 2.5" });
    else water.push(svgNode("circle", { cx: branchAt, cy: spot(l), r: l.labels ? 7 : 4.5, fill: "var(--ground)", stroke: l.fixes?.length ? "var(--hotfix)" : colorOf(l), "stroke-width": l.labels ? 3 : 2 }));
  }
  for (const b of bands.filter(b => b.side && b.widest)) {
    const fill = b.bad ? "var(--bad-ground)" : "var(--shoal)", y = b.y + b.height / 2, tall = b.tall + 12;
    water.push(svgNode("path", { d: `M${middle} ${y}H${b.left + 6}`, stroke: fill, "stroke-width": 9 }),
      svgNode("rect", { x: b.left - 3, y: y - tall / 2, width: b.widest + 6, height: tall, rx: 10, fill }));
  }

  let [wet, joints, top] = svg.children;
  if (!wet) svg.append(wet = svgNode("g", {}), joints = svgNode("g", {}), top = svgNode("g", {}));
  // Only touch the water if it changed, or what moves would start over.
  if (water.length !== wet.childNodes.length || water.some((n, i) => !n.isEqualNode(wet.childNodes[i]))) wet.replaceChildren(...water);

  // With many stacks across the river, only the one that people look at is joined all the way.
  const many = ties.filter(t => t.far).length > mostFar;
  joints.replaceChildren(...ties.map(t => {
    const on = lit != null && lit(t.a) && lit(t.b);
    return t.node = svgNode("path", { class: `tie${t.far ? many ? " far many" : " far" : ""}${on ? " on" : lit ? " dim" : ""}`, d: t.d });
  }));

  const known = drawn.get(svg) ?? new Map(), first = !drawn.has(svg), gone = new Map(known);
  drawn.set(svg, known);
  for (const point of dots) {
    const { piece, name, look, x, y, pool, color } = point;
    let mark = known.get(name);
    gone.delete(name);
    if (!mark) {
      known.set(name, mark = markNode());
      top.append(mark);
      if (!first) { // it comes in from upstream
        mark.style.transform = `translate(${x}px, -12px)`;
        mark.getBoundingClientRect();
      }
    }
    point.node = mark;
    drawMark(mark, look, color);
    mark.style.transform = `translate(${x}px, ${y}px)`;
    mark.style.setProperty("--pool", `var(${pool})`);
    mark.classList.toggle("dim", piece.name !== track && lit != null && !lit(piece));
    mark.classList.toggle("tracked", name === track);
    mark.classList.toggle("mine", Boolean(me) && personOf(piece) === me);
  }
  for (const [name, mark] of gone) {
    known.delete(name);
    mark.style.transform = `translate(${branchAt}px, ${head}px)`;
    setTimeout(() => mark.remove(), 900);
  }
}

// pathOf says how the line of a stage that is under way runs, from where it leaves the branch to
// the commit that it is on its way to, and where its label is. If a line closer to the branch goes
// there too, this one runs into it above its own label. What failed didn't get there, so it stops
// at its label. At says how far down a commit is.
export function pathOf(lane, lanes, x, branchAt, at) {
  const { from, to, out, down } = lane, failed = lane.how === "failed", goal = at(to), label = goal + stacked * down;
  const start = from == null ? label + bend : at(from), up = Math.sign((failed ? label : goal) - start);
  const next = up < 0 && lanes.find(l => l.out > out && l.to === to && l.how !== "failed" && (l.from == null || l.from > to));
  // Neighbors can be closer together than two whole bends.
  const turn = failed ? bend : Math.min(bend, Math.abs(goal - start) / 2);
  const leave = from == null ? `M${x} ${start}` : `M${branchAt} ${start}C${branchAt} ${start + turn * .55 * up} ${x} ${start + turn * .4 * up} ${x} ${start + turn * up}`;
  const join = (to, y, by) => `V${y - by * up}C${x} ${y - by * .4 * up} ${to} ${y - by * .55 * up} ${to} ${y}`;
  const end = failed ? `V${label}` : next ? join(x + apart * (next.out - out), Math.max(label - 16, goal + bend), apart) : join(branchAt, goal, turn);
  return { d: leave + end, label, up };
}

// laneNodes draws that line. Only what is running now is hatched, and the hatching moves the way
// that the stage does.
function laneNodes(lane, lanes, x, branchAt, commits, spot) {
  const { level, how } = lane, failed = how === "failed", color = failed ? "var(--bad)" : "var(--water)";
  const { d, label, up } = pathOf(lane, lanes, x, branchAt, i => spot(commits.find(l => i >= l.from && i <= l.to)));
  const line = (stroke, width, more) => svgNode("path", { d, fill: "none", stroke, "stroke-width": width, ...more });
  const nodes = [];
  if (how === "moving") {
    const hatch = svgNode("pattern", { id: `hatch-${level}`, width: 6, height: 6, patternUnits: "userSpaceOnUse", patternTransform: "rotate(45)" });
    hatch.append(svgNode("rect", { width: 6, height: 6, fill: "var(--ground)" }), svgNode("rect", { width: 6, height: 3, fill: color }));
    if (!still.matches) hatch.append(svgNode("animateTransform", { attributeName: "patternTransform", type: "translate", additive: "sum", from: "0 0", to: `0 ${6 * up}`, dur: "1.2s", repeatCount: "indefinite" }));
    nodes.push(hatch, line(color, 2 * trunk + 1), line(`url(#hatch-${level})`, 2 * trunk - 1));
  } else nodes.push(line(color, 2.5, failed ? {} : { "stroke-dasharray": "1.5 5", "stroke-linecap": "round" }));
  if (failed) nodes.push(svgNode("circle", { cx: x, cy: label, r: 5.5, fill: color, stroke: color, "stroke-width": 2.5 }),
    svgNode("path", { d: `M${x - 2.5} ${label - 2.5}l5 5m0 -5l-5 5`, stroke: "light-dark(#fff, #191919)", "stroke-width": 1.75, "stroke-linecap": "round" }));
  return nodes;
}

export const checksText = p => p.ring ? `${p.ring.passed} of ${p.ring.of} checks passed` : "";

function markNode() {
  const g = svgNode("g", { class: "pip" });
  g.append(svgNode("circle", { class: "track" }), svgNode("circle", { class: "core" }), svgNode("circle", { class: "ring", pathLength: 1 }), svgNode("path", { class: "cross" }));
  return g;
}

// drawMark draws a dot. The color is that of its lane. What failed, a hotfix and what people put
// first keep their own, and the ring is blue for all that is on its way.
function drawMark(mark, piece, color) {
  const [track, core, done, cross] = mark.children, own = color && !piece.trouble && !piece.mends && !piece.first, [ink, full] = piece.trouble ? ["--bad", true] : piece.mends ? ["--hotfix", inks[piece.state][1]] : piece.first ? ["--first", inks[piece.state][1]]  : own ? [`--lane-${color}`, inks[piece.state][1]] : inks[piece.state];
  const lines = piece.lines ?? 0, size = sizes[lines <= small ? 0 : lines <= middling ? 1 : 2], r = piece.trouble ? Math.max(size, sizes[1]) : size;
  const set = (node, attributes) => {
    for (const [name, value] of Object.entries(attributes)) if (node.getAttribute(name) !== String(value)) node.setAttribute(name, value);
  };
  mark.classList.toggle("both", Boolean(piece.mends && piece.first && !piece.trouble));
  mark.style.color = `var(${ink})`;
  mark.style.setProperty("--turn", own ? "var(--water)" : "currentColor");
  set(core, { r: full ? r : r - .75, fill: full ? "currentColor" : "var(--ground)", stroke: full ? "none" : "currentColor", "stroke-dasharray": piece.dormant ? "1.5 2" : "none" });
  const around = { r: r + ring, "stroke-width": thick, visibility: piece.ring ? "visible" : "hidden" }, share = piece.ring ? piece.ring.passed / piece.ring.of : 0;
  set(track, around);
  // A dash of no length would still be a point.
  set(done, { ...around, "stroke-dasharray": `${share} 2`, visibility: share ? "visible" : "hidden" });
  const c = r * .45;
  set(cross, { d: `M${-c} ${-c}L${c} ${c}M${c} ${-c}L${-c} ${c}`, visibility: piece.trouble ? "visible" : "hidden" });
}

// dot draws a piece of work by itself.
export function dot(piece) {
  const mark = markNode();
  drawMark(mark, piece);
  mark.style.setProperty("--pool", "var(--ground)");
  return mark;
}
