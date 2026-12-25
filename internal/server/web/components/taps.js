// Presses its way through the whole page as people do, and says what didn't happen. Only
// whole.js uses it, for whole.html?check&press.
const $ = id => document.getElementById(id);
const settled = () => new Promise(done => setTimeout(done, 100));
const text = node => node?.textContent ?? "";
const explained = words => {
  const box = $("explain").getBoundingClientRect();
  return text($("explain")).includes(words) && box.width > 0 && box.right <= document.documentElement.clientWidth && getComputedStyle($("explain")).pointerEvents === "none";
};
const sheet = () => $("pane").classList.contains("sheet");

function sessions() {
  $("by").value = "session";
  $("by").dispatchEvent(new Event("change"));
}

function search(value) {
  $("find").value = value;
  $("find").dispatchEvent(new Event("input"));
}

const environments = [
  ["Environments", "#environments", () => $("list").querySelectorAll(".environment").length === 2 && $("river").hidden],
  ["Requirements", "#list .environment:last-child summary", () => text($("list").querySelector(".environment details[open]")).includes("soak")],
  ["Current version", "#list .environment [data-promote=production]", () => text($("list")).includes("to production") && new URLSearchParams(location.search).get("stage") === "production"],
  ["Back to environments", () => history.back(), () => Boolean($("list").querySelector(".environment details[open]"))],
  ["Release history", "#list .environment [data-show='releases production']", () => text($("list")).includes("Releases to production")],
  ["Back to requirements", () => history.back(), () => Boolean($("list").querySelector(".environment details[open]"))],
  ["Close environments", "#close", () => !sheet() && !$("list").querySelector(".environment")],
];

const phone = [
  ["search above the river", () => search("cart"), () => !sheet() && $("list").querySelector(".piece") && $("find").offsetTop < $("pane").offsetTop && $("pane").offsetTop < $("flow").offsetTop],
  ["clear search", () => search(""), () => $("pane").hidden],
  ["what needs people", "#asks .line", () => sheet() && text($("list")).includes("Needs attention") && Boolean($("list").querySelector(".next .go"))],
  ["work in that list", "#list .line", () => sheet() && Boolean($("list").querySelector(".piece[open]"))],
  ["back", () => history.back(), () => sheet() && text($("list")).includes("Needs attention")],
  ["Close", "#close", () => !sheet() && document.activeElement.dataset.key === "needs"],
  ["the line about promoting", "#offers .line", () => sheet() && text($("list")).includes("to production")],
  ["All releases", "#list [data-show^=releases]", () => sheet() && text($("list")).includes("Releases to production")],
  ["Close", "#close", () => !sheet()],
  ["Releases", "#released [data-show]", () => sheet() && text($("list")).includes("Releases to production")],
  ["Close", "#close", () => !sheet() && document.activeElement.dataset.key === "releases production"],
  ["a dial", ".dials li:nth-child(2) .dial", () => sheet() && Boolean($("list").querySelector(".chart .spot"))],
  ["Close", "#close", () => !sheet() && document.activeElement.dataset.key === "dial wait"],
  ["a stretch of the river", ".band", () => sheet() && Boolean($("list").querySelector(".piece"))],
  ["Close", "#close", () => !sheet()],
  ["Group by session", sessions, () => !sheet() && $("heads").children.length > 2],
  ["a lane", "#heads .lane", () => sheet() && Boolean($("list").querySelector(".group-of[open]"))],
  ["Close", "#close", () => !sheet()],
  ["All events", "#raise", () => document.documentElement.classList.contains("raised")],
  ["Show less", "#raise", () => !document.documentElement.classList.contains("raised")],
];
const back = [
  ["See all", "#away [data-away=all]", () => text($("list")).includes("Went wrong and was fixed")],
  ["one agent’s work", "#list summary.line", () => Boolean($("list").querySelector("li > details[open] .line"))],
  ["Close", "#close", () => !sheet() && !$("away").children.length && !text($("list")).includes("Went wrong")],
];
const wide = [
  ["Releases", "#offers [data-show^=releases]", () => text($("list")).includes("Releases to production")],
  ["one release", "#list .piece > summary", () => Boolean($("list").querySelector(".piece[open] .change"))],
  ["its diff", "#list .piece[open] > [data-release]", () => Boolean($("list").querySelector(".diff"))],
  ["Close", "#close", () => !text($("list")).includes("Releases to production")],
  ["Other versions", "#offers [data-promote]", () => text($("list")).includes("to production")],
  ["Close", "#close", () => !text($("list")).includes("to production")],
  ["pointing at a dial", () => $("dials").querySelector("li:nth-child(5) .name").dispatchEvent(new PointerEvent("pointerover", { bubbles: true, pointerType: "mouse" })), () => explained("commit passed")],
  ["Escape", () => dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })), () => $("explain").hidden],
  ["touching a dial", () => $("dials").querySelector(".name").dispatchEvent(new PointerEvent("pointerover", { bubbles: true, pointerType: "touch" })), () => $("explain").hidden],
  ["a dial", ".dials li:nth-child(3) .dial", () => Boolean($("list").querySelector(".strip"))],
  ["the same dial again", ".dials li:nth-child(3) .dial", () => !$("list").querySelector(".strip")],
  ["a stretch of the river", ".band", () => Boolean($("list").querySelector(".piece"))],
  ["a work row highlights its dot", () => document.querySelector("#list .piece > summary").focus(), () => Boolean($("dots").querySelector(".pip.pointed"))],
  ["a dot highlights its row", () => {
    const band = document.querySelector(".band");
    band.focus();
    band.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  }, () => document.querySelector("#list .pointed .title")?.textContent === $("tip").firstElementChild?.textContent && !$("tip").hidden],
  ["work in that list", "#list .piece > summary", () => Boolean($("list").querySelector(".piece[open]"))],
  ["back", () => history.back(), () => !$("list").querySelector(".piece[open]")],
  ["Group by session", sessions, () => $("list").querySelectorAll(".part").length > 1 && $("heads").children.length > 2],
  ["one session", "#list .piece > summary", () => Boolean($("list").querySelector(".piece[open] .piece")) && Boolean($("dots").querySelector(".dim"))],
  ["another one’s lane", "#heads .lane:nth-child(2)", () => $("list").querySelectorAll(".group-of[open]").length === 1 && $("heads").children[1].getAttribute("aria-pressed") === "true"],
  ["the same lane again", "#heads .lane:nth-child(2)", () => !$("list").querySelector(".group-of[open]") && !$("dots").querySelector(".dim")],
  ["a stage", "#log .label", () => !$("river").hidden],
  ["Close", "#close", () => $("river").hidden],
];

