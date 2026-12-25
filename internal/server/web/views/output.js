// What a check prints. It has a place of its own on the page, so the list stays empty.
import { draw, follow } from "../output.js";

export default {
  key: "output",
  named: true,
  here: (page, name) => Boolean(name),
  follow(name, data, changed) {
    follow(name, changed);
    draw(document.getElementById("output"), data);
  },
  draw: () => [],
};
