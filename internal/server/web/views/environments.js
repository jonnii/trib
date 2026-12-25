// The environments side by side. Promoting is part of it, so the page doesn't offer it above.
import { view } from "../environments.js";

export default { key: "environments", instead: "events", here: page => page.data.stages.some(s => s.environment), draw: page => view(page.data) };
