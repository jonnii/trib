// Draws one thing in a list. Every list of the page is made of these, so that a dot, a title, a
// name and a time are always at the same place and look the same. It knows nothing about what
// it draws.
import { el } from "../words.js";
import { icon } from "./icon.js";

// dot is the sign in front of a line. What its look means is said in words beside it.
export function dot(look) {
  const n = el("i", `dot ${look}`.trim());
  n.setAttribute("aria-hidden", "true");
  return n;
}

// kind is a sign for what sort of thing happened, where that isn't about a piece of work itself.
export function kind(name) {
  const n = dot("kind");
  n.append(icon(name));
  return n;
}

// chevron is at the end of a line that leads somewhere else.
export function chevron() {
  const n = el("span", "chevron", icon("more"));
  n.setAttribute("aria-hidden", "true");
  return n;
}

// line has a sign, a title, what there is to say about that, and a time or something to press at
// its end. A loud one gives what it says a row of its own, because somebody should read it.
export const line = (tag, { sign, title, heading, by, time, end, loud }, className = "") =>
  el(tag, `line${loud ? " loud" : ""}${className ? ` ${className}` : ""}`, sign, el(heading ? "h3" : "span", "title", title),
    by?.length ? el("span", "detail by", by) : null, typeof time === "string" ? el("span", "time", time) : time, end);
