// Draws how things are: what it comes down to, and what people have to know about it.
import { el } from "../words.js";

// headline takes a title and a text, or facts instead of that. A fact says who or what it is
// about, and may begin with something that people shouldn't miss.
export const headline = ({ title, text, facts }) => [el("h2", "", title),
  facts ? el("dl", "facts", ...facts.flatMap(f => [el("dt", "", f.about), el("dd", "", f.first ? el("b", "", f.first) : null, f.first && f.text ? " " : null, f.text)])) : text ? el("p", "", text) : null];