// Only a mouse can point at the squares of a worker.
const crew = [
  ["pointing at a worker", () => document.querySelector("[data-tip^=worker]").dispatchEvent(new PointerEvent("pointerover", { bubbles: true, pointerType: "mouse" })), () => !$("explain").hidden && text($("explain")).includes("busy")],
  ["a worker", "[data-tip^=worker] .place", () => $("explain").hidden && text($("list")).includes("Ran before") && Boolean(document.querySelector(".worker.chosen"))],
  ["All workers", "#list [data-show=checking]", () => text($("list")).includes("Waiting for a worker")],
  ["a worker in the list", "#list [data-show^=worker]", () => text($("list")).includes("Ran before")],
  ["the same worker again", ".worker.chosen .place", () => !text($("list")).includes("Ran before")],
];

const candidate = [
  ["Review candidate", "#list .environment [data-promote=production][data-commit^='0003']", () => {
    const from = new URLSearchParams(location.search);
    return from.get("stage") === "production" && from.get("commit") === "0003".repeat(10) && text($("list")).includes("to production");
  }],
  ["Back to all four", () => history.back(), () => $("list").querySelectorAll(".environment").length === 4],
];

export async function pressed() {
  const away = $("away").children.length ? back : [];
  const workers = document.querySelector("[data-tip^=worker]") && matchMedia("(min-width: 900px) and (hover: hover)").matches && location.search.includes("fourWorkers") ? crew : [];
  const steps = $("list").querySelector(".environment") ? candidate : [...away, ...workers, ...environments, ...matchMedia("(max-width: 899px)").matches ? phone : wide];
  for (const [what, where, happened] of steps) {
    if (typeof where === "function") where();
    else {
      const node = document.querySelector(where);
      if (!node) return [`Pressing: ${what} isn’t there`];
      node.scrollIntoView({ block: "center" });
      const { left, top, width, height } = node.getBoundingClientRect(), at = document.elementFromPoint(left + width / 2, top + height / 2);
      if (!node.contains(at)) return [`Pressing: ${what} is covered by ${at?.id || at?.className || "nothing"}`];
      node.focus();
      at.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
    }
    await settled();
    if (!happened()) return [`Pressing: ${what} didn’t do what it should`];
  }
  return [];
}
