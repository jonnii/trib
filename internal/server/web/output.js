// Shows what a check prints while it runs. Trib watch only sends that while somebody looks,
// so there is one connection for the check that people picked, and none otherwise.
import { below } from "./address.js";
import { el, length, short, since } from "./words.js";

// More than this isn't kept here, like in trib watch.
const mostKept = 64 << 10;

let tape = "", source = null, kept = "", end = 0, state = "", known = null;

// tapeOf returns which check's output a view is about, or "".
export const tapeOf = show => show.startsWith("output ") ? show.slice(7) : "";

// follow connects to the output of a check, and tells changed when there is something new.
export function follow(id, changed) {
  if (id === tape) return;
  source?.close();
  [tape, source, kept, end, state, known] = [id, null, "", 0, "", null];
  if (!id) return;
  const from = source = new EventSource(below(`output?tape=${encodeURIComponent(id)}`));
  from.addEventListener("printed", e => {
    if (from !== source) return;
    const news = JSON.parse(e.data);
    if (news.text) {
      kept = joined(kept, end, news);
      end = news.to;
    }
    state = news.state ?? "";
    changed();
  });
  from.addEventListener("error", () => {
    if (from !== source || from.readyState !== EventSource.CLOSED) return;
    state = "failed";
    changed();
  });
}

// joined adds what is new to what there was, or starts over if something between is missing.
export function joined(text, end, news) {
  const all = news.from === end ? text + news.text : news.text;
  return all.length > mostKept ? all.slice(all.indexOf("\n", all.length - mostKept) + 1) : all;
}

// plain leaves out colors, and what a line said before it was written over, as progress bars do.
export const plain = text => text.replace(/\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, "").replace(/\r+\n/g, "\n").replace(/[^\n]*\r(?=[^\n])/g, "");

// checkOf finds the check with a tape in the status. It may have moved on since.
export function checkOf(data, id) {
  const jobs = (data.queue?.worker?.pool?.workers ?? []).flatMap(w => (w.jobs ?? []).map(j => ({ ...j, on: w.name })));
  const checks = [...data.stages.flatMap(s => s.checks.map(c => ({ ...c, stage: s.name }))), ...data.queue?.worker?.checks ?? []];
  const check = checks.find(c => c.tape === id), job = jobs.find(j => j.tape === id);
  if (!check && !job) return null;
  return { name: check?.name ?? job.check, state: check?.state ?? "running", started: check?.started ?? job?.since, seconds: check?.seconds, for: check?.stage ?? job?.kind, on: job?.on, commit: job?.commit };
}

const words = {
  "": "It has printed nothing so far. Some tools only do once they are done.",
  gone: "Trib watch doesn’t have this output any more. It keeps that of the last checks, until it starts again.",
  away: "Trib watch isn’t connected to this page at the moment, so nothing new arrives.",
  failed: "Can’t get the output. Too many people may be looking at once.",
};

// fill puts a check and what it printed in place. Whoever has scrolled up stays there.
export function fill(node, check, text, state) {
  const [about, note, pre] = node.children;
  const how = !check ? "" : check.state === "running" ? `running for ${length(Math.max(1, Math.floor(since(check.started))))}` : check.seconds ? `${check.state} in ${length(check.seconds)}` : check.state;
  about.replaceChildren(el("h2", "", check?.name ?? "Output", check?.for && check.for !== check.name ? el("span", "detail", ` for ${check.for}`) : null),
    el("p", "detail", [how, check?.commit ? short(check.commit) : "", check?.on].filter(Boolean).join(" · ")));
  note.hidden = Boolean(text) && !state;
  note.textContent = text && state === "gone" ? "That is all there is." : words[state];
  pre.hidden = !text;
  const all = plain(text);
  if (pre.textContent === all) return;
  const low = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
  pre.textContent = all;
  if (low) pre.scrollTop = pre.scrollHeight;
}

// draw shows what someone picked.
export function draw(node, data) {
  node.hidden = !tape;
  if (!tape) return;
  known = checkOf(data, tape) ?? (known && { ...known, state: known.state === "running" ? "ended" : known.state });
  fill(node, known, kept, state);
}
