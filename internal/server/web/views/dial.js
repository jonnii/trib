// What is behind one of the dials.
import { follow, view } from "../behind.js";

export default { key: "dial", named: true, here: (page, name) => page.measured.some(d => d.key === name), follow, draw: (page, name) => view(page.data, name) };
