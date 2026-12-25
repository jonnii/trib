// What the steps use to look at the page and to do more than press.
export const $ = id => document.getElementById(id);
export const text = node => node?.textContent ?? "";
export const sheet = () => $("pane").classList.contains("sheet");

export function explained(words) {
  const box = $("explain").getBoundingClientRect();
  return text($("explain")).includes(words) && box.width > 0 && box.right <= document.documentElement.clientWidth && getComputedStyle($("explain")).pointerEvents === "none";
}

export function sessions() {
  $("by").value = "session";
  $("by").dispatchEvent(new Event("change"));
}

export function search(value) {
  $("find").value = value;
  $("find").dispatchEvent(new Event("input"));
}
