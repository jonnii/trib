// Presses its way through the whole page as people do, and says what didn't happen. Only
// whole.js uses it, for whole.html?check&press.
//
// The steps are in taps/, a file for each view. A step is what it is called, what to press or
// do, and what should be true afterwards. Those of a view leave the page as they found it, as
// far as they can, because the ones of the next view follow them.
import * as away from "./taps/away.js";
import * as dials from "./taps/dials.js";
import * as environments from "./taps/environments.js";
import * as events from "./taps/events.js";
import * as groups from "./taps/groups.js";
import * as history from "./taps/history.js";
import * as needs from "./taps/needs.js";
import * as promote from "./taps/promote.js";
import * as search from "./taps/search.js";
import * as sections from "./taps/sections.js";
import * as stretches from "./taps/stretches.js";
import * as workers from "./taps/workers.js";
import { $ } from "./taps/tools.js";

const settled = () => new Promise(done => setTimeout(done, 100));

// stepsFor returns the steps for how the page looks now.
function stepsFor() {
  if ($("list").querySelector(".environment")) return environments.candidate;
  if ($("log").querySelector(".rest")) return history.crowded;
  const size = matchMedia("(max-width: 899px)").matches ? "phone" : "wide";
  const all = [sections, environments, search, needs, promote, dials, stretches, groups, events, history];
  if (document.querySelector("[data-tip^=worker]") && matchMedia("(min-width: 900px) and (hover: hover)").matches && location.search.includes("fourWorkers")) all.unshift(workers);
  if ($("away").children.length) all.unshift(away);
  return all.flatMap(view => [...view.everywhere ?? [], ...view[size] ?? []]);
}

export async function pressed() {
  for (const [what, where, happened] of stepsFor()) {
    if (typeof where === "function") where();
    else {
      const node = document.querySelector(where);
      if (!node) return [`Pressing: ${what} isn’t there`];
      node.scrollIntoView({ block: "center" });
      const { left, top, width, height } = node.getBoundingClientRect(), at = document.elementFromPoint(left + width / 2, top + height / 2);
      if (!node.contains(at)) return [`Pressing: ${what} is covered by ${at?.id || at?.className || "nothing"}`];
      node.focus();
      at.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
    }
    await settled();
    if (!happened()) return [`Pressing: ${what} didn’t do what it should`];
  }
  return [];
}
