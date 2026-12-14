// Tap through the console like a finger on an iPhone, in real WebKit, against
// the USB dev instance. Screenshots go to dist/shots/wk-*.png.
//
//   bash tools/devphone.sh && node tools/webkit/ui_check.mjs [--sq] [--app]
//     --sq   force the squircle fallback (what iOS 17/18 and old WebViews get)
//     --app  add the SelfRC app's UA marker (back button shows)
//     --light paint the picture area white, like a light Android screen
// Note: this WebKit build has no MediaSource, so there is no picture here;
// the media side is checked in the iOS simulator (tools/ioscheck).
import { webkit, devices } from "playwright";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const BASE = process.env.SELFRC_DEV || "http://localhost:18090";
const PASS = process.env.SELFRC_DEV_PASS || "devtest-482913";
const sq = process.argv.includes("--sq");
const app = process.argv.includes("--app");
const light = process.argv.includes("--light");
const shots = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "dist", "shots");
const tag = (sq ? "sq-" : "") + (app ? "app-" : "") + (light ? "light-" : "");

const dev = devices["iPhone 15"];
const browser = await webkit.launch();
const ctx = await browser.newContext({ ...dev, userAgent: dev.userAgent + (app ? " SelfRCApp/1" : "") });
const page = await ctx.newPage();
const sent = [], got = [];
page.on("websocket", (ws) => {
  ws.on("framesent", (f) => { if (typeof f.payload === "string" && !f.payload.includes('"ack"')) sent.push(f.payload); });
  ws.on("framereceived", (f) => { if (typeof f.payload === "string") got.push(f.payload); });
});
page.on("pageerror", (e) => console.log("pageerror:", e.message));

await page.goto(BASE + "/static/login.html");
console.log("auth:", await page.evaluate(async (pass) => {
  const me = await (await fetch("/api/me")).json();
  if (me.authed) return "already";
  const r = await fetch(me.setup ? "/api/setup" : "/api/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ pass }) });
  return r.status;
}, PASS));
await page.goto(BASE + "/" + (sq ? "?sq=force" : ""));
// CSP forbids injected stylesheets; CSSOM writes from script are fine.
if (light) await page.evaluate(() => { document.getElementById("screen").style.background = "#f2f2f7"; document.getElementById("veil").style.display = "none"; });
await page.waitForTimeout(3200); // the first-visit hint shows after 2.5 s

const box = async (sel) => page.evaluate((sel) => {
  const el = document.querySelector(sel);
  if (!el) return "missing";
  const r = el.getBoundingClientRect(), cs = getComputedStyle(el);
  return { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height), display: cs.display, position: cs.position, opacity: cs.opacity, visibility: cs.visibility, z: cs.zIndex };
}, sel);
const info = async (label) => {
  console.log("--", label, "| html.sq:", await page.evaluate(() => document.documentElement.classList.contains("sq")), "| body:", await page.evaluate(() => document.body.className));
  for (const s of ["#ctlBtn", ".tabbar", "#moreBtn", ".c-mtop", "#sheet", ".tierSeg", ".app-back"]) console.log("  ", s, JSON.stringify(await box(s)));
};

await info("start");
await page.screenshot({ path: join(shots, `wk-${tag}1-start.png`) });
await page.tap("#ctlBtn");
await page.waitForTimeout(600);
await info("after tapping ctlBtn");
await page.screenshot({ path: join(shots, `wk-${tag}2-ctl.png`) });
await page.tap("#tierBtn");
await page.waitForTimeout(800);
await page.screenshot({ path: join(shots, `wk-${tag}3-more.png`) });
const tierBtn = '#sheet .tierSeg button[data-v="480"]';
console.log("tier button in sheet:", JSON.stringify(await box(tierBtn)));
await page.tap(tierBtn);
await page.waitForTimeout(4000);
await page.screenshot({ path: join(shots, `wk-${tag}4-tier.png`) });
console.log("sent:", sent.filter((s) => !s.includes('"touch"')).join(" "));
const tiers = got.filter((s) => s.includes('"stat"')).map((s) => JSON.parse(s).tier).filter(Boolean);
console.log("tier reported by phone (last 3 stats):", tiers.slice(-3).join(","));
await browser.close();
