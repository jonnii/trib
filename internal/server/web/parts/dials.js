// Draws measures with their normal range, so that one look says whether all are in it.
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

// dials takes measures with a name, a value in words, where that is in its range, and why if
// it is off.
export const dials = all => all.map(d => {
  const item = el("li", d.off ? "dial bad" : d.none ? "dial unmeasured" : "dial", el("span", "name", d.name), el("span", "value", d.value), gauge(d), d.why ? el("p", "detail", d.why) : null);
  if (d.normal) item.title = `Normal is ${d.normal}`;
  return item;
});
