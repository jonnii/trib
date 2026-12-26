#!/usr/bin/env python3
"""Try a read-only terminal view of TRIB. Run with --demo to explore sample reports."""
import argparse
import curses as c
from datetime import datetime
import json
import os
from pathlib import Path
import signal
import subprocess
import textwrap
import time
import unicodedata

ROOT = Path(__file__).resolve().parents[1]
SCENES = ["busy", "broken", "paused", "silent", "healthy", "manySessions", "manyWorkers"]
REFRESH = 15


def duration(seconds):
    seconds = int(seconds)
    if seconds >= 3600:
        return f"{seconds // 86400}d" if seconds >= 86400 else f"{seconds // 3600}h"
    if seconds >= 60:
        return f"{seconds // 60}m {seconds % 60:02}s"
    return f"{seconds}s"


def age(stamp):
    if not stamp:
        return ""
    then = datetime.fromisoformat(stamp.replace("Z", "+00:00"))
    seconds = max(0, int(time.time() - then.timestamp()))
    return duration(seconds) if seconds < 60 or seconds >= 3600 else f"{seconds // 60}m"


def short(sha):
    return sha[:8] if sha else "unknown"


def notes(data):
    q = data.get("queue") or {}
    worker = q.get("worker") or {}
    if worker.get("state") == "quiet":
        yield "Watcher silent for " + age(worker.get("updated"))
    if worker.get("only_checks"):
        yield "Watcher only runs checks"
    if q.get("error"):
        yield q["error"]
    if stop := q.get("stopped"):
        yield "Landing stopped · " + ", ".join(stop["checks"]) + " failed on " + short(stop["commit"])
    for key, label in [("landing", "Landing"), ("new", "New work")]:
        if pause := (q.get("pause") or {}).get(key):
            yield f"{label} paused by {pause['by']}  {pause.get('why', '')}"
    for stage in data.get("stages") or []:
        if stage["state"] in ("failed", "stuck", "quiet"):
            yield f"{stage['name']} {stage['state']}"


def describe(item):
    if branch := item.get("branch"):
        yield branch
    if item.get("title") and item.get("name"):
        yield item["name"]
    if item.get("author"):
        yield f"{item['author']}  ·  {short(item.get('sha'))}"
    if item.get("most"):
        yield f"{len(item.get('jobs') or [])} of {item['most']} slots in use"
    if item.get("time") and "since" not in item:
        yield age(item["time"]) + " ago"
    if item.get("on") and "most" not in item:
        yield "Builds on " + item["on"]
    if first := item.get("first"):
        yield "First at the request of " + first["by"] + " · " + first.get("why", "")
    if pull := item.get("pull"):
        yield f"PR #{pull['number']}  ·  {pull['state']}"
    for field in ("why", "next", "waiting", "error"):
        if item.get(field):
            yield item[field]
    if "tagged" in item or "target" in item:
        yield "Last pass  " + short(item.get("tagged"))
        if item.get("target"):
            yield "Target     " + short(item["target"])
    if env := item.get("environment"):
        yield "Running    " + short(env.get("running"))
        if env.get("ready"):
            yield "Candidate  " + short(env["ready"])
        if env.get("refused"):
            yield env["refused"]
    for search in item.get("searches") or []:
        yield search.get("answer") or f"Looking for the cause among {search['among']} commits"
    if item.get("passed"):
        yield "Passed  " + ", ".join(item["passed"])
    if item.get("checks") and isinstance(item["checks"][0], dict):
        yield ""
        yield "CHECKS"
    if not item.get("why"):
        yield from check_lines(item.get("checks") or [])
    for job in item.get("jobs") or []:
        yield f"{job['kind']} / {job['check']}  {age(job['since'])}  {short(job.get('commit'))}"
    if item.get("waited"):
        yield f"Landed after {duration(item['waited'])} in line"
    if item.get("output"):
        yield ""
        yield from item["output"].splitlines()


