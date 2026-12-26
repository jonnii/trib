// Draws charts. All places in them are parts of their width and height, so they fit wherever
// they are put. They know nothing about what they show.
import { el } from "../words.js";

const percent = n => `${Math.round(n * 1e4) / 100}%`;
const placed = (node, left, bottom) => {
  if (left != null) node.style.left = percent(left);
  if (bottom != null) node.style.bottom = percent(bottom);
  return node;
};

// line draws a line through points without measuring the page.
function line(points) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg"), path = document.createElementNS("http://www.w3.org/2000/svg", "path");
  svg.setAttribute("viewBox", "0 0 1000 1000");
  svg.setAttribute("preserveAspectRatio", "none");
  // One point is a short line.
  const at = points.length > 1 ? points : [{ ...points[0], x: points[0].x - .012 }, { ...points[0], x: points[0].x + .012 }];
  path.setAttribute("d", `M${at.map(p => `${Math.round(p.x * 1000)} ${Math.round((1 - p.y) * 1000)}`).join("L")}`);
  svg.append(path);
  return svg;
}

const rules = levels => levels.map(l => placed(el("span", "rule", l.text), null, l.y));
const drawn = (className, says, ...what) => {
  const box = el("div", className, ...what);
  box.setAttribute("role", "img");
  box.setAttribute("aria-label", says);
  return box;
};

const dotAt = d => {
  const dot = placed(el("i", d.odd ? "spot odd" : "spot"), d.x, d.y);
  if (d.title) dot.title = d.title;
  return dot;
};

// scatter has a dot for everything and lines for what is usual. Levels are lines across it with a
// text, and marks are texts below it.
export const scatter = ({ says, dots, lines, levels, marks, note }) => drawn("chart", says,
  el("div", "plot", ...rules(levels), ...dots.map(dotAt), ...lines.map(line), note ? placed(el("b", `peak${note.x > .5 ? " before" : ""}`, note.text), note.x, note.y) : null),
  el("div", "marks", ...marks.map(m => placed(el("span", "", m.text), m.x))));

// columns has a column for each time, made of parts from the bottom up.
export const columns = ({ says, all, levels }) => drawn("chart", says,
  el("div", "plot columns", ...rules(levels), ...all.map(c => {
    const shares = c.parts.filter(p => p.size > .004).map(p => {
      const share = el("i", `share ${p.kind}`);
      share.style.height = percent(p.size);
      return share;
    });
    const column = el("div", c.apart ? "column apart" : "column", ...shares, el("b", "", c.text));
    if (c.title) column.title = c.title;
    return column;
  })),
  el("div", "marks columns", ...all.map(c => el("span", c.apart ? "apart" : "", c.at))));

// small is a chart without words, for one of many below each other.
export const small = ({ says, dots, lines }) => drawn("chart small", says, el("div", "plot", ...dots.map(dotAt), ...lines.map(line)));

// strip is one bar made of parts, each a part of its width.
export const strip = (says, parts) => drawn("strip", says, ...parts.filter(p => p.size > 0).map(p => {
  const share = el("i", `share ${p.kind}`);
  share.style.width = percent(p.size);
  return share;
}));

// key says what the looks in a chart mean.
export const key = items => el("p", "key", ...items.map(([look, text]) => {
  const sign = el("i", look);
  sign.setAttribute("aria-hidden", "true");
  return el("span", "", sign, text);
}));

// measure is a name with its value, over a chart of it. A trend says which way that goes, how
// much, and more about it.
export const measure = (name, value, note, chart, trend) => el("li", "", el("p", "measure", el("span", "", name, trend ? el("span", `trend ${trend.way}`, trend.text) : null), el("span", "", el("b", "", value), note ? el("span", "detail", ` ${note}`) : null)), trend?.more ? el("p", "detail", trend.more) : null, chart);
