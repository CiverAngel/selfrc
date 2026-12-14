// Run the iOS check harness in local WebKit (no MediaSource here, so this
// only proves the harness itself works: replay, taps, reports).
//   python -I tools/ioscheck/server.py --port 8000 --out dist/ioscheck-local &
//   node tools/webkit/harness_local.mjs
import { webkit, devices } from "playwright";
const browser = await webkit.launch();
const page = await (await browser.newContext({ ...devices["iPhone 15"] })).newPage();
page.on("pageerror", (e) => console.log("pageerror:", e.message));
await page.goto("http://127.0.0.1:8000/?run=local-webkit");
await page.waitForTimeout(18500);
await browser.close();
console.log("done");
