// The environments side by side.
import { $, sheet, text } from "./tools.js";

export const everywhere = [
  ["Environments", "#environments", () => $("list").querySelectorAll(".environment").length === 2 && $("river").hidden],
  ["Requirements", "#list .environment:last-child summary", () => text($("list").querySelector(".environment details[open]")).includes("soak")],
  ["Current version", "#list .environment [data-promote=production]", () => text($("list")).includes("to production") && new URLSearchParams(location.search).get("stage") === "production"],
  ["Back to environments", () => history.back(), () => Boolean($("list").querySelector(".environment details[open]"))],
  ["Release history", "#list .environment [data-show='releases production']", () => text($("list")).includes("Releases to production")],
  ["Back to requirements", () => history.back(), () => Boolean($("list").querySelector(".environment details[open]"))],
  ["Close environments", "#close", () => !sheet() && !$("list").querySelector(".environment")],
];

export const candidate = [
  ["Review candidate", "#list .environment [data-promote=production][data-commit^='0003']", () => {
    const from = new URLSearchParams(location.search);
    return from.get("stage") === "production" && from.get("commit") === "0003".repeat(10) && text($("list")).includes("to production");
  }],
  ["Back to all four", () => history.back(), () => $("list").querySelectorAll(".environment").length === 4],
];
