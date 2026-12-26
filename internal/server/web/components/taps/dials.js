// The dials, and what is behind one.
import { $, explained, sheet, text } from "./tools.js";

export const phone = [
  ["a dial", ".dials li:nth-child(2) .dial", () => sheet() && Boolean($("list").querySelector(".chart .spot"))],
  ["Close", "#close", () => !sheet() && document.activeElement.dataset.key === "dial wait"],
];

export const wide = [
  ["pointing at a dial", () => $("dials").querySelector("li:nth-child(5) .name").dispatchEvent(new PointerEvent("pointerover", { bubbles: true, pointerType: "mouse" })), () => explained("commit passed")],
  ["Escape", () => dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })), () => $("explain").hidden],
  ["touching a dial", () => $("dials").querySelector(".name").dispatchEvent(new PointerEvent("pointerover", { bubbles: true, pointerType: "touch" })), () => $("explain").hidden],
  ["a dial", ".dials li:nth-child(3) .dial", () => Boolean($("list").querySelector(".strip"))],
  ["the newest version", ".dials li:nth-child(5) .dial", () => text($("list")).includes("What a new version waits for")],
  ["how long its checks take", "#list [data-show='dial checks']", () => text($("list")).includes("After landing")],
  ["the same dial again", ".dials li:nth-child(3) .dial", () => !$("list").querySelector(".strip")],
];
