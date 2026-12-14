// Screenshots of the controller app's own pages (login, device list) on demo
// data, at any screen sizes: the same files the APK / IPA pack.
//   node tools/webkit/ui_shots.mjs dist/ui-shots 466x678 669x951 951x669 375x667
// WxH@top,right,bottom,left also fakes the safe-area insets (Chrome's CDP), e.g.
// the iPhone Duo's cover in the app: 466x678@0,84,34,0. Anything that is not
// full width but reaches into a side inset is printed ("into safe area").
// Shots per size: login, list, sheet (a phone's settings), sheet-dark.
import { chromium } from "playwright";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
const [out, ...sizes] = process.argv.slice(2);
const files = { "/": "controller/ui/index.html", "/ui.css": "controller/ui/ui.css", "/ui.js": "controller/ui/ui.js",
  "/app.css": "internal/web/static/app.css", "/theme.js": "internal/web/static/theme.js", "/squircle.js": "internal/web/static/squircle.js" };
const types = { ".html": "text/html; charset=utf-8", ".css": "text/css", ".js": "text/javascript" };
const srv = http.createServer((q, r) => {
  const f = files[new URL(q.url, "http://x").pathname] || files["/" + path.basename(new URL(q.url, "http://x").pathname)];
  if (!f) { r.writeHead(404); r.end(); return; }
  r.writeHead(200, { "Content-Type": types[path.extname(f)] }); r.end(fs.readFileSync(f));
}).listen(0, "127.0.0.1");
await new Promise((ok) => srv.on("listening", ok));
const port = srv.address().port;
fs.mkdirSync(out, { recursive: true });
const browser = await chromium.launch({ executablePath: "C:/Program Files/Google/Chrome/Application/chrome.exe" });
for (const s of sizes) {
  const [size, sa] = s.split("@");
  const [w, h] = size.split("x").map(Number);
  const [top, right, bottom, left] = (sa || "0,0,0,0").split(",").map(Number);
  for (const [name, q] of [["login", ""], ["list", "?demo=list"], ["sheet", "?demo=list"], ["sheet-dark", "?demo=list"]]) {
    const page = await (await browser.newContext({ viewport: { width: w, height: h }, deviceScaleFactor: 2, isMobile: true, hasTouch: true })).newPage();
    page.on("pageerror", (e) => console.log("pageerror", s, name, e.message));
    if (sa) await (await page.context().newCDPSession(page)).send("Emulation.setSafeAreaInsetsOverride", { insets: { top, right, bottom, left } });
    if (name.endsWith("-dark")) await page.addInitScript(() => { try { localStorage.setItem("theme", "dark"); } catch (e) { /* ignore */ } });
    await page.goto(`http://127.0.0.1:${port}/${q}`);
    await page.waitForTimeout(1800);
    if (name.startsWith("sheet")) { // one phone's settings sheet
      await page.click("#devs .row .info");
      await page.waitForTimeout(800);
    }
    await page.screenshot({ path: `${out}/${name}-${s.replace(/[@,]/g, "_")}.png` });
    const into = await page.evaluate(([l, r]) => [...document.querySelectorAll("body *")].filter((e) => {
      const b = e.getBoundingClientRect(), st = getComputedStyle(e);
      return b.width && b.height && b.width < innerWidth - 1 && st.visibility !== "hidden" && b.bottom > 0 && b.top < innerHeight &&
        (b.right > innerWidth - r + 1 || b.left < l - 1);
    }).slice(0, 5).map((e) => e.tagName.toLowerCase() + "." + [...e.classList].join(".")), [left, right]);
    if (into.length) console.log("into safe area", s, name, into.join(" "));
    const over = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
    if (over > 1) console.log("too wide", s, name, over);
    await page.close();
  }
}
await browser.close(); srv.close();
console.log("done");
