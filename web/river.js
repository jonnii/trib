// Draws the water beside the rows. See rows.js for what a row says about that.
const branchAt = 14, sideAt = 38, wide = 8, thin = 4;

function shape(tag, attributes, text) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  if (text != null) node.textContent = text;
  return node;
}

const curve = (x1, y1, x2, y2) => `C${x1} ${(y1 + y2) / 2} ${x2} ${(y1 + y2) / 2} ${x2} ${y2}`;
const color = level => level < 0 ? "var(--new)" : `var(--level-${level})`;

export function drawRiver(svg, box, rows) {
  const top = box.getBoundingClientRect().top;
  const points = rows.map((r, i) => {
    const b = box.children[i].getBoundingClientRect(), y = b.top - top;
    return { ...r, y: y + (r.stage ? 18 : 23), bottom: y + b.height };
  });
  const water = [], dots = [];
  const flow = (d, stroke, width, dashed) => water.push(shape("path", { d, fill: "none", stroke, "stroke-width": width,
    "stroke-linejoin": "round", ...(dashed ? { "stroke-dasharray": "7 7", class: "moving" } : {}) }));

  // The branch, from the newest row down.
  const main = points.filter(p => p.stage || p.lane === 0);
  main.forEach((p, i) => {
    const end = main[i + 1]?.y ?? p.bottom, d = `M${branchAt} ${p.y}V${end}`;
    if (p.water === "bad") return flow(d, "var(--bad)", wide);
    if (p.water === "maybe") return flow(d, "var(--bad)", wide, true);
    flow(d, color(p.below ?? p.level), wide);
    if (p.water === "moving") flow(d, "var(--water)", wide, true);
    const low = p.bottom - 10;
    if (p.shape === "broken") flow(`M${branchAt} ${p.y}V${low}`, "var(--bad)", wide);
    if (p.shape === "quarantine") {
      const high = p.y + 26;
      flow(`M${branchAt} ${p.bottom - 4}${curve(branchAt, p.bottom - 4, sideAt, low - 20)}V${high + 10}`, "var(--bad)", thin);
      flow(`M${sideAt} ${high + 10}V${high}${curve(sideAt, high, branchAt, p.y)}`, color(p.level), thin);
    }
  });

  // What was quarantined leaves the branch at the last good commit. The good ones come back.
  const suspects = points.filter(p => p.lane === 1);
  for (const quarantine of new Set(suspects.map(p => p.quarantine).filter(Boolean))) {
    const side = suspects.filter(p => p.quarantine === quarantine), first = side[0], last = side.at(-1);
    const from = main.find(p => !p.stage && p.y > last.y)?.y ?? last.bottom + 12;
    const start = `M${branchAt} ${from}${curve(branchAt, from, sideAt, last.y + 9)}`;
    const home = main.find(p => p.home === quarantine), sorting = suspects.find(p => p.busy && p.y < first.y);
    if (home) {
      const turn = Math.min(home.y + 44, first.y);
      flow(`M${sideAt} ${first.y}V${turn}${curve(sideAt, turn, branchAt, home.y)}`, color(home.level), thin);
    }
    const open = !home && sorting && side.some(p => p.mark === "?");
    flow(`${start}V${open ? sorting.y : first.y}`, "var(--bad)", thin, open);
  }

  // Work on its way in joins the top of the branch.
  const next = points.filter(p => p.kind === "checking"), queue = points.filter(p => ["held", "waiting"].includes(p.kind));
  const join = (these, stroke, dashed) => {
    if (!these.length || !main.length) return;
    const last = these.at(-1).y;
    flow(`M${sideAt} ${these[0].y}V${last}${curve(sideAt, last, branchAt, main[0].y)}`, stroke, 3, dashed);
  };
  if (next.length && queue.length) flow(`M${sideAt} ${queue[0].y}V${next[0].y}`, "var(--new)", 3);
  else join(queue, "var(--new)");
  join(next, "var(--water)", true);

  const size = count => Math.max(11, 6 + 4 * String(count).length);
  const dot = (x, y, r, stroke, text, ink = "var(--ink)") => {
    dots.push(shape("circle", { cx: x, cy: y, r, fill: "var(--ground)", stroke, "stroke-width": 2.5 }));
    if (text) dots.push(shape("text", { x, y: y + 4, "text-anchor": "middle", class: "mark", fill: ink }, text));
  };
  points.forEach((p, i) => {
    if (p.stage) return dots.push(shape("path", { d: `M${branchAt - 9} ${p.y}H70`, stroke: p.bad ? "var(--bad)" : color(p.level), "stroke-width": 2.5 }));
    if (p.lane === "in") {
      if (p.kind === "draft") {
        if (p.tied) flow(`M${sideAt} ${p.y}V${points[i + 1].y}`, "var(--new)", 2);
        return dots.push(shape("circle", { cx: sideAt, cy: p.y, r: 5.5, fill: "var(--ground)", stroke: "var(--quiet)", "stroke-width": 2, "stroke-dasharray": "3 3" }));
      }
      if (p.kind === "asking" && !p.count) return dot(sideAt, p.y, 9, "var(--quiet)", "!");
      if (p.kind === "returned") return dot(sideAt, p.y, 9, "var(--bad)", "×", "var(--bad)");
      return dot(sideAt, p.y, p.count ? size(p.count) : 5.5, p.kind === "checking" ? "var(--water)" : "var(--quiet)", p.count);
    }
    if (p.lane == null) return;
    const x = p.lane ? sideAt : branchAt, bad = p.bad || p.water && p.water !== "moving";
    if (p.mark) return dot(x, p.y, 9, "var(--bad)", p.mark, p.mark === "↻" ? "var(--ink)" : "var(--bad)");
    const home = p.lane === 1 ? main.find(m => m.home === p.quarantine) : null;
    const text = p.count > 1 ? p.count : "";
    dot(x, p.y, text ? size(text) : 7, bad ? "var(--bad)" : color(home?.level ?? p.level ?? -1), text);
  });

  // Only touch the page if something moved, or the animation would start over.
  const height = `${box.offsetHeight}px`, fresh = [...water, ...dots];
  if (svg.style.height !== height) svg.style.height = height;
  if (fresh.length !== svg.childNodes.length || fresh.some((n, i) => !n.isEqualNode(svg.childNodes[i]))) svg.replaceChildren(...fresh);
}

// colorLevels gives each stage its shade: the further along, the deeper the water.
export function colorLevels(root, stages) {
  stages.forEach((_, i) => {
    const share = stages.length === 1 ? 50 : 100 * i / (stages.length - 1);
    root.style.setProperty(`--level-${i}`, share <= 50
      ? `color-mix(in oklab, var(--water) ${2 * share}%, var(--shallow))` : `color-mix(in oklab, var(--deep) ${2 * share - 100}%, var(--water))`);
  });
}
