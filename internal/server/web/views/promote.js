// What a promotion would change.
import { view as viewPromotion } from "../promote.js";
import { view } from "../view.js";

export default { key: "promote", about: () => ({ stage: view.stage }), draw: page => viewPromotion(page.data) };
