// Muting a test, and changing one's mind about it.
import { $, text } from "./tools.js";

const flaky = "#list [data-key^='test test TestWork']", list = () => text($("list")), typed = () => document.querySelector("#list .typed");

export const everywhere = [
  ["Tests", "#sections [data-key='section Tests']", () => list().includes("Fail at random")],
  ["a test", `${flaky} > summary`, () => Boolean(document.querySelector(`${flaky}[open]`))],
  ["Mute for 7 days", `${flaky} [data-do=why]`, () => document.activeElement === typed()],
  ["Not now", `${flaky} [data-do=no]`, () => !typed()],
  ["Mute for 7 days again", `${flaky} [data-do=why]`, () => document.activeElement === typed()],
  ["why, while the page draws again", () => { typed().value = "mended soon"; document.dispatchEvent(new Event("visibilitychange")); }, () => typed()?.value === "mended soon" && document.activeElement === typed()],
  ["Mute it", `${flaky} [type=submit]`, () => list().includes("Asked trib watch to do it.")],
  ["Close", "#close", () => !list().includes("Fail at random")],
];
