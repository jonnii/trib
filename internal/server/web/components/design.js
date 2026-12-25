// Measures what is drawn against the four things that the design rests on, see AGENTS.md. It
// looks at what the browser made of it, so it also finds what comes from two rules together.
import { el } from "../words.js";

// The test brings its own fonts. Words have another width until those are here.
await Promise.all([...document.fonts].map(font => font.load()));

const readable = 4.5, seen = 3, near = .75;

const canvas = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
const known = new Map();
function paint(color) {
  if (!known.has(color)) {
    canvas.clearRect(0, 0, 1, 1);
    canvas.fillStyle = color;
    canvas.fillRect(0, 0, 1, 1);
    known.set(color, [...canvas.getImageData(0, 0, 1, 1).data]);
  }
  return known.get(color);
}
const over = ([r, g, b, a], under) => [r, g, b].map((v, i) => v * a / 255 + under[i] * (1 - a / 255));
const light = color => {
  const [r, g, b] = color.map(v => (v /= 255) <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4);
  return .2126 * r + .7152 * g + .0722 * b;
};
export function contrast(a, b) {
  const [dark, bright] = [light(a), light(b)].sort((x, y) => x - y);
  return (bright + .05) / (dark + .05);
}

const above = node => node.parentElement ?? node.getRootNode().host;

// behind returns the color that a node is on.
function behind(node) {
  if (!node) return [255, 255, 255];
  const color = paint(getComputedStyle(node).backgroundColor);
  return color[3] === 255 ? color.slice(0, 3) : over(color, behind(above(node)));
}

const shown = node => node.checkVisibility({ visibilityProperty: true }) && node.getClientRects().length > 0;
const called = node => `“${(node.innerText || node.value || node.placeholder || node.id || node.className).trim().replace(/\s+/g, " ").slice(0, 40)}”`;
const times = n => `${n.toFixed(1)}:1`;
const px = n => `${Math.round(n * 10) / 10}px`;

function* texts(root) {
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  while (walk.nextNode()) {
    const node = walk.currentNode.parentElement;
    if (walk.currentNode.data.trim() && !node.closest("svg, option, script, style, noscript") && shown(node)) yield node;
  }
}

function contrasts(root) {
  const found = [];
  for (const node of new Set(texts(root))) {
    const back = behind(node), is = contrast(over(paint(getComputedStyle(node).color), back), back);
    const needs = node.closest("[aria-hidden=true]") ? seen : readable; // a sign, beside words that say the same
    if (is < needs) found.push(`Contrast: ${called(node)} has ${times(is)} with what is behind it, and needs ${times(needs)}`);
  }
  for (const node of controls(root)) {
    if (getComputedStyle(node).borderTopStyle === "none") continue; // it looks like a link
    const back = behind(above(node)), style = getComputedStyle(node);
    const is = Math.max(contrast(over(paint(style.borderTopColor), back), back), contrast(behind(node), back));
    if (is < seen) found.push(`Contrast: the edge of ${called(node)} has ${times(is)}, and what people can press or type in needs ${times(seen)}`);
  }
  return found;
}

const controls = root => [...root.querySelectorAll(".go, input, select")].filter(shown);

function repetition(root) {
  const style = getComputedStyle(root), of = name => parseFloat(style.getPropertyValue(name)) * (style.getPropertyValue(name).trim().endsWith("rem") ? 16 : 1);
  const sizes = ["--title", "--head", "--body", "--text", "--small", "--label"].map(of), high = of("--press-height"), odd = new Map();
  for (const node of texts(root)) {
    const size = parseFloat(getComputedStyle(node).fontSize);
    if (!sizes.some(s => Math.abs(s - size) < .1)) odd.set(size, node);
  }
  return [...[...odd].map(([size, node]) => `Repetition: ${called(node)} is ${px(size)} high, and text is one of ${sizes.map(px).join(", ")}`),
    ...controls(root).filter(n => Math.abs(n.offsetHeight - high) > near).map(n => `Repetition: ${called(n)} is ${px(n.offsetHeight)} high, and buttons and fields are ${px(high)}`)];
}

