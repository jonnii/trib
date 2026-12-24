// Draws the river of all work: a dot for each piece, on water that is as wide as the work
// in it. It narrows into the branch, which runs down beside the lines of log.js.
const step = 13, radius = 4.25, gap = 8, trunk = 4, branchAt = 15, sideAt = 31;
const inks = { draft: ["--hollow"], review: ["--ink", true], back: ["--bad", true], held: ["--water"], ready: ["--water", true], checking: ["--deep", true] };

const svgNode = (tag, attributes) => {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  return node;
};

// layout says how high each stretch is and where its dots go, in a river of this width.
export function layout(width, bands) {
  const label = width > 400 ? 156 : 134, room = width - label - 8, middle = label + room / 2, dots = [], ties = [];
  let y = 0;
  const placed = bands.map(b => {
    const left = b.side ? middle + 26 : label + 10, per = Math.max(1, Math.floor((b.side ? label + room - left - 2 : room - 20) / step));
    const lines = b.blocks.reduce((n, block) => n + Math.ceil(block.length / per), 0);
    const tall = lines * step + (b.blocks.length - 1) * gap, height = Math.max(56, tall + 26);
    let at = y + (height - tall) / 2 + step / 2, widest = 0;
    for (const block of b.blocks) {
      for (let i = 0; i < block.length; i += per) {
        const line = block.slice(i, i + per), start = b.side ? left + step / 2 : middle - (line.length - 1) * step / 2;
        widest = Math.max(widest, line.length * step);
        line.forEach((piece, j) => {
          dots.push({ piece, band: b.key, x: start + j * step, y: at });
          if (j && piece.below === line[j - 1]) ties.push(`M${start + (j - 1) * step} ${at}h${step}`);
        });
        at += step;
      }
      at += gap;
    }
    const band = { ...b, y, height, left, tall, widest, half: b.side ? 11 : Math.max(11, widest / 2 + 9) };
    y += height;
    return band;
  });
  return { bands: placed, dots, ties, middle, height: y };
}

function banks({ bands, middle: x, height }) {
  const edge = [...bands.map(b => [b.y + 8, b.y + b.height - 8, b.half]), [height, height, trunk]];
  const bend = (from, to, y1, y2) => `C${from} ${(y1 + y2) / 2} ${to} ${(y1 + y2) / 2} ${to} ${y2}`;
  let right = "", left = "";
  edge.forEach(([top, bottom, half], i) => {
    const next = edge[i + 1], before = edge[i - 1];
    right += `V${bottom}` + (next ? bend(x + half, x + next[2], bottom, next[0]) : "");
    left = (i ? `V${top}` : `V${top + 10}`) + (before ? bend(x - half, x - before[2], top, before[1]) : "") + left;
  });
  const [top, , half] = edge[0];
  return `M${x} ${top}H${x + half - 10}q10 0 10 10${right}H${x - trunk}${left}Q${x - half} ${top} ${x - half + 10} ${top}Z`;
}

const drawn = new WeakMap(); // the dots of each river, by piece

// drawFlow draws a layout. Dots move to where they are now, and those that are gone run
// into the branch. Lit says which ones stand out, if not all do.
export function drawFlow(svg, plan, lit, track) {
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
  for (const b of bands.filter(b => b.side && b.widest)) {
    const fill = b.bad ? "var(--bad-ground)" : "var(--shoal)", y = b.y + b.height / 2, tall = b.tall + 12;
    water.push(svgNode("path", { d: `M${middle} ${y}H${b.left + 6}`, stroke: fill, "stroke-width": 9 }),
      svgNode("rect", { x: b.left - 3, y: y - tall / 2, width: b.widest + 6, height: tall, rx: 10, fill }));
  }
  if (ties.length) water.push(svgNode("path", { d: ties.join(""), stroke: "var(--hollow)", "stroke-width": 2, opacity: lit ? .16 : 1 }));

  let [wet, top] = svg.children;
  if (!wet) svg.append(wet = svgNode("g", {}), top = svgNode("g", {}));
  // Only touch the water if it changed, or what moves would start over.
  if (water.length !== wet.childNodes.length || water.some((n, i) => !n.isEqualNode(wet.childNodes[i]))) wet.replaceChildren(...water);

  const known = drawn.get(svg) ?? new Map(), first = !drawn.has(svg), gone = new Map(known);
  drawn.set(svg, known);
  for (const point of dots) {
    const { piece, x, y } = point;
    let dot = known.get(piece.name);
    gone.delete(piece.name);
    if (!dot) {
      known.set(piece.name, dot = svgNode("circle", {}));
      top.append(dot);
      if (!first) { // it comes in from upstream
        dot.style.transform = `translate(${x}px, -12px)`;
        dot.getBoundingClientRect();
      }
    }
    const [ink, full] = inks[piece.state];
    dot.setAttribute("r", full ? radius : radius - .75);
    dot.style.fill = full ? `var(${ink})` : "var(--ground)";
    point.node = dot;
    dot.style.stroke = piece.name === track ? "var(--ink)" : full ? "none" : `var(${ink})`;
    dot.style.strokeDasharray = piece.dormant ? "1.5 2" : "";
    dot.style.transform = `translate(${x}px, ${y}px)`;
    dot.classList.toggle("tracked", piece.name === track);
    dot.classList.toggle("dim", piece.name !== track && lit != null && !lit(piece));
  }
  for (const [name, dot] of gone) {
    known.delete(name);
    dot.style.transform = `translate(${branchAt}px, ${head}px)`;
    setTimeout(() => dot.remove(), 900);
  }
}
