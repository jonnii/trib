// Says how much a change touches: its files, and the lines that it adds and cuts, in the colors
// of a diff.
import { el, plural } from "../words.js";

// amount keeps a number short enough for its column.
export const amount = n => n < 10000 ? String(n) : `${Math.floor(n / 1000)}k`;

// stats leaves out what is zero, so that what only adds or only cuts stands out.
export const stats = ({ files, added, cut }) => el("span", "stats", el("span", "", plural(files, "file")),
  added ? [" ", el("span", "plus", `+${amount(added)}`)] : null, cut ? [" ", el("span", "minus", `−${amount(cut)}`)] : null);
