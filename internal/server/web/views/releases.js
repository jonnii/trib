// What was released to an environment.
import { follow, stageOf, view } from "../releases.js";

export default { key: "releases", named: true, here: (page, name) => Boolean(stageOf(page.data, `releases ${name}`)), follow, draw: (page, name) => view(name) };