// What stands at the same place in every list, and where that is taken from.
const edges = [
  ["dots", ".line > .dot", box => (box.left + box.right) / 2],
  ["titles", ":not(.change) > .line > .title", box => box.left],
  ["times", ".line > .time, #rows .time", box => box.right],
];

// With room for a third column the events are in that, apart from the lists beside them.
function thirdColumn() {
  const [events, find] = ["events", "find"].map(id => document.getElementById(id));
  return events && find && shown(events) && events.getBoundingClientRect().left > find.getBoundingClientRect().right ? events : null;
}

function alignment(root) {
  const found = [], third = thirdColumn();
  for (const [what, where, edge] of edges) for (const inThird of third ? [false, true] : [false]) {
    const at = [...root.querySelectorAll(where)].filter(n => shown(n) && Boolean(third?.contains(n)) === inThird).map(node => [edge(node.getBoundingClientRect()), node]);
    const odd = at.find(([x]) => Math.abs(x - at[0][0]) > near);
    if (odd) found.push(`Alignment: the ${what} of ${called(at[0][1].closest("li, details, .piece, .row") ?? at[0][1])} and ${called(odd[1].closest("li, details, .piece, .row") ?? odd[1])} are ${px(Math.abs(odd[0] - at[0][0]))} apart`);
  }
  for (const node of [...root.querySelectorAll(".line")].filter(shown)) {
    const boxes = [...node.children].map(n => [n, n.getBoundingClientRect()]);
    const pair = boxes.flatMap((a, i) => boxes.slice(i + 1).map(b => [a, b])).find(([[, a], [, b]]) =>
      Math.min(a.right, b.right) - Math.max(a.left, b.left) > near && Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > near);
    if (pair) found.push(`Alignment: ${called(pair[1][0])} covers a part of ${called(pair[0][0])}`);
  }
  // Numbers in a chart can't be read below its dots.
  for (const plot of [...root.querySelectorAll(".plot")].filter(shown)) {
    const words = [...plot.querySelectorAll(".rule")].map(n => { const r = document.createRange(); r.selectNodeContents(n); return [n, r.getBoundingClientRect()]; });
    const hidden = [...plot.querySelectorAll(".spot")].map(n => n.getBoundingClientRect()).flatMap(b => words.filter(([, w]) => b.left < w.right && b.right > w.left && b.top < w.bottom && b.bottom > w.top))[0];
    if (hidden) found.push(`Alignment: a dot covers ${called(hidden[0])} in a chart`);
  }
  if (root.scrollWidth > root.clientWidth + near) found.push(`Alignment: it is ${px(root.scrollWidth - root.clientWidth)} wider than the room for it`);
  return found;
}

// A heading belongs to what is below it, so it has to be closer to that.
function positioning(root) {
  const found = [], box = node => node.getBoundingClientRect(), beside = (node, step) => {
    for (let n = node[step]; n; n = n[step]) if (shown(n) && box(n).height > 0) return n;
  };
  for (const node of [...root.querySelectorAll("#list > :is(h2, h3), #happened > h3, #asks > h2")].filter(shown)) {
    const before = beside(node, "previousElementSibling"), after = beside(node, "nextElementSibling");
    if (!before || !after || before.matches("h2, h3")) continue;
    const range = document.createRange();
    range.selectNodeContents(node);
    const own = range.getBoundingClientRect(), up = own.top - box(before).bottom, down = box(after).top - own.bottom;
    if (up <= down) found.push(`Positioning: ${called(node)} is ${px(up)} below what is before it and ${px(down)} above what it is about`);
  }
  return found;
}

export const faultsOf = root => [...contrasts(root), ...repetition(root), ...alignment(root), ...positioning(root)];

