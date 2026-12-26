// The river and the list by session.
import { $, sessions, sheet } from "./tools.js";

export const phone = [
  ["Group by session", sessions, () => !sheet() && $("heads").children.length > 2],
  ["a lane", "#heads .lane", () => sheet() && Boolean($("list").querySelector(".group-of[open]"))],
  ["Close", "#close", () => !sheet()],
];

export const wide = [
  ["Group by session", sessions, () => $("list").querySelectorAll(".group-of").length > 1 && $("heads").children.length > 2],
  ["one session", "#list .piece > summary", () => Boolean($("list").querySelector(".piece[open] .piece")) && Boolean($("dots").querySelector(".dim"))],
  ["another one’s lane", "#heads .lane:nth-child(2)", () => $("list").querySelectorAll(".group-of[open]").length === 1 && $("heads").children[1].getAttribute("aria-pressed") === "true"],
  ["the same lane again", "#heads .lane:nth-child(2)", () => !$("list").querySelector(".group-of[open]") && !$("dots").querySelector(".dim")],
];
