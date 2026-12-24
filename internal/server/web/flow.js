// Draws the river of all work: a dot for each piece, on water that is as wide as the work
// in it. It narrows into the branch, which runs down beside the lines of log.js.
//
// A dot is hollow until its work is handed over, and larger if it changes more. The ring
// around it fills up with the checks that passed. Red with a cross is work that failed or
// that conflicts, and nothing else is red.
import { el } from "./words.js";

const trunk = 4, branchAt = 15, sideAt = 31, bank = 14, pad = 14;
// With names, each piece has a row of its own. Without, they are as close as rings allow.
const roomy = { row: 26, cores: [3.5, 5, 6.5], ring: 3, line: 2 }, tight = { row: 16, cores: [2.5, 3.5, 4.5], ring: 2.25, line: 1.5 };
const between = 8;
// A stretch has names if this few are in it, or in the whole river and in it.
const few = 5, fewInAll = 16, fewOfThose = 12;
// Changes of up to this many lines are small, and up to that many middling.
const small = 50, middling = 400;
const inks = { draft: ["--hollow"], review: ["--ink", true], back: ["--ink", true], held: ["--water"], ready: ["--water", true], checking: ["--deep", true] };

const svgNode = (tag, attributes) => {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  return node;
};

const kept = new Map(); // how each stretch was laid out last

// layout says how high each stretch is and where its dots go, in a river of this width.
// Stretches keep their height and their names for one piece more or less than that needs,
// so that the page doesn't jump whenever work comes and goes.
export function layout(width, bands) {
  const label = width > 400 ? 156 : 130, axis = label + bank, dots = [], ties = [];
  const all = bands.reduce((n, b) => n + b.pieces.length, 0);
  let y = 0;
  const placed = bands.map(b => {
    const was = kept.get(b.key), n = b.pieces.length, slack = was?.named ? 1 : 0;
    const named = n <= few + slack || all <= fewInAll + slack && n <= fewOfThose + slack, { row } = named ? roomy : tight;
    const left = axis + (b.side ? 30 : 0), per = named ? 1 : Math.max(1, Math.floor((width - left - 14) / row) + 1);
    const lines = b.blocks.reduce((n, block) => n + Math.ceil(block.length / per), 0);
    const kindly = was?.named === named ? Math.max(lines, Math.min(was.lines, lines + 1)) : lines;
    kept.set(b.key, { named, lines: kindly });
    const tall = kindly * row + Math.max(0, b.blocks.length - 1) * between, height = Math.max(56, tall + 2 * pad);
    let at = y + (height - tall) / 2 + row / 2, widest = 0;
    const top = at;
    for (const block of b.blocks) {
      for (let i = 0; i < block.length; i += per) {
        const line = block.slice(i, i + per);
        widest = Math.max(widest, (line.length - 1) * row);
        line.forEach((piece, j) => {
          dots.push({ piece, x: left + j * row, y: at, named, band: b.key, pool: b.bad ? "--bad-ground" : "--shoal" });
          if (j && piece.below === line[j - 1]) ties.push(`M${left + (j - 1) * row} ${at}h${row}`);
          if (named && i && piece.below === block[i - 1]) ties.push(`M${left} ${at - row}v${row}`);
        });
        at += row;
      }
      at += between;
    }
    const band = { ...b, y, height, left, top, bottom: Math.max(top, at - row - between), widest, right: b.side ? bank : bank + widest };
    y += height;
    return band;
  });
  return { bands: placed, dots, ties, middle: axis, width, height: y };
}

// banks draws the water. Its left side is straight, and the right one goes around the dots.
function banks({ bands, middle: x, height }) {
  const edge = [...bands.map(b => [b.y + 8, b.y + b.height - 8, b.right]), [height, height, trunk]];
  const [top, , first] = edge[0], low = edge.at(-2)[1];
  const bend = (from, to, y1, y2) => `C${from} ${(y1 + y2) / 2} ${to} ${(y1 + y2) / 2} ${to} ${y2}`;
  const right = edge.map(([, bottom, r], i) => `V${bottom}` + (edge[i + 1] ? bend(x + r, x + edge[i + 1][2], bottom, edge[i + 1][0]) : "")).join("");
  return `M${x} ${top}H${x + first - 10}q10 0 10 10${right}H${x - trunk}${bend(x - trunk, x - bank, height, low)}V${top + 10}q0 -10 10 -10Z`;
}

