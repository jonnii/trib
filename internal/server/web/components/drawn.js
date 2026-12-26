// The sample replies are local, but reading a body still takes time. A status
// reply can start more reads, for instance for events or for each project.
let reading = 0;
function track(body) {
  reading++;
  return body.finally(() => reading--);
}

export class Answer extends Response {
  json() { return track(super.json()); }
  text() { return track(super.text()); }
}

const frame = () => new Promise(requestAnimationFrame);

// Give the resize observers a turn to redraw at the final width before measuring.
export async function drawn() {
  let quiet = 0;
  while (quiet < 2) {
    await frame();
    quiet = reading ? 0 : quiet + 1;
  }
}

// A press may take another turn, for example when going back in the history.
export async function until(happened) {
  const end = performance.now() + 2000;
  do {
    await frame();
    if (!reading && happened()) return true;
  } while (performance.now() < end);
  return false;
}
