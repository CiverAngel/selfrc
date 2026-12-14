// iOS check harness: replaces the console's WebSocket with a replay of a real
// recorded stream (fixture.json, from tools/webkit/record.mjs), drives the
// page like a user (show bars → 画质 → 480p → 720p), and reports what the
// player does every 500 ms to the harness server (server.py).
// Loaded before console.js by server.py; never part of the product.
(function () {
  "use strict";
  const RUN = new URLSearchParams(location.search).get("run") || "run";
  const t0 = performance.now();
  const now = () => Math.round(performance.now() - t0);
  const report = (o) => {
    o.at = now();
    try { navigator.sendBeacon("/report?run=" + RUN, JSON.stringify(o)); } catch (e) { /* ignore */ }
  };
  window.addEventListener("error", (e) => report({ ev: "error", msg: String(e.message) }));
  window.addEventListener("unhandledrejection", (e) => report({ ev: "rejection", msg: String(e.reason) }));

  const fixture = fetch("/fixture.json").then((r) => r.json());
  const bytes = (b64) => { const s = atob(b64); const u = new Uint8Array(s.length); for (let i = 0; i < s.length; i++) u[i] = s.charCodeAt(i); return u.buffer; };

  // The page only uses /api/me when the socket closes.
  const realFetch = window.fetch.bind(window);
  window.fetch = (url, opts) => String(url).indexOf("/api/me") >= 0
    ? Promise.resolve(new Response('{"authed":true}', { headers: { "Content-Type": "application/json" } }))
    : realFetch(url, opts);

  class ReplaySocket {
    constructor(url) {
      // The controller app's per-phone settings ride on the URL (?tier=…&off=…).
      report({ ev: "ws", q: String(url).split("?")[1] || "" });
      this.readyState = 0;
      this.binaryType = "blob";
      this.timers = [];
      fixture.then((fx) => {
        this.fx = fx;
        this.readyState = 1;
        if (this.onopen) this.onopen({});
        this.play(0);
      });
    }
    play(i) {
      this.timers.forEach(clearTimeout);
      this.timers = [];
      report({ ev: "segment", tier: this.fx[i].tier || "start" });
      for (const m of this.fx[i].msgs) {
        this.timers.push(setTimeout(() => {
          if (this.readyState !== 1 || !this.onmessage) return;
          this.onmessage({ data: m.s !== undefined ? m.s : bytes(m.b) });
        }, m.t));
      }
    }
    send(s) {
      const m = JSON.parse(s);
      if (m.t === "ack") return;
      if (m.t === "env") { report({ ev: "env", s: m.s }); return; }
      report({ ev: "sent", msg: s });
      if (m.t === "tier") {
        const i = this.fx.findIndex((x) => x.tier === m.v);
        if (i > 0) this.play(i);
      }
    }
    close() {
      this.readyState = 3;
      this.timers.forEach(clearTimeout);
      report({ ev: "closed" });
      if (this.onclose) this.onclose({});
    }
  }
  window.WebSocket = ReplaySocket;

  // Probe the player.
  let sa = null; // reads env(safe-area-inset-top): >0 in the app (status bar hidden, island / notch still there)
  const topBar = () => {
    if (!sa) {
      sa = document.createElement("div");
      sa.style.cssText = "position:fixed;left:0;top:0;width:1px;height:env(safe-area-inset-top);visibility:hidden;pointer-events:none";
      document.body.appendChild(sa);
    }
    const h = document.querySelector(".c-mtop");
    const r = h && getComputedStyle(h).display !== "none" ? h.getBoundingClientRect() : null;
    return [Math.round(sa.getBoundingClientRect().height), r ? Math.round(r.top) : null];
  };
  // All four safe-area insets, and what reaches into the side ones (the iPhone
  // Duo's cover keeps an 84pt column on the right for the camera, 2026-12-12).
  let sa4 = null;
  const sides = () => {
    if (!sa4) {
      sa4 = document.createElement("div");
      sa4.style.cssText = "position:fixed;left:0;top:0;width:0;height:0;visibility:hidden;pointer-events:none;" +
        "padding:env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left)";
      document.body.appendChild(sa4);
    }
    const cs = getComputedStyle(sa4);
    const ins = ["Top", "Right", "Bottom", "Left"].map((k) => Math.round(parseFloat(cs["padding" + k]) || 0));
    const into = [];
    for (const [sel, name] of [[".c-mtop", "top bar"], ["#ctlBtn", "round button"], [".tabbar", "bottom bar"], ["#screen", "picture"], ["#sheet", "sheet"], ["#toast", "toast"]]) {
      const el = document.querySelector(sel);
      if (!el) continue;
      const st = getComputedStyle(el);
      if (st.display === "none" || st.visibility === "hidden") continue;
      const r = el.getBoundingClientRect();
      if (!r.width) continue;
      const over = Math.max(Math.round(r.right - (innerWidth - ins[1])), Math.round(ins[3] - r.left));
      if (over > 1) into.push(name + " " + over + "px");
    }
    return { sa: ins, into: into.length ? into : null };
  };
  // Brightness of the middle of the picture (the fixture is a white settings
  // page): catches a picture that "plays" but is black (iOS 16.4, 2026-12-12).
  const lc = document.createElement("canvas");
  lc.width = 16; lc.height = 32;
  const lx = lc.getContext("2d");
  const lum = (el) => {
    try {
      lx.drawImage(el, 0, 0, 16, 32);
      const d = lx.getImageData(4, 8, 8, 16).data;
      let s = 0;
      for (let i = 0; i < d.length; i += 4) s += 0.299 * d[i] + 0.587 * d[i + 1] + 0.114 * d[i + 2];
      return Math.round(s / (d.length / 4));
    } catch (e) { return null; }
  };
  setInterval(() => {
    const v = document.getElementById("video");
    const c = document.getElementById("wcv"); // the WebCodecs player's canvas (iOS < 17.1, or ?player=wc)
    const veil = document.getElementById("veil");
    if (!v) return;
    const wc = c && !c.hidden;
    const q = v.getVideoPlaybackQuality ? v.getVideoPlaybackQuality() : null;
    const ms = window.MediaSource ? "MediaSource" : window.ManagedMediaSource ? "ManagedMediaSource" : "none";
    report(Object.assign({
      ms: wc ? "WebCodecs (" + ms + " " + (window.VideoDecoder ? "+VideoDecoder" : "no VideoDecoder") + ")" : ms,
    }, wc ? {
      vw: c.frames ? c.width : 0, vh: c.frames ? c.height : 0, rs: c.frames ? 4 : 0, paused: false, ct: null, buf: null,
      frames: c.frames || 0, dropped: -1, err: c.lastError || null, // console.js wc.note(): what the decoder last complained about
    } : {
      vw: v.videoWidth, vh: v.videoHeight, rs: v.readyState, paused: v.paused,
      ct: Math.round(v.currentTime * 100) / 100,
      buf: v.buffered.length ? [Math.round(v.buffered.start(0) * 100) / 100, Math.round(v.buffered.end(v.buffered.length - 1) * 100) / 100] : null,
      frames: q ? q.totalVideoFrames : -1, dropped: q ? q.droppedVideoFrames : -1,
    }, {
      veil: veil && !veil.hidden ? document.getElementById("veilText").textContent : "",
      ctlBtn: (() => { const b = document.getElementById("ctlBtn"); if (!b) return "missing"; const r = b.getBoundingClientRect(); return getComputedStyle(b).display === "none" || !r.width ? "hidden" : [Math.round(r.x), Math.round(r.y), Math.round(r.width)]; })(),
      tierTab: (document.querySelector('[data-bind="tier"]') || {}).textContent,
      top: topBar(), // [safe area top, top bar's top or null when hidden]
      vp: [innerWidth, innerHeight],
      lum: wc ? (c.frames ? lum(c) : null) : (v.videoWidth ? lum(v) : null),
      ...sides(),
      // Phone layout: empty space between the picture and the bottom bar when the
      // picture's height (not the width) is what limits it; null otherwise.
      // 2026-12-12: the user saw ~80px of nothing there on a small iPhone.
      // Keys on the right (body.keys-right): space between the picture and the bottom edge.
      gap: (() => {
        const sc = document.getElementById("screen").getBoundingClientRect();
        const stEl = document.querySelector(".stage"), st = stEl.getBoundingClientRect(), sst = getComputedStyle(stEl);
        const bar = document.querySelector(".tabbar");
        const inner = st.width - parseFloat(sst.paddingLeft) - parseFloat(sst.paddingRight);
        if (innerWidth > 760 || !bar || !sc.height || sc.width > inner - 4) return null;
        if (document.body.classList.contains("keys-right")) return Math.round(innerHeight - sides().sa[2] - sc.bottom);
        return Math.round(bar.getBoundingClientRect().top - sc.bottom);
      })(),
      side: document.body.classList.contains("keys-right"),
      // Where the picture box is on screen: [x, y, w, h]. 0 wide = nothing shows
      // (2026-12-12: a class named "side" hid the whole body and every number above still looked fine).
      box: (() => { const r = document.getElementById("screen").getBoundingClientRect(); return [Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height)]; })(),
      // Pieces that cover each other: [what/what px], null when none.
      hit: (() => {
        const vis = (sel) => {
          const el = document.querySelector(sel);
          if (!el) return null;
          const st = getComputedStyle(el);
          if (st.display === "none" || st.visibility === "hidden") return null;
          const r = el.getBoundingClientRect();
          return r.width && r.height ? r : null;
        };
        const parts = [["picture", vis("#screen")], ["keys", vis(".tabbar")], ["round button", vis("#ctlBtn")], ["top bar", vis(".c-mtop")]];
        const out = [];
        for (let i = 0; i < parts.length; i++) for (let j = i + 1; j < parts.length; j++) {
          const a = parts[i][1], b = parts[j][1];
          if (!a || !b) continue;
          const x = Math.min(a.right, b.right) - Math.max(a.left, b.left), y = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
          if (x > 1 && y > 1) out.push(parts[i][0] + "/" + parts[j][0] + " " + Math.round(Math.min(x, y)) + "px");
        }
        return out.length ? out : null;
      })(),
      over: (() => { // [px, what] when the picture or the page reaches below the screen, else null
        const sc = document.getElementById("screen").getBoundingClientRect();
        const page = document.documentElement.scrollHeight;
        const o = Math.max(Math.round(sc.bottom - innerHeight), page - innerHeight);
        return o > 1 ? [o, sc.bottom > innerHeight + 1 ? "picture" : "page"] : null;
      })(),
    }));
  }, 500);

  // Drive it like a user.
  const tap = (sel, name) => {
    const el = document.querySelector(sel);
    report({ ev: "tap", what: name, found: !!el });
    if (el) el.click();
  };
  setTimeout(() => tap("#ctlBtn", "show bars"), 3000);
  setTimeout(() => tap("#tierBtn", "画质 tab"), 3600);
  setTimeout(() => tap('#sheet .tierSeg button[data-v="480"]', "480p"), 4200);
  setTimeout(() => tap('#sheet .tierSeg button[data-v="720"]', "720p"), 10500);
  setTimeout(() => tap("#sheetClose", "close sheet"), 12500);
  setTimeout(() => report({ ev: "done" }), 17500);
})();