def check_lines(checks):
    for check in checks:
        if isinstance(check, str):
            yield "Failed  " + check
        else:
            state = "reused" if check.get("evidence") or check.get("reused") else check["state"]
            elapsed = age(check.get("started")) if state == "running" else ""
            yield f"{state:9} {check['name']}  {elapsed}"


def groups(data):
    """Rows carry their identity across refreshes, even as the queue moves."""
    q = data.get("queue") or {}
    worker = q.get("worker") or {}
    pool = worker.get("pool") or {}
    queue, returned = [], []
    for req in q.get("requests") or []:
        state = req["state"]
        label = "queued" if state == "waiting" else state
        hint = req.get("why") or req["author"]
        if state == "held" and (req.get("pull") or {}).get("state") == "review":
            hint = f"#{req['pull']['number']} needs approval"
        if req.get("first"):
            hint = "priority · " + hint
        dest = returned if state == "returned" else queue
        dest.append((("request", req["branch"]), label, req["title"], hint, age(req.get("since")), req))
    yield "Queue", queue
    if returned:
        yield "Handed back", returned

    stages = []
    for st in data.get("stages") or []:
        env = st.get("environment")
        sha = st.get("tagged") if st["state"] == "passed" else st.get("target") or st.get("tagged")
        if env:
            sha = env.get("running")
        behind = (env or st)["behind"]
        hint = "running " if env else ""
        hint += short(sha)
        if behind:
            hint += f" · {behind} behind" if env else f" · tag {behind} behind"
        if env and env.get("ready"):
            hint += " · blocked" if env.get("refused") else " · candidate"
        running = [x for x in st.get("checks") or [] if x["state"] == "running"]
        elapsed = age(running[0].get("started")) if running else ""
        stages.append((("stage", st["name"]), st["state"], st["name"], hint, elapsed, st))
    yield "Stages", stages

    workers = []
    for w in pool.get("workers") or []:
        jobs = w.get("jobs") or []
        hint = ", ".join(j["check"] for j in jobs)
        elapsed = age(jobs[0]["since"]) if jobs else ""
        workers.append((("worker", w["name"]), "busy" if jobs else "idle", w["name"], hint, elapsed, w))
    if workers:
        yield "Workers", workers

    branches = [(("branch", b["name"]), b["state"], b["title"], b["author"], age(b["time"]), b)
                for b in q.get("branches") or []]
    if branches:
        yield "Branches", branches
    yield "Recent commits", [(("commit", m["sha"]), short(m["sha"]), m["title"], m["author"], age(m["time"]), m)
                             for m in (data.get("commits") or [])[:20]]


def clip(value, width):
    """Keep control characters out of the terminal and leave room for wide glyphs."""
    text = ""
    for ch in str(value):
        ch = ch if ch.isprintable() else " "
        width -= 2 if unicodedata.east_asian_width(ch) in "WF" else 1
        if width < 0:
            return text[:-1] + "…" if text else ""
        text += ch
    return text


