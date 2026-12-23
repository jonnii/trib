// Draws the river of all work: a dot for each piece, on water that is as wide as the work
// in it. It narrows into the branch, which runs down through the stages.
const step = 13, radius = 4.25, gap = 8, trunk = 7;
const inks = { draft: ["--hollow"], review: ["--ink", true], back: ["--bad", true], held: ["--water"], ready: ["--water", true], checking: ["--deep", true], out: ["--bad"] };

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
    if (!b.blocks) {
      const at = y;
      y += 52;
      return { ...b, y: at, height: 52, half: trunk };
    }
    const left = b.side ? middle + 26 : label + 10, per = Math.max(1, Math.floor((b.side ? label + room - left - 2 : room - 20) / step));
    const lines = b.blocks.reduce((n, block) => n + Math.ceil(block.length / per), 0);
    const tall = lines * step + (b.blocks.length - 1) * gap, height = Math.max(56, tall + 26);
    let at = y + (height - tall) / 2 + step / 2, widest = 0;
    for (const block of b.blocks) {
      for (let i = 0; i < block.length; i += per) {
        const line = block.slice(i, i + per), start = b.side ? left + step / 2 : middle - (line.length - 1) * step / 2;
        widest = Math.max(widest, line.length * step);
        line.forEach((piece, j) => {
          dots.push({ piece, x: start + j * step, y: at });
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
  return { bands: placed, dots, ties, label, middle, height: y };
}

function banks({ bands, middle: x }) {
  const upper = bands.filter(b => b.blocks && !b.below), mouth = bands.find(b => !b.blocks).y + 16;
  const edge = [...upper.map(b => [b.y + 8, b.y + b.height - 8, b.half]), [mouth, mouth, trunk]];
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
export function drawFlow(svg, plan, lit) {
  const { bands, dots, ties, label, middle } = plan, water = [];
  if (bands.some(b => b.blocks && !b.below)) water.push(svgNode("path", { d: banks(plan), fill: "var(--shoal)" }));
  const down = bands.filter(b => !b.blocks);
  down.forEach((b, i) => {
    const color = b.broken ? "var(--bad)" : `var(--level-${b.level})`, y = i ? b.y : b.y + 16;
    // What sits between two stages is part of the one above.
    const end = down[i + 1]?.y ?? plan.height - 4;
    water.push(svgNode("rect", { x: middle - trunk, y, width: 2 * trunk, height: end - y, fill: color }));
    if (b.moving) water.push(svgNode("path", { d: `M${middle} ${y}V${end}`, stroke: "var(--ground)", "stroke-width": 3, "stroke-dasharray": "7 7", class: "moving" }));
    water.push(svgNode("path", { d: `M${label - 4} ${b.y + 16}H${middle}`, stroke: b.bad ? "var(--bad)" : color, "stroke-width": 2 }));
  });
  for (const b of bands.filter(b => b.side && b.widest)) {
    const fill = b.bad ? "var(--bad-ground)" : "var(--shoal)", y = b.y + b.height / 2, tall = b.tall + 12;
    water.push(svgNode("path", { d: `M${middle + (b.below ? trunk : 0)} ${y}H${b.left + 6}`, stroke: fill, "stroke-width": 9 }),
      svgNode("rect", { x: b.left - 3, y: y - tall / 2, width: b.widest + 6, height: tall, rx: 10, fill }));
  }
  if (ties.length) water.push(svgNode("path", { d: ties.join(""), stroke: "var(--hollow)", "stroke-width": 2, opacity: lit ? .16 : 1 }));

  let [wet, top] = svg.children;
  if (!wet) svg.append(wet = svgNode("g", {}), top = svgNode("g", {}));
  // Only touch the water if it changed, or what moves would start over.
  if (water.length !== wet.childNodes.length || water.some((n, i) => !n.isEqualNode(wet.childNodes[i]))) wet.replaceChildren(...water);

  const known = drawn.get(svg) ?? new Map(), first = !drawn.has(svg), gone = new Map(known);
  drawn.set(svg, known);
  for (const { piece, x, y } of dots) {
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
    dot.style.stroke = full ? "none" : `var(${ink})`;
    dot.style.strokeDasharray = piece.dormant ? "1.5 2" : "";
    dot.style.transform = `translate(${x}px, ${y}px)`;
    dot.classList.toggle("dim", lit != null && !lit(piece));
  }
  for (const [name, dot] of gone) {
    known.delete(name);
    dot.style.transform = `translate(${middle}px, ${down[0].y + 24}px)`;
    setTimeout(() => dot.remove(), 900);
  }
}
