// All work by who does it, which is a list of its own on a phone only. Elsewhere it is beside
// the events, see events.js.
import { listOf } from "../groups.js";
import { view } from "../view.js";

export default {
  key: "groups",
  instead: "events",
  here: page => page.mobile && Boolean(view.by),
  draw: page => page.sorted ? listOf(page.by, view.by, page.data) : [],
};
