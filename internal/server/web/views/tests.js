// Single tests that need a look.
import { follow, view } from "../tests.js";

export default { key: "tests", instead: "events", here: page => Boolean(page.data.test_book), follow, draw: () => view() };
