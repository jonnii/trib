// The stretches of the river, and the work in one.
import { $, sheet } from "./tools.js";

export const phone = [
  ["a stretch of the river", ".band", () => sheet() && Boolean($("list").querySelector(".piece"))],
  ["Close", "#close", () => !sheet()],
];

export const wide = [
  ["a stretch of the river", ".band", () => Boolean($("list").querySelector(".piece"))],
  ["a work row highlights its dot", () => document.querySelector("#list .piece > summary").focus(), () => Boolean($("dots").querySelector(".pip.pointed"))],
  ["a dot highlights its row", () => {
    const band = document.querySelector(".band");
    band.focus();
    band.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  }, () => document.querySelector("#list .pointed .title")?.textContent === $("tip").firstElementChild?.textContent && !$("tip").hidden],
  ["work in that list", "#list .piece > summary", () => Boolean($("list").querySelector(".piece[open]"))],
  ["back", () => history.back(), () => !$("list").querySelector(".piece[open]")],
];
