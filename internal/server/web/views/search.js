// What somebody searches for, in all of the river's stretches and in closed pull requests.
import { listMatches } from "../lists.js";
import { view } from "../view.js";
import { closedOf } from "../work.js";

export default {
  key: "search",
  draw: page => listMatches([...page.upper, { key: "closed", name: "Closed pull requests", pieces: closedOf(page.pieces) }], page.matches, view.by),
};
