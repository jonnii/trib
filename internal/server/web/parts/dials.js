// Draws measures with their normal range, so that one look says whether all are in it.
import { say } from "./causes.js";
import { chevron } from "./line.js";
import { el } from "../words.js";

const percent = n => `${Math.round(n * 1000) / 10}%`;

// gauge has the normal range as a bar, and a dot where the measure is.
function gauge({ at, from, to, level }) {
  const range = el("i", "range"), needle = at == null ? null : el("i", "needle"), all = el("span", `gauge ${level}`, to ? range : null, needle);
  range.style.left = percent(from);
  range.style.width = percent(to - from);
  if (needle) needle.style.setProperty("--at", percent(at));
  all.setAttribute("aria-hidden", "true");
  return all;
}

// rangeOf says what is normal, and where that comes from.
export const rangeOf = d => d.normal ? `Normal is ${d.normal}${d.because ? `, ${d.because}` : ""}.` : "trib doesn’t know yet what is usual here.";

// explain is what somebody reads who points at a dial: what it measures, how that is now, and
// what matters most about it.
export const explain = d => [el("p", "", d.about), el("p", "", el("b", d.level, `Now: ${d.value}.`), ` ${rangeOf(d)}`),
  ...d.causes.slice(0, 1).flatMap(c => [el("p", "", c.what), c.do ? el("p", "detail", ...say(c.do)) : null]),
  el("p", "detail", d.causes.length > 1 ? "Click for the other causes, and how it was before." : "Click to see how it was before.")].filter(Boolean);

// causes leaves out what is off without a known reason if another has one, since that is more of the same.
// The one that the headline is about is said there.
function causes(all, said) {
  const off = all.filter(d => d.why && d.key !== said), known = off.filter(d => d.known);
  return known.length ? known : off;
}

// dials takes measures with a name, a value in words, where that is in its range, and why if
// it is off. On a phone they are called by their short name and value, so that all fit beside
// each other. Each leads to what is behind it, picked is the one that
// is open, and said the one that the headline is about.
export const dials = (all, picked = "", said = "") => all.length ? [el("ul", "dials", ...all.map(d => {
  const item = el("button", d.off ? `dial ${d.level}` : d.none ? "dial unmeasured" : "dial",
    el("span", "name full", d.name), el("span", "name brief", d.short), chevron(), el("span", "value full", d.value), el("span", "value brief", d.brief), gauge(d), d.normal ? el("span", "normal", d.normal) : null);
  item.type = "button";
  item.dataset.show = item.dataset.key = `dial ${d.key}`;
  item.setAttribute("aria-label", `${d.name}: ${d.value}${d.normal ? `, normal is ${d.normal}` : ""}`);
  item.setAttribute("aria-describedby", "explain");
  item.setAttribute("aria-pressed", String(d.key === picked));
  return el("li", "", item);
})), ...causes(all, said).map(d => el("p", "cause", el("b", "", `${d.name}.`), ` ${d.why}`))] : [];
