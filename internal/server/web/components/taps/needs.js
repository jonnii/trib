// What needs people, which is a list of its own on a phone.
import { $, sheet, text } from "./tools.js";

export const phone = [
  ["what needs people", "#asks .line", () => sheet() && text($("list")).includes("Needs attention") && Boolean($("list").querySelector(".next .go"))],
  ["work in that list", "#list .line", () => sheet() && Boolean($("list").querySelector(".piece[open]"))],
  ["back", () => history.back(), () => sheet() && text($("list")).includes("Needs attention")],
  ["Close", "#close", () => !sheet() && document.activeElement.dataset.key === "needs"],
];
