// What landed, from a stage at its side.
import { $, text } from "./tools.js";

export const wide = [
  ["a stage", "#log .label", () => !$("river").hidden],
  ["Close", "#close", () => $("river").hidden],
];

// Only where more stages are at one commit than fit beside it.
export const crowded = [
  ["the labels without room", "#log .rest", () => text($("log")).includes("canary") && text($("log").querySelector(".rest")) === "fewer"],
  ["one of them", "#log [data-show='stage qa']", () => !$("river").hidden && text($("log")).includes("canary")],
  ["Close", "#close", () => $("river").hidden],
  ["fewer", "#log .rest", () => !text($("log")).includes("canary") && text($("log").querySelector(".rest")).startsWith("+")],
];
