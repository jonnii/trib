// Workers in the river. Only a mouse can point at the squares of one.
import { $, text } from "./tools.js";

export const wide = [
  ["pointing at a worker", () => document.querySelector("[data-tip^=worker]").dispatchEvent(new PointerEvent("pointerover", { bubbles: true, pointerType: "mouse" })), () => !$("explain").hidden && text($("explain")).includes("busy")],
  ["a worker", "[data-tip^=worker] .place", () => $("explain").hidden && text($("list")).includes("Ran before") && Boolean(document.querySelector(".worker.chosen"))],
  ["All workers", "#list [data-show=checking]", () => text($("list")).includes("Waiting for a worker")],
  ["a worker in the list", "#list [data-show^=worker]", () => text($("list")).includes("Ran before")],
  ["the same worker again", ".worker.chosen .place", () => !text($("list")).includes("Ran before")],
];
