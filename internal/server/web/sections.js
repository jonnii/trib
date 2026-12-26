// Where people can go from the top of the page. A section opens beside the river, which is
// always there. Every view belongs to one of them, so that the page says where somebody is.
import { below, write } from "./address.js";
import { icon } from "./parts/icon.js";
import { el } from "./words.js";
import { poolOf } from "./workers.js";

// has says which views are part of a section, apart from the one that it opens. What none of
// them has is about work on its way, which is the river. A section only shows if there is
// something in it, given the page, and opens says what that is.
const sections = [
  { name: "River", opens: () => "events" },
  { name: "History", has: /^(main|quarantine|(stage|commit) .+)$/, opens: () => "main" },
  { name: "Environments", has: /^(environments|promote|releases .+)$/, opens: page => page.data.stages.some(s => s.environment) && "environments" },
  // What is off is what people want to know about.
  { name: "Speed", has: /^dial .+$/, opens: ({ measured }) => {
    const d = measured.find(d => d.off) ?? measured.find(d => d.key === "wait") ?? measured[0];
    return d && `dial ${d.key}`;
  } },
  { name: "Tests", has: /^tests$/, opens: page => page.data.test_book && "tests" },
  { name: "Workers", has: /^workers?( .+)?$/, opens: page => poolOf(page.data) && "workers" },
];

const sectionOf = show => sections.find(s => s.has?.test(show)) ?? sections[0];

// links draws them all, with the one that somebody is in marked. They are real links, so that
// one can be opened in another tab.
export function links(page, show) {
  const here = sectionOf(show);
  return sections.map(s => {
    const to = s.opens(page);
    if (!to) return null;
    const a = el("a", "", icon(s.name.toLowerCase()), s.name);
    a.href = below(s === sections[0] ? "" : write({ show: to, open: [], unfold: [] }));
    a.dataset.show = to;
    a.dataset.key = `section ${s.name}`;
    if (s === here) a.setAttribute("aria-current", "page");
    return a;
  });
}