const drawn = new WeakMap(); // the dots of each river and their names, by piece

// drawFlow draws a layout. Dots move to where they are now, and those that are gone run
// into the branch. Lit says which ones stand out, if not all do, and track is the one that
// people follow. Names is where those go, and picked says whether a piece is what they look at.
export function drawFlow(svg, names, plan, lit, picked, track) {
  const { bands, dots, ties, middle, log } = plan, water = [], commits = log.filter(l => !l.nowhere && !l.side);
  const spot = l => l.y + (l.labels || l.side ? 22 : l.height / 2), head = spot(log[0]);
  const flow = (d, stroke, width, more) => water.push(svgNode("path", { d, fill: "none", stroke, "stroke-width": width, ...more }));
  if (bands.length) {
    water.push(svgNode("path", { d: banks(plan), fill: "var(--shoal)" }));
    // It is level above the first labels, not behind them.
    const y = plan.height - 1, end = head - 12, half = (y + end) / 2;
    flow(`M${middle} ${y}C${middle} ${half + 4} ${branchAt} ${half - 8} ${branchAt} ${end}V${head}`, "var(--shoal)", 2 * trunk);
  }
  const colorOf = l => l.water === "bad" ? "var(--bad)" : l.level < 0 ? "var(--new)" : `var(--level-${l.level})`;
  commits.forEach((l, i) => {
    const y = spot(l), last = i === commits.length - 1, d = `M${branchAt} ${y}V${last ? y + 26 : spot(commits[i + 1])}`;
    // Below the last stage the branch goes on, but there is nothing to say about it.
    flow(d, colorOf(l), last ? 3 : 2 * trunk, last ? { "stroke-dasharray": "3 5" } : {});
    if (l.water === "moving") flow(d, "var(--water)", 2 * trunk, { "stroke-dasharray": "7 7", class: "moving" });
  });
  for (const l of log.filter(l => l.side)) {
    flow(`M${branchAt} ${head}C${branchAt} ${spot(l) - 8} ${sideAt} ${head + 12} ${sideAt} ${spot(l)}`, "var(--bad)", 3);
    water.push(svgNode("circle", { cx: sideAt, cy: spot(l), r: 5, fill: "var(--ground)", stroke: "var(--bad)", "stroke-width": 2.5 }));
  }
  for (const l of commits) {
    if (l.more) flow(`M${branchAt} ${spot(l) - 7}v14`, "var(--ground)", 3, { "stroke-dasharray": "3 2.5" });
    else water.push(svgNode("circle", { cx: branchAt, cy: spot(l), r: l.labels ? 7 : 4.5, fill: "var(--ground)", stroke: colorOf(l), "stroke-width": l.labels ? 3 : 2 }));
  }
  for (const b of bands.filter(b => b.side && b.pieces.length)) {
    const fill = b.bad ? "var(--bad-ground)" : "var(--shoal)";
    water.push(svgNode("path", { d: `M${middle} ${b.top}H${b.left}`, stroke: fill, "stroke-width": 9 }),
      svgNode("rect", { x: b.left - 13, y: b.top - 13, width: b.widest + 26, height: b.bottom - b.top + 26, rx: 12, fill }));
  }
  if (ties.length) water.push(svgNode("path", { d: ties.join(""), stroke: "var(--hollow)", "stroke-width": 2, opacity: lit ? .16 : 1 }));

  let [wet, top] = svg.children;
  if (!wet) svg.append(wet = svgNode("g", {}), top = svgNode("g", {}));
  // Only touch the water if it changed, or what moves would start over.
  if (water.length !== wet.childNodes.length || water.some((n, i) => !n.isEqualNode(wet.childNodes[i]))) wet.replaceChildren(...water);

  const known = drawn.get(svg) ?? new Map(), first = !drawn.has(svg), gone = new Map(known);
  drawn.set(svg, known);
  for (const point of dots) {
    const { piece, x, y, named, band, pool } = point;
    let shown = known.get(piece.name);
    gone.delete(piece.name);
    if (!shown) {
      known.set(piece.name, shown = { mark: markNode(), name: null });
      top.append(shown.mark);
      if (!first) { // it comes in from upstream
        shown.mark.style.transform = `translate(${x}px, -12px)`;
        shown.mark.getBoundingClientRect();
      }
    }
    point.node = shown.mark;
    const dim = piece.name !== track && lit != null && !lit(piece);
    drawMark(shown.mark, piece, named ? roomy : tight);
    shown.mark.style.transform = `translate(${x}px, ${y}px)`;
    shown.mark.style.setProperty("--pool", `var(${pool})`);
    shown.mark.classList.toggle("dim", dim);
    shown.mark.classList.toggle("tracked", piece.name === track);
    if (!named) {
      shown.name?.remove();
      shown.name = null;
      continue;
    }
    const fresh = !shown.name;
    if (fresh) names.append(shown.name = el("button", "name"));
    const name = shown.name, says = [piece.title, piece.trouble, checksText(piece)].filter(Boolean).join(", ");
    if (name.textContent !== piece.title) name.textContent = piece.title;
    if (name.ariaLabel !== says) name.ariaLabel = says;
    name.type = "button";
    Object.assign(name.dataset, { show: band, piece: piece.name });
    name.style.width = `${plan.width - x - 16}px`;
    name.style.transform = `translate(${x + 14}px, ${y - roomy.row / 2}px)`;
    name.classList.toggle("dim", dim);
    name.classList.toggle("trouble", Boolean(piece.trouble));
    name.setAttribute("aria-pressed", String(picked(piece)));
  }
  for (const [key, { mark, name }] of gone) {
    known.delete(key);
    name?.remove();
    mark.style.transform = `translate(${branchAt}px, ${head}px)`;
    setTimeout(() => mark.remove(), 900);
  }
}

