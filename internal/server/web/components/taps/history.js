// What landed, from a stage at its side.
import { $ } from "./tools.js";

export const wide = [
  ["a stage", "#log .label", () => !$("river").hidden],
  ["Close", "#close", () => $("river").hidden],
];
