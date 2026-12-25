// What the page opens on: the events, with all work in short beside them.
import { listOf } from "../groups.js";
import { overview } from "../lists.js";
import { view } from "../view.js";

export default {
  key: "events",
  quiet: true,
  draw: page => page.sorted ? listOf(page.by, view.by, page.data)
    : page.mobile ? [] : overview(page.upper, page.pieces, new Set(page.wanted.map(n => n.piece))),
};
