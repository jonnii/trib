// Single tests that need a look.
import { act, follow, view } from "../tests.js";

export default { key: "tests", instead: "events", here: page => Boolean(page.data.test_book), follow, act, draw: page => view(page.data) };
