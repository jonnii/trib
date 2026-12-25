// One worker: what it runs, and what it ran before.
import { viewOne } from "../workers.js";

export default { key: "worker", named: true, here: (page, name) => Boolean(name), draw: (page, name) => viewOne(page.data, name) };
