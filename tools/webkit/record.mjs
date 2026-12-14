// Record a real stream from the USB dev instance, including tier switches,
// as a replay fixture for the iOS checks (tools/ioscheck).
//
//   bash tools/devphone.sh            # dev instance on http://localhost:18090
//   node tools/webkit/record.mjs      # -> tools/ioscheck/fixture.json
//
// Keep the phone screen moving meanwhile (the dev instance sends nothing for
// a still screen). The fixture is a list of segments: segment 0 is what the
// phone sends after connecting, segment i>0 is what it sends after the page
// asked for tier `tier`.
import { webkit } from "playwright";
import { writeFileSync, mkdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const BASE = process.env.SELFRC_DEV || "http://localhost:18090";
const PASS = process.env.SELFRC_DEV_PASS || "devtest-482913"; // dev instance only
const PLAN = [{ tier: 0, ms: 5000 }, { tier: 480, ms: 6000 }, { tier: 720, ms: 6000 }];

const here = dirname(fileURLToPath(import.meta.url));
const out = join(here, "..", "ioscheck", "fixture.json");

const browser = await webkit.launch();
const page = await (await browser.newContext()).newPage();
await page.goto(BASE + "/static/login.html");
const auth = await page.evaluate(async (pass) => {
  const me = await (await fetch("/api/me")).json();
  if (me.authed) return "already";
  const path = me.setup ? "/api/setup" : "/api/login";
  const r = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ pass }) });
  return path + " " + r.status;
}, PASS);
console.log("auth:", auth);

const segs = await page.evaluate(async (plan) => {
  const b64 = (u8) => { let s = ""; for (let i = 0; i < u8.length; i += 0x8000) s += String.fromCharCode.apply(null, u8.subarray(i, i + 0x8000)); return btoa(s); };
  const segs = [];
  let cur = null, t0 = 0, n = 0;
  const ws = new WebSocket("ws://" + location.host + "/ws");
  ws.binaryType = "arraybuffer";
  ws.onmessage = (e) => {
    if (!cur) return;
    const t = Math.round(performance.now() - t0);
    if (typeof e.data === "string") { cur.msgs.push({ t, s: e.data }); return; }
    const u8 = new Uint8Array(e.data);
    if (u8[0] !== 0) ws.send(JSON.stringify({ t: "ack", n: ++n }));
    cur.msgs.push({ t, b: b64(u8) });
  };
  await new Promise((r) => { ws.onopen = r; });
  for (const step of plan) {
    cur = { tier: step.tier, msgs: [] };
    t0 = performance.now();
    segs.push(cur);
    if (step.tier) ws.send(JSON.stringify({ t: "tier", v: step.tier }));
    await new Promise((r) => setTimeout(r, step.ms));
  }
  ws.close();
  return segs;
}, PLAN);

for (const s of segs) {
  const bin = s.msgs.filter((m) => m.b);
  const kinds = bin.reduce((a, m) => { const k = atob(m.b.slice(0, 4)).charCodeAt(0); a[k] = (a[k] || 0) + 1; return a; }, {});
  const inits = s.msgs.filter((m) => m.s && m.s.includes('"init"')).map((m) => m.s);
  console.log(`tier ${s.tier || "start"}: ${s.msgs.length} msgs, binary kinds ${JSON.stringify(kinds)}, ${Math.round(bin.reduce((a, m) => a + m.b.length * 0.75, 0) / 1024)} KB, init ${inits.join(" ")}`);
}
mkdirSync(dirname(out), { recursive: true });
writeFileSync(out, JSON.stringify(segs));
console.log("wrote", out);
await browser.close();
