// Draws why a measure is as it is, and what somebody can do about that, what matters most first.
import { dot } from "./line.js";
import { el } from "../words.js";

const places = { checking: "What is being checked", line: "What is queued", main: "What main went through" };
const nameOf = show => places[show] ?? (show.startsWith("run ") ? "The last run that failed" : show.startsWith("stage ") ? `What ${show.slice(6)} went through` : "More");

// say keeps an option of a command in one piece.
export const say = text => text.split(/(?<= )(-[a-z]+(?: \w+=\d+)?)/).map((part, i) => i % 2 ? el("code", "", part) : part);

// causes takes what trib found: what is so, what to do and the view that has more.
export const causes = (all, level) => el("ul", "causes", ...all.map((c, i) => {
  const more = c.show && all.findIndex(o => o.show === c.show) === i ? el("button", "fold", nameOf(c.show)) : null;
  if (more) {
    more.type = "button";
    more.dataset.show = c.show;
    more.dataset.key = `cause ${c.kind}`;
  }
  return el("li", "", dot(i || !level ? "closed" : level === "bad" ? "trouble" : "late"), el("p", "", c.what), c.do ? el("p", "detail", ...say(c.do)) : null, more);
}));
