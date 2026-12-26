// The links at the top of the page. On a phone each covers the page until it is closed.
import { $, sheet, text } from "./tools.js";

const link = name => `#sections [data-key="section ${name}"]`, current = () => text($("sections").querySelector("[aria-current]"));
const phone = () => matchMedia("(max-width: 899px)").matches;

function opens(name, path, words) {
  return [
    [name, link(name), () => current() === name && location.pathname === path && text($("list")).includes(words) && sheet() === phone()],
    [`Close ${name}`, "#close", () => current() === "River" && !sheet()],
  ];
}

export const everywhere = [
  ["History", link("History"), () => current() === "History" && location.pathname === "/history" && !$("river").hidden],
  ["Close History", "#close", () => current() === "River" && $("river").hidden],
  ...opens("Speed", "/dials/wait", "Every landing"),
  ...opens("Workers", "/workers", "Waiting for a worker"),
  ...opens("Tests", "/tests", "Fail at random"),
  ...opens("Environments", "/environments", "production"),
];

export const wide = [
  ["Workers beside the river", link("Workers"), () => current() === "Workers"],
  ["River", link("River"), () => current() === "River" && !text($("list")).includes("Waiting for a worker")],
];
