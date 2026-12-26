// Draws the icons. They are for places that people can go to, for kinds of things that happen, for
// how a check went and for what a button does. Work itself is always a dot, as in the river.
//
// Each is made of lines in a square of 16 by 16. They take the color of the words beside them,
// which say the same, so nobody has to know what one means.
import { el } from "../words.js";

const shapes = {
  // Places
  river: "M1.5 4.5q1.65 -2.5 3.25 0t3.25 0t3.25 0t3.25 0M1.5 8.5q1.65 -2.5 3.25 0t3.25 0t3.25 0t3.25 0M1.5 12.5q1.65 -2.5 3.25 0t3.25 0t3.25 0t3.25 0",
  history: "M2.3 6.2A6 6 0 1 1 2 8.5M2 2.8v3.5h3.5M8 4.8v3.4l2.3 1.4",
  environments: "M3 2.5h10a1 1 0 0 1 1 1v2.5a1 1 0 0 1 -1 1h-10a1 1 0 0 1 -1 -1v-2.5a1 1 0 0 1 1 -1zM3 9h10a1 1 0 0 1 1 1v2.5a1 1 0 0 1 -1 1h-10a1 1 0 0 1 -1 -1v-2.5a1 1 0 0 1 1 -1zM4.7 4.75h.1M4.7 11.25h.1",
  speed: "M3.6 13a6.2 6.2 0 1 1 8.8 0M8 9l2.8 -3.2",
  workers: "M5 3.5h6a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1 -1.5 1.5h-6a1.5 1.5 0 0 1 -1.5 -1.5v-6a1.5 1.5 0 0 1 1.5 -1.5zM6.5 6.5h3v3h-3zM6 1.5v2M10 1.5v2M6 12.5v2M10 12.5v2M1.5 6h2M1.5 10h2M12.5 6h2M12.5 10h2",
  tests: "M6 2h4M6.7 2v4.2L3 12.3a1.2 1.2 0 0 0 1 1.7h8a1.2 1.2 0 0 0 1 -1.7L9.3 6.2V2M4.8 10h6.4",
  // How it went
  passed: "M3 8.5l3.3 3.3L13 4.7",
  failed: "M4 4l8 8M12 4l-8 8",
  running: "M8 2a6 6 0 1 1 -6 6",
  waiting: "M8 2a6 6 0 1 1 0 12a6 6 0 1 1 0 -12z",
  // What happened
  branch: "M4.5 5.5v5M4.5 2.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM4.5 10.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM11.5 2.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM11.5 5.5q0 3.5 -7 3.5",
  merged: "M4.5 5.5v5M4.5 2.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM4.5 10.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM11.5 7.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM4.5 5.5q0 3.5 5.5 3.5",
  pull: "M4.5 5.5v5M4.5 2.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM4.5 10.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM11.5 10.5a1.5 1.5 0 1 1 0 3a1.5 1.5 0 1 1 0 -3zM11.5 10.5v-4.5q0 -2 -2 -2h-1.5M9.7 2.2l-1.8 1.8l1.8 1.8",
  commit: "M8 5.3a2.7 2.7 0 1 1 0 5.4a2.7 2.7 0 1 1 0 -5.4zM1.5 8h3.8M10.7 8h3.8",
  pushed: "M8 13V3.5M4 7.3L8 3.3l4 4",
  queued: "M2.5 4h11M2.5 8h11M2.5 12h6",
  started: "M5 3.2v9.6l7.5 -4.8z",
  held: "M5.5 3.5v9M10.5 3.5v9",
  returned: "M6 3L2.8 6.2L6 9.4M2.8 6.2h6.7a3.4 3.4 0 0 1 0 6.8H6",
  aside: "M2 3h12v3h-12zM3.2 6v7h9.6v-7M6.5 8.8h3",
  removed: "M2.5 4.3h11M6 4.3v-1.8h4v1.8M4 4.3l.6 9.2h6.8l.6 -9.2",
  first: "M3 2.8h10M8 13.5v-7.5M4.5 9L8 5.7L11.5 9",
  hotfix: "M9 1.8L3.5 9h4l-.7 5.2L12.5 7h-4z",
  promoted: "M8 10.5v-8M4.8 5.5L8 2.4l3.2 3.1M2.5 10v3.5h11v-3.5",
  alert: "M8 2.3l6.3 11.2h-12.6zM8 6.5v3.2M8 11.6v.1",
  settings: "M2 5h6.5M12 5h2M10.2 3.3a1.7 1.7 0 1 1 0 3.4a1.7 1.7 0 1 1 0 -3.4zM2 11h2M7.5 11h6.5M5.8 9.3a1.7 1.7 0 1 1 0 3.4a1.7 1.7 0 1 1 0 -3.4z",
  search: "M7 2.5a4.5 4.5 0 1 1 0 9a4.5 4.5 0 1 1 0 -9zM10.3 10.3l3.4 3.4",
  // What a press does
  more: "M6 3.5L10.5 8L6 12.5",
  leaves: "M9.5 2.5h4v4M13.5 2.5l-6 6M6.5 3.5h-3a1 1 0 0 0 -1 1v8a1 1 0 0 0 1 1h8a1 1 0 0 0 1 -1v-3",
};

export const icons = Object.keys(shapes);

// mark says how a check went.
export function mark(state) {
  const n = el("span", "mark", Object.hasOwn(shapes, state) ? icon(state) : "?");
  n.setAttribute("aria-hidden", "true");
  return n;
}

export function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg"), path = document.createElementNS("http://www.w3.org/2000/svg", "path");
  svg.setAttribute("class", "icon");
  svg.setAttribute("viewBox", "0 0 16 16");
  svg.setAttribute("aria-hidden", "true");
  path.setAttribute("d", shapes[name]);
  svg.append(path);
  return svg;
}
