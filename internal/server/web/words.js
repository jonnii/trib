// How the page says things. Everything in status.json came from someone's commit, so
// it only ever goes on the page as text.
export function el(tag, className, ...children) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  node.append(...children.flat().filter(c => c != null && c !== ""));
  return node;
}

// personOf is whom work belongs to: the person that an agent works for, or else its author.
export const personOf = o => o.person || o.author;
// An agent that commits under its own name needn't be said twice.
export const madeBy = o => o.agents?.[0] && !o.agents[0].name.startsWith(personOf(o).toLowerCase()) ? `${personOf(o)} with ${o.agents[0].name}` : personOf(o);

export const short = sha => sha.slice(0, 8);
export const plural = (n, what = "commit") => n === 1 ? `1 ${what}` : `${n} ${what}s`;
export const since = time => (Date.now() - new Date(time)) / 1000;

export function list(names) {
  return names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

export function length(seconds) {
  if (seconds < 1) return `${Math.max(0, Math.round(seconds * 1000))}ms`;
  if (seconds < 10) return `${seconds.toFixed(1)}s`;
  if (seconds < 60) return `${Math.floor(seconds)}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${Math.floor(seconds % 60)}s`;
  return age(seconds);
}

export function age(seconds) {
  if (seconds < 60) return "under 1m";
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`;
  return `${Math.floor(seconds / 86400)}d`;
}

// day is short enough for a line of many: the time for today, or the date.
export function day(time) {
  const t = new Date(time);
  return t.toDateString() === new Date().toDateString() ? clock(time) : t.toLocaleDateString([], { day: "numeric", month: "short" });
}

// clock is short for today and says which day it was otherwise.
export function clock(time) {
  const t = new Date(time), at = t.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  return t.toDateString() === new Date().toDateString() ? at
    : `${t.toLocaleDateString([], { day: "numeric", month: "short" })}, ${at}`;
}