// calmFaults is for a page on which nothing is broken, so nothing there may say so in red.
export function calmFaults(root) {
  const probe = root.appendChild(el("i", ""));
  probe.style.color = "var(--bad)";
  const red = String(paint(getComputedStyle(probe).color));
  probe.remove();
  return [...new Set(texts(root))].filter(n => String(paint(getComputedStyle(n).color)) === red).map(n => `Contrast: ${called(n)} is red, and nothing is broken now`);
}

// pageFaults is about what only the whole page has: its sections and its columns.
export function pageFaults() {
  const $ = id => document.getElementById(id), found = [], style = getComputedStyle(document.documentElement);
  const gap = name => parseFloat(style.getPropertyValue(name)) * 16, box = node => node.getBoundingClientRect();
  const wide = matchMedia("(min-width: 900px)").matches;
  const third = thirdColumn();
  const sections = (wide ? ["asks", "offers", "find", "pane", ...third ? [] : ["events"]] : []).map($).filter(n => shown(n) && box(n).height > 0);
  sections.slice(1).forEach((node, i) => {
    const is = box(node).top + parseFloat(getComputedStyle(node).paddingTop) - box(sections[i]).bottom, should = gap(node.id === "pane" ? "--apart" : "--far");
    if (Math.abs(is - should) > near) found.push(`Positioning: #${node.id} is ${px(is)} below #${sections[i].id}, and that is ${px(should)}`);
  });
  // The river is the main view, so a phone shows its start at once, whatever is above it. The font of this check is wide.
  const river = $("flow"), lowest = .8;
  if (!wide && shown(river) && box(river).top + scrollY > lowest * innerHeight) found.push(`Positioning: the river starts ${px(box(river).top + scrollY)} down, and has to within ${px(lowest * innerHeight)}`);
  const first = $("by"), beside = sections[0]?.querySelector("h2");
  if (wide && first && beside) {
    const firstLine = node => { const range = document.createRange(); range.selectNodeContents(node); return range.getClientRects()[0]; };
    const middleOf = b => (b.top + b.bottom) / 2, middle = node => middleOf(node === first ? box(node) : firstLine(node)), heads = [first, beside, ...third ? [$("happened-title")] : []].map(middle);
    const off = Math.max(...heads) - Math.min(...heads);
    if (off > 2) found.push(`Alignment: the columns start ${px(off)} apart`);
  }
  return found;
}

// styleFaults looks at the style sheets themselves. Colors and gaps have names, so that the same
// thing looks the same everywhere. Up to 5px is for what only the eye can place, like a dot
// beside its text, and a negative gap takes back one that is there already.
export function styleFaults(sheets) {
  const found = [], finest = 5;
  for (const text of sheets) {
    const rules = text.replace(/\/\*[^]*?\*\//g, "").replace(/:root \{[^}]*\}/g, "");
    for (const [, rule, body] of rules.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const color = body.match(/#[\da-f]{3,8}\b|light-dark\(/i);
      if (color) found.push(`Repetition: “${rule.trim()}” has a color without a name. Those are at the top of page.css`);
      for (const [, name, value] of body.matchAll(/(?:^|[;\s])((?:margin|(?:row-|column-)?gap)[a-z-]*):([^;]+)/g)) {
        const odd = [...value.matchAll(/(?<![\w.-])(\d*\.?\d+)(rem|px)/g)].find(([, n, unit]) => n * (unit === "rem" ? 16 : 1) > finest);
        if (odd) found.push(`Positioning: ${name} of “${rule.trim()}” is ${odd[0]}. Use one of the gaps at the top of page.css`);
      }
    }
  }
  return found;
}

// report puts what was found on the page, where the test in internal/server/design and people read it.
export function report(faults) {
  const list = el("ul", "", ...faults.map(f => el("li", "", f)));
  list.id = "faults";
  document.body.prepend(list);
  document.documentElement.dataset.faults = faults.length;
}
