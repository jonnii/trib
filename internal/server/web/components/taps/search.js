// Searching, which stays beside its field on a phone.
import { $, search, sheet } from "./tools.js";

export const phone = [
  ["search above the river", () => search("cart"), () => !sheet() && $("list").querySelector(".piece") && $("find").offsetTop < $("pane").offsetTop && $("pane").offsetTop < $("flow").offsetTop],
  ["clear search", () => search(""), () => $("pane").hidden],
];
