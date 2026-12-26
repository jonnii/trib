// All workers: what each one runs, and what waits for one.
import { poolOf, view } from "../workers.js";

export default { key: "workers", instead: "events", here: page => Boolean(poolOf(page.data)), draw: page => view(page.data) };