export const checksText = p => p.ring ? `${p.ring.passed} of ${p.ring.of} checks passed` : "";

function markNode() {
  const g = svgNode("g", { class: "pip" });
  g.append(svgNode("circle", { class: "track" }), svgNode("circle", { class: "core" }), svgNode("circle", { class: "ring", pathLength: 1 }), svgNode("path", { class: "cross" }));
  return g;
}

function drawMark(mark, piece, { cores, ring, line }) {
  const [track, core, done, cross] = mark.children, [ink, full] = piece.trouble ? ["--bad", true] : inks[piece.state];
  const lines = piece.lines ?? 0, size = cores[lines <= small ? 0 : lines <= middling ? 1 : 2], r = piece.trouble ? Math.max(size, cores[1]) : size;
  const set = (node, attributes) => {
    for (const [name, value] of Object.entries(attributes)) if (node.getAttribute(name) !== String(value)) node.setAttribute(name, value);
  };
  mark.style.color = `var(${ink})`;
  set(core, { r: full ? r : r - .75, fill: full ? "currentColor" : "var(--ground)", stroke: full ? "none" : "currentColor", "stroke-dasharray": piece.dormant ? "1.5 2" : "none" });
  const around = { r: r + ring, "stroke-width": line, visibility: piece.ring ? "visible" : "hidden" }, share = piece.ring ? piece.ring.passed / piece.ring.of : 0;
  set(track, around);
  // A dash of no length would still be a point.
  set(done, { ...around, "stroke-dasharray": `${share} 2`, visibility: share ? "visible" : "hidden" });
  const c = r * .45;
  set(cross, { d: `M${-c} ${-c}L${c} ${c}M${c} ${-c}L${-c} ${c}`, visibility: piece.trouble ? "visible" : "hidden" });
}
