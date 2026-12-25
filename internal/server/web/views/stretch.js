// The work in one stretch of the river. Where it is checked, the workers are below it.
import { listStretch } from "../lists.js";
import { view } from "../view.js";
import { view as viewWorkers } from "../workers.js";

export default {
  key: "stretch",
  draw(page, name) {
    const stretch = page.upper.find(s => s.key === name);
    return [...listStretch(page.data, stretch, page.pieces, view.by), ...stretch.places ? viewWorkers(page.data) : []];
  },
};
