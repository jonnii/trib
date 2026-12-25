// Draws measures with their normal range, so that one look says whether all are in it.
import { chevron } from "./line.js";
import { el } from "../words.js";

const percent = n => `${Math.round(n * 1000) / 10}%`;

// gauge has the normal range as a bar, and a dot where the measure is.
function gauge({ at, from, to, off }) {
  const range = el("i", "range"), needle = at == null ? null : el("i", "needle"), all = el("span", off ? "gauge off" : "gauge", to ? range : null, needle);
  range.style.left = percent(from);
  range.style.width = percent(to - from);
  if (needle) needle.style.setProperty("--at", percent(at));
  all.setAttribute("aria-hidden", "true");
  return all;
}

// causes leaves out what is off without a known reason if another has one, since that is more of the same.
function causes(all) {
  const off = all.filter(d => d.why), known = off.filter(d => d.known);
  return known.length ? known : off;
}

// dials takes measures with a name, a value in words, where that is in its range, and why if
// it is off. On a phone they are called by their short name and value, so that all fit beside
// each other. Each leads to what is behind it, and picked is the one that is open.
export const dials = (all, picked = "") => all.length ? [el("ul", "dials", ...all.map(d => {
  const item = el("button", d.off ? "dial bad" : d.none ? "dial unmeasured" : "dial",
    el("span", "name full", d.name), el("span", "name brief", d.short), chevron(), el("span", "value full", d.value), el("span", "value brief", d.brief), gauge(d),
    d.normal ? el("span", "normal full", d.normal) : null);
  if (d.normal) item.title = `Normal is ${d.normal}`;
  item.type = "button";
  item.dataset.show = item.dataset.key = `dial ${d.key}`;
  item.setAttribute("aria-label", `${d.name}: ${d.value}${d.normal ? `. Normal is ${d.normal}.` : ""}`);
  item.setAttribute("aria-pressed", String(d.key === picked));
  return el("li", "", item);
})), ...causes(all).map(d => el("p", "cause", el("b", "", `${d.name}.`), ` ${d.why}`))] : [];
