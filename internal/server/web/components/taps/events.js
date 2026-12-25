// All events, over the page.
import {  } from "./tools.js";

export const phone = [
  ["All events", "#raise", () => document.documentElement.classList.contains("raised")],
  ["Show less", "#raise", () => !document.documentElement.classList.contains("raised")],
];
