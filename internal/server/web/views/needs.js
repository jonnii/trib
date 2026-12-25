// What needs people, on a phone. Elsewhere all of it is on the page already.
import { asks } from "../parts.js";
import { el } from "../words.js";

export default {
  key: "needs",
  instead: "events",
  here: page => page.mobile,
  draw: page => page.wanted.length ? asks(page.wanted, true) : [el("p", "none", "Nothing needs anybody right now.")],
};