def draw(win, data, key, top, detail, offset, source, error):
    height, width = win.getmaxyx()
    win.erase()

    def put(y, x, s, style=0, room=None):
        if 0 <= y < height and 0 <= x < width - 1:
            limit = width - x - 1
            win.addstr(y, x, clip(s, min(limit, room if room is not None else limit)), style)

    dim, bold = c.A_DIM, c.A_BOLD
    blue = red = bold
    if c.has_colors() and "NO_COLOR" not in os.environ:
        blue, red = c.color_pair(1) | bold, c.color_pair(2) | bold
    if width < 36 or height < 9:
        put(0, 0, "Resize to 36×9 or larger · q quit")
        return [], {}, key, 0, 0
    right = width - len(source) - 2
    put(0, 1, "TRIB", blue)
    put(0, right, source, red if error else bold)
    if not data:
        put(2, 1, error or "Reading status…", red if error else dim)
        put(height - 1, 1, "q quit   r retry")
        return [], {}, key, 0, 0

    head = (data.get("commits") or [{}])[0]
    put(0, 7, f"{data['repo']} / {data['branch']}  {short(head.get('sha'))}", bold, right - 8)
    q = data.get("queue") or {}
    worker = q.get("worker") or {}
    blocks = list(groups(data))
    rows, starts, lines = [], {}, []
    for name, items in blocks:
        if items:
            starts[len(rows)] = len(lines)
        lines.append((name, len(items)))
        for row in items:
            rows.append(row)
            lines.append(row)
    ids = [row[0] for row in rows]
    index = ids.index(key) if key in ids else 0
    key = ids[index] if ids else None
    warnings = list(notes(data))
    summary = f"Watcher {worker.get('state', 'unknown')}   {len(blocks[0][1])} in line"
    held = sum(r["state"] == "held" for r in q.get("requests") or [])
    if held:
        summary += f" ({held} held)"
    returned = sum(r["state"] == "returned" for r in q.get("requests") or [])
    if returned:
        summary += f"   {returned} handed back"
    waiting = sum(((worker.get("pool") or {}).get("waiting") or {}).values())
    if waiting:
        summary += f"   {waiting} {'job' if waiting == 1 else 'jobs'} waiting"
    if q.get("landed"):
        summary += f"   Last landed in {duration(q['landed'][0]['waited'])}"
    put(1, 1, error or "  ·  ".join(warnings) or summary, red if error or warnings else dim)

    split = width >= 108 and not detail and bool(ids)
    end = width - min(48, width // 3) if split else width
    visible = height - 4
    cursor = lines.index(rows[index]) if ids else 0
    top = max(0, min(top, cursor - 1, len(lines) - visible))
    top = max(top, cursor - visible + 1)
    if not detail and not split and ids:
        identity, state, _, hint, _, item = rows[index]
        extra = item.get("why") or item.get("error") or item.get("waiting")
        if not extra and identity[0] == "request":
            extra = item["branch"]
            if state == "checking":
                running = [x["name"] for x in worker.get("checks") or [] if x["state"] == "running"]
                if running:
                    extra += "   Landing checks running · " + ", ".join(running)
        if not extra and identity[0] == "branch":
            extra = item["name"]
        put(2, 1, extra or hint, bold)
    if not detail:
        for y, line in enumerate(lines[top:top + visible], 3):
            if len(line) == 2:
                name, count = line
                label = f"{name.upper()}  {count}" if count else f"{name.upper()}  ·  empty"
                put(y, 1, label, bold)
                put(y, len(label) + 3, "─" * max(0, end - len(label) - 5), dim)
                continue
            identity, state, title, hint, elapsed, _ = line
            selected = key == identity
            if selected:
                put(y, 1, "›", blue)
            style = red if state in ("failed", "stuck", "returned") else (
                blue if state in ("checking", "busy", "queued") else dim)
            put(y, 3, state, style, 9)
            col = end - 8
            if end >= 58:
                col = min(60, int(end * .60))
                if identity[0] == "stage":
                    col = 29
                put(y, col, hint, dim, end - col - 8)
            put(y, 13, title, c.A_REVERSE | bold if selected else 0, col - 14)
            put(y, end - 7, elapsed.rjust(5), dim, 5)

    if ids and (detail or split):
        identity, state, title, _, elapsed, item = rows[index]
        x = 2 if detail else end + 2
        if split:
            for y in range(2, height - 1):
                put(y, end, "│", dim)
        body = [title, state + "  " + elapsed, "", *describe(item)]
        if identity[0] == "request":
            if state != "returned":
                body.append(f"Position  {index + 1} of {len(blocks[0][1])}")
            if state == "checking" and worker.get("checks"):
                body.extend(["", "WATCHER · LANDING CHECKS"])
                body.extend(check_lines(worker["checks"]))
        wrapped = [(s, i) for i, field in enumerate(body)
                   for s in (textwrap.wrap(field, width - x - 3) or [""])]
        offset = max(0, min(offset, len(wrapped) - visible))
        for y, (s, i) in enumerate(wrapped[offset:offset + visible], 3):
            style = red if state in ("failed", "returned", "stuck") else blue
            put(y, x, s, bold if i == 0 else style if i == 1 else 0)
        if len(wrapped) > visible:
            put(2, x, f"{offset + 1}–{offset + visible} of {len(wrapped)}", dim)

    action = "n scenario" if source.startswith("DEMO") else "r refresh"
    helptext = "Esc back   ↑↓ scroll   q quit" if detail else f"↑↓ move   Tab section   Enter details   {action}   q quit"
    if width < 64 and not detail:
        helptext = "↑↓  Tab  Enter  " + action + "  q quit"
    put(height - 1, 1, helptext, blue)
    return ids, starts, key, top, offset


def cancel(process):
    # The CLI can have a Git fetch in progress. Close the whole process group.
    try:
        os.killpg(process.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    process.communicate()


def run(win, scene):
    try:
        c.curs_set(0)
    except c.error:
        pass
    c.set_escdelay(50)
    if c.has_colors() and "NO_COLOR" not in os.environ:
        c.use_default_colors()
        c.init_pair(1, c.COLOR_CYAN, -1)
        c.init_pair(2, c.COLOR_RED, -1)
    win.timeout(250)
    data = key = process = None
    detail = False
    top = offset = next_read = 0
    error = ""
    try:
        while True:
            now = time.monotonic()
            if process is None and now >= next_read:
                cmd = [str(ROOT / "script/trib"), "status", "-json"]
                if scene:
                    cmd = ["node", "--input-type=module", "-e",
                           "import {states} from './internal/server/web/components/samples.js';"
                           "console.log(JSON.stringify(states[process.argv[1]]()))", scene]
                try:
                    process = subprocess.Popen(cmd, cwd=ROOT if scene else None, stdin=subprocess.DEVNULL,
                                               stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
                                               errors="replace", start_new_session=True)
                    started = now
                except OSError as exc:
                    error = str(exc)
                    next_read = now + REFRESH
            if process:
                try:
                    out, err = process.communicate(timeout=.05)
                    if process.returncode:
                        error = err.strip().splitlines()[-1] if err.strip() else "Could not read status"
                    else:
                        data = json.loads(out)
                        error = ""
                        received = time.monotonic()
                    process = None
                    next_read = float("inf") if scene else now + REFRESH
                except subprocess.TimeoutExpired:
                    if now - started > 30:
                        cancel(process)
                        process = None
                        error = "No response in 30s"
                        next_read = now + REFRESH
                except ValueError as exc:
                    process = None
                    error = str(exc)
                    next_read = now + REFRESH

            if scene:
                source = "DEMO · " + scene
            elif data:
                source = ("STALE" if error else "LIVE") + f" · {int(time.monotonic() - received)}s ago"
            else:
                source = "OFFLINE" if error else "CONNECTING"
            old_key = key
            ids, starts, key, top, offset = draw(win, data, key, top, detail, offset, source, error)
            if detail and key != old_key:
                detail = False
                offset = 0
                continue
            ch = win.getch()
            if ch == ord("q"):
                break
            if ch == ord("r") and not process:
                next_read = 0
            if scene and ch == ord("n") and not process and not detail:
                scene = SCENES[(SCENES.index(scene) + 1) % len(SCENES)]
                data = key = None
                error = ""
                next_read = top = offset = 0
                continue
            if not ids:
                continue
            i = ids.index(key)
            if ch in (10, 13, c.KEY_ENTER, 27):
                detail = not detail if ch != 27 else False
                offset = 0
            if ch in (c.KEY_UP, ord("k"), c.KEY_DOWN, ord("j")):
                step = -1 if ch in (c.KEY_UP, ord("k")) else 1
                if detail:
                    offset += step
                else:
                    key = ids[max(0, min(len(ids) - 1, i + step))]
            if not detail and ch in (9, c.KEY_BTAB):
                if ch == 9:
                    i = next((s for s in starts if s > i), next(iter(starts)))
                else:
                    i = next((s for s in reversed(starts) if s < i), next(reversed(starts)))
                key, top = ids[i], starts[i]
    finally:
        if process:
            cancel(process)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--demo", nargs="?", const="busy", choices=SCENES)
    try:
        c.wrapper(run, parser.parse_args().demo)
    except KeyboardInterrupt:
        pass
