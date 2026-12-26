// Presses its way through the whole page as people do, and says what didn't happen. Only
// whole.js uses it, for whole.html?check&press.
//
// The steps are in taps/, a file for each view. A step is what it is called, what to press or
// do, and what should be true afterwards. Those of a view leave the page as they found it, as
// far as they can, because the ones of the next view follow them.
import { until } from "./drawn.js";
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
import * as tests from "./taps/tests.js";
import * as workers from "./taps/workers.js";

// stepsFor returns the steps for how the page looks now.
function stepsFor() {
  // Choose by request so a missing control fails its own step.
  const asked = new URLSearchParams(location.search);
  if (asked.has("away")) return away.everywhere;
  switch (asked.get("state")) {
    case "environments": return environments.candidate;
    case "manyStages": return history.crowded;
    case "fourWorkers": return workers.wide;
  }
  const size = matchMedia("(max-width: 899px)").matches ? "phone" : "wide";
  const all = [sections, environments, search, needs, promote, dials, stretches, groups, events, tests, history];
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
    if (!await until(happened)) return [`Pressing: ${what} didn’t do what it should`];
  }
  return [];
}
