// What somebody missed, if the page says that they were away.
import { $, sheet, text } from "./tools.js";

export const everywhere = [
  ["See all", "#away [data-away=all]", () => text($("list")).includes("Went wrong and was fixed")],
  ["one agent’s work", "#list summary.line", () => Boolean($("list").querySelector("li > details[open] .line"))],
  ["Close", "#close", () => !sheet() && !$("away").children.length && !text($("list")).includes("Went wrong")],
];
