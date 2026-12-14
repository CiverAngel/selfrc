// Run the iOS check harness in the local Chrome (it has MediaSource + H.264),
// iPhone-sized with touch, and screenshot at the same moments as check.sh.
// Proves the fixture decodes and the tier switch works before using CI time.
//   python -I tools/ioscheck/server.py --port 8000 --out dist/ioscheck-local &
//   node tools/webkit/harness_chrome.mjs dist/ioscheck-local
//   RUN=duo-open VP=669x951 QS="&player=wc" node tools/webkit/harness_chrome.mjs dist/ioscheck-local
//   RUN=probe PAGE=/probe.html node tools/webkit/harness_chrome.mjs dist/ioscheck-local   # WebCodecs probe
//   node tools/webkit/harness_chrome.mjs dist/frames --frames   # every 300 ms of the
//       video only: look through what the fixture shows before it leaves this PC
import { chromium, devices } from "playwright";
const out = process.argv[2] || "dist/ioscheck-local";
const frames = process.argv.includes("--frames");
const browser = await chromium.launch({ executablePath: "C:/Program Files/Google/Chrome/Application/chrome.exe" });
// VP=WxH: any screen, e.g. the iPhone Duo's (folded 466x678, open 669x951 / 951x669).
const vp = (process.env.VP || "").match(/^(\d+)x(\d+)$/);
const ctx = { ...devices[process.env.DEVICE || "iPhone 15"] };
if (vp) Object.assign(ctx, { viewport: { width: +vp[1], height: +vp[2] }, screen: { width: +vp[1], height: +vp[2] } });
const page = await (await browser.newContext(ctx)).newPage();
// SA=top,right,bottom,left: fake safe-area insets (Chrome's CDP), e.g. the iPhone
// Duo's cover in the app: SA=0,84,34,0 (right column = status bar + camera).
if (process.env.SA) {
  const [top, right, bottom, left] = process.env.SA.split(",").map(Number);
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Emulation.setSafeAreaInsetsOverride", { insets: { top, right, bottom, left } });
}
page.on("pageerror", (e) => console.log("pageerror:", e.message));
await page.goto("http://127.0.0.1:" + (process.env.PORT || 8000) + (process.env.PAGE || "/") + "?run=" + (frames ? "frames" : process.env.RUN || "local-chrome") + (process.env.QS || ""));
if (frames) {
  for (let i = 0; i < 58; i++) {
    await page.waitForTimeout(300);
    const path = `${out}/f${String(i).padStart(2, "0")}.png`;
    await page.locator("video").first().screenshot({ path, timeout: 1000 }).catch(() => {});
  }
} else {
  const at = [[2600, "1-picture"], [4000, "2-sheet"], [8500, "3-480p"], [16000, "4-720p"]];
  let t = 0;
  for (const [ms, name] of at) {
    await page.waitForTimeout(ms - t);
    t = ms;
    await page.screenshot({ path: `${out}/${process.env.RUN || "chrome"}-${name}.png` });
  }
  await page.waitForTimeout(18500 - t);
}
await browser.close();
console.log("done");
