(function () {
  "use strict";
  const $ = (id) => document.getElementById(id);
  const $$ = (sel) => Array.from(document.querySelectorAll(sel));
  const root = document.documentElement;
  const video = $("video");
  const screen = $("screen");
  // desk.html: the other end is a computer (mouse and keyboard), not a phone.
  const DESK = document.body.classList.contains("desk");
  const HOST = DESK ? "电脑" : "家里的手机";

  // ---------- small helpers ----------
  function bind(name, text) { $$('[data-bind="' + name + '"]').forEach((el) => { el.textContent = text; }); }

  let toastTimer;
  function toast(text, kind) {
    const t = $("toast");
    t.className = "toast frost bar " + (kind || "");
    t.querySelector(".ic").innerHTML = kind === "bad"
      ? '<svg viewBox="0 0 24 24"><path d="M7 7l10 10M17 7 7 17"/></svg>'
      : '<svg viewBox="0 0 24 24"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>';
    t.querySelector(".tx").textContent = text;
    requestAnimationFrame(() => t.classList.add("in"));
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.classList.remove("in"), 2200);
  }

  function veil(text, isErr) {
    const v = $("veil");
    if (!text) { v.hidden = true; return; }
    v.hidden = false;
    v.classList.toggle("err", !!isErr);
    v.querySelector(".spin").hidden = !!isErr;
    $("veilText").textContent = text;
  }

  // ---------- theme ----------
  function setTheme(d) {
    root.dataset.theme = d;
    try { localStorage.setItem("theme", d); } catch (e) { /* private mode */ }
    $("darkSw").checked = d === "dark";
  }
  $("darkSw").checked = root.dataset.theme === "dark";
  $$(".theme-btn").forEach((b) => { b.onclick = () => setTheme(root.dataset.theme === "dark" ? "light" : "dark"); });
  $("darkSw").onchange = (e) => setTheme(e.target.checked ? "dark" : "light");

  // ---------- video: fragmented MP4 through Media Source Extensions ----------
  // Binary messages start with a kind byte: 0 init segment, 1 frame, 2 key frame.
  const KIND_INIT = 0, KIND_KEY = 2;
  const TIMESCALE = 90000; // matches fmp4.Timescale on the phone
  const LEAD = 0.25;       // seconds the player clock runs ahead of the newest frame

  function bufEnd(b) { return b.length ? b.end(b.length - 1) : 0; }

  // Start time (seconds) of a fragment, read from its tfdt box.
  function fragTime(b) {
    for (let i = 4; i + 16 <= b.length && i < 160; i++) {
      if (b[i] === 0x74 && b[i + 1] === 0x66 && b[i + 2] === 0x64 && b[i + 3] === 0x74) {
        const dv = new DataView(b.buffer, b.byteOffset + i + 4, 12);
        const t = dv.getUint8(0) === 1 ? dv.getUint32(4) * 4294967296 + dv.getUint32(8) : dv.getUint32(4);
        return t / TIMESCALE;
      }
    }
    return -1;
  }

  const player = {
    ms: null, sb: null, codec: "", queue: [], lastTrim: 0,
    keys: [],         // start times of buffered key frames, oldest first
    appending: null,  // what the SourceBuffer is busy with
    stuck: 0,         // frames appended in a row that did not show up in buffered
    waitKey: false,   // dropping frames until the next key frame
    lastPts: -1,      // start time of the newest frame

    reset() {
      this.ms = null; this.sb = null; this.codec = ""; this.queue = [];
      this.keys = []; this.appending = null; this.stuck = 0; this.waitKey = false; this.lastPts = -1;
      video.removeAttribute("src");
      video.load();
    },

    init(codec) {
      const type = 'video/mp4; codecs="' + codec + '"';
      this.queue = [];
      if (this.sb && this.codec === codec) return;
      if (this.sb && this.sb.changeType) {
        try { this.sb.changeType(type); this.codec = codec; return; } catch (e) { /* fall through */ }
      }
      // iPhone (iOS 17.1+) only has ManagedMediaSource; everything else keeps MediaSource.
      const MS = window.MediaSource || window.ManagedMediaSource;
      if (!MS || !MS.isTypeSupported(type)) {
        throw new Error("这个浏览器放不了这种画面（" + codec + "）");
      }
      this.reset();
      this.codec = codec;
      // ManagedMediaSource refuses to attach unless AirPlay is off.
      if (MS !== window.MediaSource) video.disableRemotePlayback = true;
      const ms = new MS();
      this.ms = ms;
      const url = URL.createObjectURL(ms);
      video.src = url;
      ms.addEventListener("sourceopen", () => {
        URL.revokeObjectURL(url);
        if (this.ms !== ms) return;
        this.sb = ms.addSourceBuffer(type);
        this.sb.mode = "segments";
        this.sb.addEventListener("updateend", () => this.appended());
        this.sb.addEventListener("error", () => { this.reset(); requestRestart(); });
        this.pump();
      }, { once: true });
    },

    push(kind, bytes) {
      if (!this.codec) return; // media before init: ignore
      if (kind === KIND_KEY) this.waitKey = false;
      else if (this.waitKey && kind !== KIND_INIT) return;
      this.queue.push({ kind: kind, bytes: bytes });
      if (this.queue.length > 120) {
        // The tab fell far behind (it was busy or hidden): skip to a fresh key frame.
        this.queue = this.queue.filter((m) => m.kind === KIND_INIT);
        this.waitKey = true;
        send({ t: "kf" });
      }
      this.pump();
    },

    pump() {
      const sb = this.sb;
      if (!sb || sb.updating || !this.ms || this.ms.readyState !== "open") return;
      if (this.trim(false)) return;
      const next = this.queue.shift();
      if (!next) { this.chase(); return; }
      this.appending = next.kind === KIND_INIT ? null
        : { key: next.kind === KIND_KEY, time: fragTime(next.bytes), endBefore: bufEnd(sb.buffered) };
      try {
        sb.appendBuffer(next.bytes);
      } catch (e) {
        this.appending = null;
        if (e.name === "QuotaExceededError" && sb.buffered.length) {
          this.queue.unshift(next);
          if (!this.trim(true)) { this.reset(); requestRestart(); }
        } else {
          this.reset();
          requestRestart();
        }
      }
    },

    appended() {
      const a = this.appending;
      this.appending = null;
      if (a && this.sb) {
        if (a.key && a.time >= 0) this.keys.push(a.time);
        if (bufEnd(this.sb.buffered) > a.endBefore) {
          this.stuck = 0;
          if (a.time > this.lastPts) this.lastPts = a.time;
        } else if (++this.stuck >= 4) {
          // The browser is throwing frames away (it lost the key frame they
          // build on): ask the phone for a new one.
          this.stuck = 0;
          send({ t: "kf" });
        }
      }
      this.pump();
    },

    // Drop old video now and then, but never the key frame the picture on
    // screen builds on: the browser would then drop every frame after it too.
    trim(force) {
      const sb = this.sb;
      const b = sb.buffered;
      if (!b.length) return false;
      const now = performance.now();
      if (!force && now - this.lastTrim < 4000) return false;
      this.lastTrim = now;
      const start = b.start(0);
      const t = Math.min(video.currentTime, this.lastPts);
      let k = -1;
      for (const x of this.keys) if (x <= t + 0.001) k = x;
      if (k < 0 || k - start < (force ? 0.5 : 6)) return false;
      this.keys = this.keys.filter((x) => x >= k);
      try { sb.remove(start, k - 0.005); return true; } catch (e) { return false; }
    },

    // Stay at the live edge: we want the newest frame, not smooth playback.
    // Every frame is stamped with the time it left the phone and lasts until
    // the next one replaces it, so the trick is to keep the clock ahead of
    // the newest frame: each new frame is then already due when it lands and
    // shows at once, however unevenly the network delivers them. The margin
    // (LEAD) absorbs that unevenness; only a frame that arrives well ahead of
    // the clock makes it jump forward.
    chase() {
      const p = this.lastPts;
      if (p < 0 || !video.buffered.length) return;
      const lead = video.currentTime - p;
      if (lead < -0.05 || lead > 600) {
        video.currentTime = p + LEAD;
      }
      video.playbackRate = video.currentTime - p < LEAD / 2 ? 1.1 : 1;
      if (video.paused) {
        video.play().catch(() => veil("点一下画面开始播放"));
      }
    }
  };

  setInterval(() => player.chase(), 500);

  // ---------- video, plan B: WebCodecs onto a canvas ----------
  // iPhones before iOS 17.1 have no MediaSource of any kind, but iOS 16.4+
  // has WebCodecs (iPhone 8 / X and later can all reach 16.7): decode each
  // frame ourselves and draw it on a canvas lying where the <video> would.
  // `?player=wc` forces this path, for tests on browsers that have both.
  const canvas = $("wcv");
  const forceWC = new URLSearchParams(location.search).get("player") === "wc";

  // The child boxes of an MP4 box: [{type, start (payload), end}].
  function boxes(b, from, to) {
    const out = [];
    const dv = new DataView(b.buffer, b.byteOffset, b.byteLength);
    for (let i = from; i + 8 <= to;) {
      let size = dv.getUint32(i), head = 8;
      if (size === 1 && i + 16 <= to) { size = dv.getUint32(i + 8) * 4294967296 + dv.getUint32(i + 12); head = 16; }
      else if (size === 0) size = to - i;
      if (size < head || i + size > to) break;
      out.push({ type: String.fromCharCode(b[i + 4], b[i + 5], b[i + 6], b[i + 7]), start: i + head, end: i + size });
      i += size;
    }
    return out;
  }

  // The decoder configuration record (avcC / hvcC) from an init segment:
  // moov > trak > mdia > minf > stbl > stsd > avc1 > avcC.
  function codecConfig(b) {
    let level = boxes(b, 0, b.length);
    for (const want of ["moov", "trak", "mdia", "minf", "stbl", "stsd"]) {
      const x = level.find((y) => y.type === want);
      if (!x) return null;
      level = boxes(b, want === "stsd" ? x.start + 8 : x.start, x.end); // stsd: version, flags, entry count
    }
    const entry = level[0]; // avc1 / hvc1 ...: 78 bytes of visual sample entry, then child boxes
    const cfg = entry && boxes(b, entry.start + 78, entry.end).find((y) => y.type === "avcC" || y.type === "hvcC");
    return cfg ? b.slice(cfg.start, cfg.end) : null;
  }

  // One frame's data: the payload of the fragment's mdat box.
  function frameData(b) {
    const m = boxes(b, 0, b.length).find((y) => y.type === "mdat");
    return m ? b.subarray(m.start, m.end) : null;
  }

  // H.264 as start-code ("Annex B") stream: the other layout WebCodecs takes,
  // with SPS/PPS in front of each key frame instead of a description.
  // avcC: version, profile, compat, level, 0xFC|lengthSize-1, 0xE0|#SPS, (len16 SPS)*, #PPS, (len16 PPS)*
  function avcParams(c) {
    const nal = [];
    let i = 5;
    for (let pass = 0; pass < 2; pass++) {
      const n = pass === 0 ? c[i++] & 31 : c[i++];
      for (let k = 0; k < n && i + 2 <= c.length; k++) {
        const len = (c[i] << 8) | c[i + 1];
        i += 2;
        nal.push(c.subarray(i, i + len));
        i += len;
      }
    }
    return { nal: nal, lenSize: (c[4] & 3) + 1 };
  }
  function annexB(sample, lenSize, front) {
    const parts = front ? front.slice() : [];
    for (let i = 0; i + lenSize <= sample.length;) {
      let n = 0;
      for (let k = 0; k < lenSize; k++) n = n * 256 + sample[i + k];
      i += lenSize;
      parts.push(sample.subarray(i, Math.min(i + n, sample.length)));
      i += n;
    }
    const out = new Uint8Array(parts.reduce((a, p) => a + 4 + p.length, 0));
    let o = 0;
    for (const p of parts) { out[o + 3] = 1; out.set(p, o + 4); o += 4 + p.length; }
    return out;
  }

  // Which layout this browser decodes: "avcc" (with description) first; if
  // that never yields a frame, "annexb". Kept across reconnects.
  let wcLayout = new URLSearchParams(location.search).get("wclayout") || "avcc";

  // How a decoded frame gets onto the canvas. iOS 16.4 (simulator, 2026-12-12)
  // drew VideoFrames into the canvas but never told the screen: the screen kept
  // the first frame after each size change (black after every tier switch)
  // while getImageData saw the right picture. "nudge" (default): draw the frame,
  // then an invisible fill over the whole canvas, which does mark it changed.
  // "bitmap": through createImageBitmap. "frame": the frame alone.
  const wcDraw = new URLSearchParams(location.search).get("wcdraw") || "nudge";

  const wc = {
    dec: null, codec: "", gen: 0, waitKey: true, frames: 0, fails: 0,
    pending: null, // frames that came while the decoder was being set up
    ctx: null, params: null, layoutFrames: 0, useBitmap: false,

    reset() {
      this.gen++;
      if (this.dec && this.dec.state !== "closed") { try { this.dec.close(); } catch (e) { /* closed */ } }
      this.dec = null; this.codec = ""; this.waitKey = true; this.pending = null;
    },

    init(codec) {
      this.reset();
      this.codec = codec;
    },

    push(kind, bytes) {
      if (!this.codec) return;
      if (kind === KIND_INIT) { this.configure(codecConfig(bytes)); return; }
      if (this.pending) {
        if (this.pending.length < 120) this.pending.push([kind, bytes]);
        return;
      }
      if (!this.dec) return;
      if (kind === KIND_KEY) this.waitKey = false;
      else if (this.waitKey) return;
      if (this.dec.decodeQueueSize > 30) {
        // Decoding fell behind: skip to a fresh key frame.
        this.waitKey = true;
        send({ t: "kf" });
        return;
      }
      const sample = frameData(bytes);
      if (!sample) return;
      try {
        const key = kind === KIND_KEY;
        // A copy, not a view into the message: older WebKit mishandled views.
        const data = this.params ? annexB(sample, this.params.lenSize, key ? this.params.nal : null) : sample.slice();
        this.dec.decode(new EncodedVideoChunk({
          type: key ? "key" : "delta",
          timestamp: Math.max(0, Math.round(fragTime(bytes) * 1e6)),
          data: data,
        }));
      } catch (e) {
        this.fail(e);
      }
    },

    configure(desc) {
      if (this.dec && this.dec.state !== "closed") { try { this.dec.close(); } catch (e) { /* closed */ } }
      this.dec = null;
      const cfg = { codec: this.codec, optimizeForLatency: true };
      // Annex B: no description, SPS/PPS go in front of key frames instead.
      this.params = wcLayout === "annexb" && desc && this.codec.indexOf("avc") === 0 ? avcParams(desc) : null;
      if (desc && !this.params) cfg.description = desc;
      const gen = ++this.gen;
      this.pending = [];
      VideoDecoder.isConfigSupported(cfg).then((r) => {
        if (gen !== this.gen) return;
        if (!r.supported) throw new Error("not supported: " + JSON.stringify(cfg.codec) + " " + wcLayout);
        const dec = new VideoDecoder({
          output: (f) => this.draw(f),
          error: (e) => { if (this.dec === dec) this.fail(e); },
        });
        dec.configure(cfg);
        this.dec = dec;
        this.waitKey = true;
        const q = this.pending;
        this.pending = null;
        q.forEach((m) => this.push(m[0], m[1]));
        if (this.waitKey && this.dec === dec) send({ t: "kf" });
      }).catch((e) => {
        if (gen !== this.gen) return;
        this.pending = null;
        this.note(e);
        if (this.retryLayout()) return;
        veil("这台设备放不了这种画面（" + this.codec + "）", true);
      });
    },

    draw(f) {
      if (this.useBitmap || wcDraw === "bitmap") { this.drawBitmap(f); return; }
      try {
        this.size(f.displayWidth, f.displayHeight);
        this.ctx.drawImage(f, 0, 0, canvas.width, canvas.height);
        if (wcDraw === "nudge") {
          this.ctx.fillStyle = "rgba(0, 0, 0, 0)";
          this.ctx.fillRect(0, 0, canvas.width, canvas.height);
        }
      } catch (e) {
        // A canvas that cannot take a VideoFrame directly: go through an ImageBitmap.
        this.note(e);
        this.useBitmap = true;
        this.drawBitmap(f);
        return;
      }
      f.close();
      this.shown();
    },

    drawBitmap(f) {
      const w = f.displayWidth, h = f.displayHeight;
      createImageBitmap(f).then((b) => {
        this.size(w, h);
        this.ctx.drawImage(b, 0, 0, canvas.width, canvas.height);
        if (b.close) b.close();
        this.shown();
      }, (e) => this.note(e)).then(() => f.close(), () => f.close());
    },

    size(w, h) {
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w;
        canvas.height = h;
        this.ctx = null;
      }
      if (!this.ctx) this.ctx = canvas.getContext("2d", { alpha: false });
    },

    shown() {
      this.frames++;
      this.layoutFrames++;
      this.fails = 0;
      canvas.frames = this.frames; // read by tools/ioscheck/harness.js
      if (!playing) { playing = true; veil(""); }
    },

    // The last thing that went wrong, for tools/ioscheck/harness.js.
    note(e) {
      canvas.lastError = wcLayout + ": " + (e && (e.name ? e.name + " " : "") + (e.message || e));
    },

    // Nothing decoded yet in the "avcc" layout: try "annexb" before giving up.
    retryLayout() {
      if (wcLayout !== "avcc" || this.layoutFrames > 0) return false;
      wcLayout = "annexb";
      this.fails = 0;
      this.reset();
      requestRestart();
      return true;
    },

    // A broken decoder is fixed by reconnecting (fresh init + key frame),
    // but not forever: a device that can't decode this would loop.
    fail(e) {
      this.note(e);
      if (this.retryLayout()) return;
      this.reset();
      if (++this.fails > 3) { veil("画面解码出错了，请换一档画质试试", true); return; }
      requestRestart();
    },
  };

  // Which player can show this codec here: MediaSource when there is one,
  // else WebCodecs, else none (iOS 16.3 and older).
  let active = player;
  function pickPlayer(codec) {
    const MS = window.MediaSource || window.ManagedMediaSource;
    if (!forceWC && MS && MS.isTypeSupported('video/mp4; codecs="' + codec + '"')) return player;
    if (window.VideoDecoder && window.EncodedVideoChunk) return wc;
    return null;
  }
  function media() { return active === wc ? canvas : video; }
  function hasPicture() { return active === wc ? wc.frames > 0 && canvas.width > 0 : video.readyState >= 2; }

  let playing = false;
  video.addEventListener("playing", () => { playing = true; veil(""); });
  video.addEventListener("loadeddata", () => { if (videoState === "running") veil(""); });

  // Background: the screen itself, tiny and blurred (like a music player's cover art).
  const amb = $("amb").getContext("2d", { alpha: false });
  setInterval(() => {
    if (hasPicture() && !document.hidden) {
      try { amb.drawImage(media(), 0, 0, amb.canvas.width, amb.canvas.height); } catch (e) { /* not ready */ }
    }
  }, 700);

  // ---------- connection ----------
  let ws = null;
  let retry = 0;
  let connectedAt = 0;
  let videoState = "";
  let restartAsked = false;
  let received = 0; // frames received on this connection
  let screenOffTouched = 0;
  // Per-phone wishes from the controller app (/?tier=720&off=1&taps=0). They
  // ride on the WebSocket URL, so the first picture already has them and the
  // phone ignores them while someone else is watching. Changes made here
  // replace them, so a reconnect keeps what you picked last.
  const want = {};
  {
    const q = new URLSearchParams(location.search);
    if (/^(120|240|360|480|720|1080|1440|2160)$/.test(q.get("tier") || "")) want.tier = q.get("tier");
    if (/^[01]$/.test(q.get("off") || "")) want.off = q.get("off");
  }

  function send(m) {
    if (ws && ws.readyState === 1) { ws.send(JSON.stringify(m)); return true; }
    return false;
  }

  // A broken player is fixed by reconnecting, which brings a fresh key frame.
  function requestRestart() {
    if (restartAsked || !ws) return;
    restartAsked = true;
    ws.close(4000, "player reset");
  }

  function connect() {
    if (ws) return;
    const q = new URLSearchParams(want).toString();
    const sock = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws" + (q ? "?" + q : ""));
    ws = sock;
    sock.binaryType = "arraybuffer";
    veil("正在连接" + HOST + "…");
    sock.onopen = () => {
      retry = 0; restartAsked = false; playing = false; received = 0;
      connectedAt = Date.now();
      player.reset();
      wc.reset();
      // One line in selfrcd.log about this viewer's window, so layout bugs on
      // screens we have never seen can be read on the phone (2026-12-11).
      // (`screen` here is the picture element: the display is window.screen.)
      const ua = navigator.userAgent;
      send({ t: "env", s: [
        "win " + innerWidth + "x" + innerHeight, "screen " + window.screen.width + "x" + window.screen.height, "dpr " + devicePixelRatio,
        "sq " + (document.documentElement.classList.contains("sq") ? 1 : 0),
        "corner-shape " + (window.CSS && CSS.supports("corner-shape", "squircle") ? 1 : 0),
        (ua.match(/(?:iPhone|iPad|CPU) OS [\d_]+|Android [\d.]+|Windows NT [\d.]+|Mac OS X [\d_]+/) || ["?"])[0],
        (ua.match(/SelfRCApp\/[^)]*\)?/) || ["browser"])[0], // the iOS app adds its model and screen
      ].join(" | ") });
    };
    sock.onmessage = (e) => {
      if (typeof e.data === "string") { onText(JSON.parse(e.data)); return; }
      const bytes = new Uint8Array(e.data);
      if (bytes.length < 2) return;
      if (bytes[0] !== KIND_INIT) {
        // Tell the phone right away: it holds frames back when they pile up
        // on the way, so the picture never lags far behind.
        received++;
        send({ t: "ack", n: received });
      }
      active.push(bytes[0], bytes.subarray(1));
    };
    sock.onclose = () => {
      if (ws === sock) ws = null;
      setRoute("重连中", "");
      veil("连接断了，正在重连…");
      // An expired login also ends up here; send the user to the login page.
      fetch("/api/me", { credentials: "same-origin" }).then((r) => r.json()).then((me) => {
        if (!me.authed) location.replace("/");
      }).catch(() => { /* offline: keep retrying */ });
      if (!document.hidden) setTimeout(connect, Math.min(5000, 400 * Math.pow(2, retry++)));
    };
  }

  function setRoute(text, kind) {
    $$('[data-bind="route"]').forEach((el) => {
      el.textContent = text;
      if (el.classList.contains("chip")) {
        el.classList.toggle("ok", kind === "ok");
        el.classList.toggle("warn", kind === "warn");
        el.classList.toggle("dim", !kind);
      }
    });
  }

  // 2160 on a computer is its screen's own size.
  function tierName(v) { return DESK && v === 2160 ? "原画" : v + "p"; }

  function setTierUI(v) {
    $$(".tierSeg button").forEach((b) => b.classList.toggle("on", Number(b.dataset.v) === v));
    bind("tier", tierName(v));
  }

  function onText(m) {
    switch (m.t) {
      case "hello":
        bind("device", m.device || HOST);
        bind("node", m.node || "—");
        bind("version", m.version ? (/^\d/.test(m.version) ? "v" : "") + m.version : "—");
        document.title = (m.device || HOST) + " · SelfRC";
        break;
      case "init": {
        const p = pickPlayer(m.codec);
        if (!p) {
          veil("这台设备的系统太旧，放不了画面：iPhone 要 iOS 16.4 或更新（" + m.codec + "）", true);
          return;
        }
        if (p !== active) { active.reset(); active = p; }
        video.hidden = p === wc;
        canvas.hidden = p !== wc;
        try {
          p.init(m.codec);
        } catch (err) {
          veil(err.message, true);
          return;
        }
        screen.style.aspectRatio = m.w + " / " + m.h;
        screen.style.setProperty("--ar", String(m.w / m.h));
        pickSide();
        break;
      }
      case "video":
        videoState = m.state;
        if (m.state === "starting" && !playing) veil("正在打开画面…");
        else if (m.state === "error") veil("画面打不开：" + (m.error || "未知原因"), true);
        else if (m.state === "running" && hasPicture()) veil("");
        break;
      case "stat":
        onStat(m);
        break;
      case "err":
        toast(m.msg, "bad");
        break;
    }
  }

  function onStat(m) {
    if (m.state && m.state !== videoState) onText({ t: "video", state: m.state, error: m.error });
    if (m.route) setRoute(m.route, m.route.indexOf("直连") === 0 ? "ok" : "warn");
    if (typeof m.battery === "number") {
      const text = m.battery + "%" + (m.charging ? " · 充电中" : "");
      $$('[data-bind="battery"]').forEach((el) => {
        el.hidden = false;
        el.textContent = el.classList.contains("chip") ? "电量 " + text : text;
      });
    }
    if (m.w && m.h) bind("size", m.w + " × " + m.h);
    bind("fps", m.state === "running" ? m.fps + " 帧/秒" : "—");
    bind("kbps", m.state === "running" ? m.kbps + " kbps" : "—");
    bind("rtt", m.rtt ? "往返 " + m.rtt + " ms" : "—");
    if (m.tier) setTierUI(m.tier);
    if (Date.now() - screenOffTouched > 4000) $$(".screenOff").forEach((c) => { c.checked = !!m.screen_off; });
  }

  setInterval(() => {
    if (!connectedAt || !ws) return;
    const min = Math.floor((Date.now() - connectedAt) / 60000);
    bind("since", min < 1 ? "不到 1 分钟" : min < 60 ? min + " 分钟" : Math.floor(min / 60) + " 小时 " + (min % 60) + " 分钟");
  }, 1000);

  // Save phone data: drop the stream while this tab is in the background.
  let hiddenTimer = 0;
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      hiddenTimer = setTimeout(() => { if (ws) ws.close(1000, "hidden"); }, 20000);
    } else {
      clearTimeout(hiddenTimer);
      retry = 0;
      connect();
    }
  });

  // ---------- touch, mouse, wheel, keyboard on the screen ----------
  const slots = new Map(); // pointerId -> 0..9
  const moves = new Map(); // slot -> latest normalized point
  let moveFrame = 0;

  function point(e) {
    const el = media();
    const r = el.getBoundingClientRect();
    const vw = el === canvas ? canvas.width : video.videoWidth, vh = el === canvas ? canvas.height : video.videoHeight;
    let cw = r.width, ch = r.height, ox = 0, oy = 0;
    if (vw && vh) {
      const s = Math.min(r.width / vw, r.height / vh);
      cw = vw * s; ch = vh * s;
      ox = (r.width - cw) / 2; oy = (r.height - ch) / 2;
    }
    return { x: (e.clientX - r.left - ox) / cw, y: (e.clientY - r.top - oy) / ch };
  }

  function freeSlot() {
    const used = new Set(slots.values());
    for (let i = 0; i < 10; i++) if (!used.has(i)) return i;
    return -1;
  }

  function flushMoves() {
    moveFrame = 0;
    moves.forEach((p, id) => send({ t: "touch", a: 2, id: id, x: p.x, y: p.y }));
    moves.clear();
  }

  let showTaps = true;
  try { showTaps = localStorage.getItem("selfrc.taps") !== "0"; } catch (e) { /* ignore */ }
  {
    const t = new URLSearchParams(location.search).get("taps");
    if (t === "0" || t === "1") showTaps = t === "1"; // the app's per-phone setting
  }
  $$(".showTaps").forEach((c) => { c.checked = showTaps; });
  function ripple(e) {
    if (!showTaps) return;
    const r = screen.getBoundingClientRect();
    const d = document.createElement("i");
    d.className = "tap";
    d.style.left = (e.clientX - r.left) + "px";
    d.style.top = (e.clientY - r.top) + "px";
    screen.appendChild(d);
    setTimeout(() => d.remove(), 520);
  }

  function phoneInput() {
    screen.addEventListener("pointerdown", (e) => {
      if (!playing && video.paused) video.play().catch(() => {});
      if (e.pointerType === "mouse" && e.button !== 0) {
        if (e.button === 2) send({ t: "key", k: "back" });
        if (e.button === 1) send({ t: "key", k: "home" });
        e.preventDefault();
        return;
      }
      const slot = freeSlot();
      if (slot < 0) return;
      slots.set(e.pointerId, slot);
      try { screen.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
      const p = point(e);
      send({ t: "touch", a: 0, id: slot, x: p.x, y: p.y });
      ripple(e);
      screen.focus({ preventScroll: true });
      e.preventDefault();
    });
    screen.addEventListener("pointermove", (e) => {
      const slot = slots.get(e.pointerId);
      if (slot === undefined) return;
      moves.set(slot, point(e));
      if (!moveFrame) moveFrame = requestAnimationFrame(flushMoves);
    });
    function up(e) {
      const slot = slots.get(e.pointerId);
      if (slot === undefined) return;
      if (moves.size) { cancelAnimationFrame(moveFrame); flushMoves(); }
      const p = point(e);
      send({ t: "touch", a: 1, id: slot, x: p.x, y: p.y });
      slots.delete(e.pointerId);
    }
    screen.addEventListener("pointerup", up);
    screen.addEventListener("pointercancel", up);
    screen.addEventListener("contextmenu", (e) => e.preventDefault());

    let lastWheel = 0;
    screen.addEventListener("wheel", (e) => {
      e.preventDefault();
      const now = performance.now();
      if (now - lastWheel < 40) return;
      lastWheel = now;
      const p = point(e);
      send({ t: "scroll", x: p.x, y: p.y, dx: -Math.sign(e.deltaX), dy: -Math.sign(e.deltaY) });
    }, { passive: false });

    const keyMap = { Backspace: "del", Enter: "enter", Escape: "back" };
    screen.addEventListener("keydown", (e) => {
      if (e.ctrlKey || e.metaKey || e.altKey || e.isComposing) return;
      if (keyMap[e.key]) { send({ t: "key", k: keyMap[e.key] }); e.preventDefault(); return; }
      if (e.key.length === 1) { send({ t: "text", s: e.key }); e.preventDefault(); }
    });
  }

  // ---------- a computer: mouse, touch as mouse, keyboard ----------
  // Messages: m (a 0 down / 1 up / 2 move, b 1 left / 2 middle / 3 right,
  // x y 0..1), w (wheel dx dy in notches), kb (a 1 down / 0 up, k = the
  // physical key's KeyboardEvent.code), combo, release. See internal/web.
  //
  // The picture always fills the window (body.imm) with a floating
  // toolbar (.dock); everything else lives in the 更多 sheet.
  // Touch screens get two ways to drive the mouse:
  //   直接点 (direct): the finger is the pointer, a tap clicks where it lands;
  //   虚拟鼠标 (touchpad): the finger moves an arrow like a laptop touchpad.
  // A computer's own browser tucks the toolbar under the top edge; 全屏
  // also hides the browser's own frame.
  const body = document.body;
  // Set by deskInput; pickSide() calls it to place the toolbar.
  let pickDock = function () {};

  function deskInput() {
    const inside = (p) => p.x >= 0 && p.x <= 1 && p.y >= 0 && p.y <= 1;
    const clamp = (p) => ({ x: Math.min(1, Math.max(0, p.x)), y: Math.min(1, Math.max(0, p.y)) });
    const startPlay = () => { if (!playing && video.paused) video.play().catch(() => {}); };
    const store = (k, v) => { try { localStorage.setItem(k, v); } catch (e) { /* private mode */ } };
    const load = (k) => { try { return localStorage.getItem(k); } catch (e) { return null; } };
    const vcur = $("vcur");
    let cur = { x: 0.5, y: 0.5 }; // where the computer's pointer is, as far as we know
    // Two-finger zoom (touch): the picture inside the box grows by z and
    // shifts by x, y (fractions of the box, from 1 - z to 0). See setZoom.
    const zoom = { z: 1, x: 0, y: 0 };

    // ----- layout -----
    // Touch only (phone, tablet, iPhone Duo) changes the toolbar and the mouse.
    const touch = matchMedia("(pointer: coarse)").matches && !matchMedia("(any-pointer: fine)").matches;
    const inApp = /\bSelfRCApp\//.test(navigator.userAgent);
    body.classList.toggle("touch", touch);
    let full = false;
    let dockOff = load("selfrc.dockOff") === "1";
    // 笔记本模式 (see below): on by hand (lapHand) or because the phone is
    // half folded with the fold across the middle (lapFold, unless put away
    // for this fold: lapSnooze).
    let lapOn = false, lapHand = false, lapSnooze = false;
    let layLap = function () {};
    function setImm() {
      body.classList.add("imm");
      body.classList.toggle("full", full);
      body.classList.toggle("dock-off", touch && dockOff);
      pickSide();
    }
    // Toolbar at the bottom or down the right side, whichever leaves the
    // bigger picture (phones held sideways, the Duo opened up). The sums
    // match desk.css: bottom takes 86px of height, the side 88px of width.
    pickDock = function () {
      layLap();
      let side = false;
      if (touch && !dockOff && !lapOn) {
        const r = saProbe.getBoundingClientRect();
        const w = innerWidth - r.width, h = innerHeight - r.height;
        const ar = parseFloat(screen.style.getPropertyValue("--ar")) || 1.6;
        const bottom = Math.min(w - 16, (h - 102) * ar);
        const right = Math.min(w - 104, (h - 16) * ar);
        side = right > bottom * 1.05;
      }
      body.classList.toggle("dock-side", body.classList.contains("imm") && touch && !dockOff && side);
      body.classList.toggle("dock-bottom", body.classList.contains("imm") && touch && !dockOff && !side);
    };
    $$(".dockHide").forEach((b) => b.addEventListener("click", () => { dockOff = true; store("selfrc.dockOff", "1"); setImm(); }));
    $("dockPop").addEventListener("click", () => { dockOff = false; store("selfrc.dockOff", "0"); setImm(); });
    $$(".sheetBtn").forEach((b) => b.addEventListener("click", () => setSheet(true)));
    // In the controller app: a way back to the device list from the sheet.
    if (inApp) $$(".app-only").forEach((a) => { a.hidden = false; });

    // ----- full screen -----
    // The whole page goes full screen (the toolbar and the sheet stay
    // usable); where the browser allows it (Chrome / Edge on https or the
    // controller app's loopback page) it also takes the keys the browser
    // keeps for itself: Win, Alt+Tab, Esc. Without the API (iPhone) the
    // filling layout already is as big as it gets.
    const canFull = !!(document.fullscreenEnabled && document.documentElement.requestFullscreen);
    function goFull() {
      document.documentElement.requestFullscreen({ navigationUI: "hide" }).then(() => {
        if (!touch) screen.focus({ preventScroll: true });
        if (navigator.keyboard && navigator.keyboard.lock) navigator.keyboard.lock().catch(() => {});
      }, () => toast("这个浏览器不让全屏", "bad"));
    }
    $$(".fsBtn, .fsRow").forEach((b) => {
      b.hidden = !canFull;
      b.addEventListener("click", () => {
        setSheet(false);
        if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
        else goFull();
      });
    });
    // Phones and tablets: the first tap on the picture only switches to full
    // screen (the picture grows, so that tap would land somewhere else). Once
    // per visit: after leaving full screen the 全屏 button brings it back.
    // The Android controller app hides the system bars by itself.
    let autoFull = touch && canFull && !inApp;
    let fsTap = null; // the finger of that first tap
    const dock = $("dock");
    let dockTimer = 0;
    function peekDock(ms) {
      dock.classList.add("show");
      clearTimeout(dockTimer);
      dockTimer = setTimeout(() => { if (!dock.matches(":hover")) dock.classList.remove("show"); }, ms);
    }
    document.addEventListener("fullscreenchange", () => {
      full = !!document.fullscreenElement;
      if (full) autoFull = false;
      if (!full && navigator.keyboard && navigator.keyboard.unlock) navigator.keyboard.unlock();
      $$(".fsName").forEach((el) => { el.textContent = full ? "退出全屏" : "全屏"; });
      $$(".fsIcon").forEach((el) => el.setAttribute("href", full ? "#i-exit-full" : "#i-full"));
      setImm();
      if (!touch) peekDock(2500); // show where the way out is, then tuck it away
    });
    // Computer: the toolbar comes down when the mouse reaches the top edge
    // or the small handle up there.
    document.addEventListener("mousemove", (e) => { if (!touch && e.clientY < 6) peekDock(1500); });
    dock.addEventListener("mouseleave", () => { if (!touch) peekDock(600); });
    $("dockTab").addEventListener("mouseenter", () => peekDock(1500));
    $("dockTab").addEventListener("click", () => peekDock(3000));
    setImm();
    if (!touch) peekDock(3000); // once on arrival, so it is clear where everything went

    // ----- mouse mode on touch screens -----
    let tp = load("selfrc.deskMouse") === "pad";
    function setMode(pad) {
      tp = pad;
      body.classList.toggle("tp", tp);
      $$(".modeName").forEach((el) => { el.textContent = tp ? "虚拟鼠标" : "直接点"; });
      $$(".modeIcon").forEach((el) => el.setAttribute("href", tp ? "#i-mouse" : "#i-tap"));
      showCur();
      pickSide();
    }
    $$(".modeBtn").forEach((b) => b.addEventListener("click", () => {
      setMode(!tp);
      store("selfrc.deskMouse", tp ? "pad" : "direct");
      toast(tp ? "虚拟鼠标：手指滑动移动箭头，点一下就是左键" : "直接点：点哪里就点到电脑的哪里（画面外的空白处还是触控板）", "ok");
    }));
    function showCur() {
      vcur.style.left = (zoom.x + cur.x * zoom.z) * 100 + "%";
      vcur.style.top = (zoom.y + cur.y * zoom.z) * 100 + "%";
    }
    setMode(tp);

    // Pointer moves go out at most once per frame.
    let movePt = null, moveRaf = 0;
    function sendMove() { moveRaf = 0; if (movePt) send({ t: "m", a: 2, b: 0, x: movePt.x, y: movePt.y }); movePt = null; }
    function queueMove(p) { cur = p; movePt = p; if (!moveRaf) moveRaf = requestAnimationFrame(sendMove); }
    function flushMove() { if (moveRaf) { cancelAnimationFrame(moveRaf); sendMove(); } }
    function button(b, down, p) { cur = p; send({ t: "m", a: down ? 0 : 1, b: b, x: p.x, y: p.y }); }
    function click(b, p) { button(b, true, p); button(b, false, p); }

    // Wheel: notches add up and go out once per frame.
    let wx = 0, wy = 0, wheelRaf = 0;
    function queueWheel(dx, dy) {
      wx += dx; wy += dy;
      if (wheelRaf) return;
      wheelRaf = requestAnimationFrame(() => {
        wheelRaf = 0;
        flushMove();
        if (Math.abs(wx) >= 0.05 || Math.abs(wy) >= 0.05) send({ t: "w", dx: wx, dy: wy });
        wx = 0; wy = 0;
      });
    }

    // The picture's size on the page, for turning finger travel into pointer travel.
    function picture() {
      const el = media();
      const r = el.getBoundingClientRect();
      const vw = el === canvas ? canvas.width : video.videoWidth, vh = el === canvas ? canvas.height : video.videoHeight;
      if (!vw || !vh) return { w: r.width || 1, h: r.height || 1 };
      const s = Math.min(r.width / vw, r.height / vh);
      return { w: vw * s || 1, h: vh * s || 1 };
    }

    // ----- mouse and pen: buttons by e.buttons (1 left, 2 right, 4 middle) -----
    const BITS = [[1, 1], [4, 2], [2, 3]];
    let mask = 0;
    function mouse(e) {
      const p = point(e);
      const m = e.buttons & 7;
      if (m !== mask) {
        if (!mask && !inside(p)) return; // a press on the black bars around the picture
        flushMove();
        const c = clamp(p);
        for (const [bit, b] of BITS) {
          if ((m & bit) !== (mask & bit)) button(b, !!(m & bit), c);
        }
        if (!mask && m) {
          try { screen.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
          screen.focus({ preventScroll: true });
          startPlay();
        }
        mask = m;
        e.preventDefault();
        return;
      }
      if (mask || inside(p)) queueMove(clamp(p));
    }

    // ----- touch -----
    const fingers = new Map(); // pointerId -> {x0, y0, x, y} in page pixels
    let gest = null;           // the gesture under way: {mode, p, ...}
    let lastTap = null;        // direct mode: so a double tap lands as a double click
    let holdTimer = 0;
    const now = () => performance.now();
    function centre() {
      let x = 0, y = 0;
      fingers.forEach((f) => { x += f.x; y += f.y; });
      return { x: x / fingers.size, y: y / fingers.size };
    }
    function buzz() { if (navigator.vibrate) navigator.vibrate(12); }

    // pad: touchpad behaviour (虚拟鼠标, or the laptop mode's touchpad).
    function touchDown(e) {
      const pad = tp || e.currentTarget !== screen;
      try { e.currentTarget.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
      fingers.set(e.pointerId, { x0: e.clientX, y0: e.clientY, x: e.clientX, y: e.clientY });
      startPlay();
      clearTimeout(holdTimer);
      if (fingers.size === 1) {
        if (pad) {
          // Touchpad: nothing happens yet; a hold arms dragging (or a right click).
          gest = { mode: "press", t: now(), pad: true };
          holdTimer = setTimeout(() => {
            if (!gest || gest.mode !== "press") return;
            gest.mode = "hold";
            vcur.classList.add("hold");
            buzz();
          }, 450);
          return;
        }
        let p = clamp(point(e));
        // Windows wants both clicks of a double click within a few pixels;
        // a finger is not that exact, so a quick second tap reuses the first spot.
        if (lastTap && now() - lastTap.t < 450 && Math.hypot(e.clientX - lastTap.cx, e.clientY - lastTap.cy) < 28) p = lastTap.p;
        gest = { mode: "press", p: p, cx: e.clientX, cy: e.clientY, pad: false };
        queueMove(p);
        flushMove();
        ripple(e);
        holdTimer = setTimeout(() => {
          if (!gest || gest.mode !== "press") return;
          gest.mode = "done";
          click(3, gest.p);
          buzz();
        }, 550);
      } else if (fingers.size === 2 && gest) {
        if (gest.mode === "drag") { flushMove(); button(1, false, cur); }
        vcur.classList.remove("hold");
        const c = centre(), r = screen.getBoundingClientRect();
        // on: the fingers are on the picture (zooming follows them there);
        // elsewhere (the blank space, the laptop touchpad) it grows around the arrow.
        const on = c.x >= r.left && c.x <= r.right && c.y >= r.top && c.y <= r.bottom;
        gest = { mode: "two", t0: now(), moved: false, cx: c.x, cy: c.y, s0: spread(), kind: "", on: on, pad: gest.pad };
      } else if (fingers.size > 2 && gest) {
        gest.mode = "done"; // three fingers: nothing, until they all lift
      }
    }

    function spread() {
      const a = [...fingers.values()];
      return a.length < 2 ? 0 : Math.hypot(a[0].x - a[1].x, a[0].y - a[1].y);
    }

    // ----- two-finger zoom -----
    // Pinch out to zoom in (up to 5×), pinch in to go back. Zoomed in, two
    // fingers on the picture drag it around (where there is more of it that
    // way; at the edge they scroll the computer as before). Taps and the
    // arrow keep working: point() and picture() measure the zoomed picture.
    // User, 2026-12-15: "不能双指放大 我ipa控制win 有时候要放大".
    const ZMAX = 5;
    const zoomVal = $("zoomVal");
    function setZoom(z, x, y) {
      z = Math.min(ZMAX, Math.max(1, z));
      if (z < 1.001) { z = 1; x = 0; y = 0; }
      zoom.z = z;
      zoom.x = Math.min(0, Math.max(1 - z, x));
      zoom.y = Math.min(0, Math.max(1 - z, y));
      screen.classList.toggle("zoomed", z > 1);
      body.classList.toggle("zoomed", z > 1);
      screen.style.setProperty("--z", String(z));
      screen.style.setProperty("--zx", zoom.x * 100 + "%");
      screen.style.setProperty("--zy", zoom.y * 100 + "%");
      zoomVal.textContent = z.toFixed(1) + "×";
      showCur();
    }
    $("zoomChip").addEventListener("click", () => setZoom(1, 0, 0));
    // Is there more picture in the direction the fingers go (they pull it along)?
    function canPan(dx, dy) {
      if (Math.abs(dx) >= Math.abs(dy)) return dx > 0 ? zoom.x < -0.001 : zoom.x > 1 - zoom.z + 0.001;
      return dy > 0 ? zoom.y < -0.001 : zoom.y > 1 - zoom.z + 0.001;
    }
    // Start moving the view from where it is now: remember which spot of the
    // picture is under the fingers (or the arrow), as a fraction of the picture.
    function grab(g, c) {
      const r = screen.getBoundingClientRect();
      g.z0 = zoom.z; g.d0 = spread() || 1;
      g.c0x = c.x; g.c0y = c.y;
      if (g.on) { g.ax = (c.x - r.left) / r.width; g.ay = (c.y - r.top) / r.height; }
      else { g.ax = zoom.x + cur.x * zoom.z; g.ay = zoom.y + cur.y * zoom.z; }
      g.ux = (g.ax - zoom.x) / zoom.z; g.uy = (g.ay - zoom.y) / zoom.z;
    }
    // ... and keep that spot under them as they spread and move.
    function view(g, c) {
      const r = screen.getBoundingClientRect();
      const z = Math.min(ZMAX, Math.max(1, g.z0 * spread() / g.d0));
      let ax = g.ax, ay = g.ay;
      if (g.on) { ax += (c.x - g.c0x) / r.width; ay += (c.y - g.c0y) / r.height; }
      setZoom(z, ax - g.ux * z, ay - g.uy * z);
    }
    // Touchpad: when the arrow nears the edge of what is shown, the view follows it.
    function follow() {
      const m = 0.08;
      let x = zoom.x, y = zoom.y;
      const vx = x + cur.x * zoom.z, vy = y + cur.y * zoom.z;
      if (vx < m) x += m - vx; else if (vx > 1 - m) x -= vx - (1 - m);
      if (vy < m) y += m - vy; else if (vy > 1 - m) y -= vy - (1 - m);
      if (x !== zoom.x || y !== zoom.y) setZoom(zoom.z, x, y);
    }
    if (touch) document.addEventListener("gesturestart", (e) => e.preventDefault()); // iPhone: not the page zoom

    function touchMove(e) {
      const f = fingers.get(e.pointerId);
      if (!f || !gest) return;
      const px = f.x, py = f.y;
      f.x = e.clientX; f.y = e.clientY;
      if (gest.mode === "two") {
        if (fingers.size !== 2) return;
        const c = centre();
        if (!gest.kind) {
          // Decide once what these two fingers do: spreading apart or
          // together = zoom; sliding = drag the zoomed picture, or scroll.
          const dx = c.x - gest.cx, dy = c.y - gest.cy, travel = Math.hypot(dx, dy);
          const grow = Math.abs(spread() - gest.s0);
          if (grow >= 16 && grow > travel * 0.6) gest.kind = "view";
          else if (travel >= 10) gest.kind = gest.on && zoom.z > 1 && canPan(dx, dy) ? "view" : "scroll";
          else return;
          gest.moved = true;
          if (gest.kind === "view") grab(gest, c);
        }
        if (gest.kind === "view") { view(gest, c); return; }
        const dx = c.x - gest.cx, dy = c.y - gest.cy;
        gest.cx = c.x; gest.cy = c.y;
        // Like a phone: fingers go up, the page follows them up (wheel down).
        queueWheel(-dx / 40, dy / 40);
        return;
      }
      const far = Math.hypot(f.x - f.x0, f.y - f.y0) >= 9;
      if (gest.pad) {
        if (gest.mode === "press") { if (!far) return; clearTimeout(holdTimer); gest.mode = "move"; }
        else if (gest.mode === "hold") { if (!far) return; gest.mode = "drag"; button(1, true, cur); }
        if (gest.mode !== "move" && gest.mode !== "drag") return;
        const t = now();
        nudge(f.x - px, f.y - py, t - gest.t);
        gest.t = t;
        return;
      }
      if (gest.mode === "press") {
        if (!far) return;
        clearTimeout(holdTimer);
        gest.mode = "drag";
        button(1, true, gest.p); // press where the finger went down
      }
      if (gest.mode === "drag") queueMove(clamp(point(e)));
    }

    // Touchpad travel: the arrow follows the finger, faster when the finger
    // moves fast (small careful moves stay precise).
    function nudge(dx, dy, dt) {
      const gain = 1.1 + Math.min(2.4, (Math.hypot(dx, dy) / Math.max(1, dt)) * 1.6);
      const pic = picture();
      queueMove(clamp({ x: cur.x + dx * gain / pic.w, y: cur.y + dy * gain / pic.h }));
      if (zoom.z > 1) follow();
      showCur();
    }

    function touchUp(e) {
      if (!fingers.delete(e.pointerId) || !gest) return;
      clearTimeout(holdTimer);
      const g = gest, ok = e.type === "pointerup";
      if (g.mode === "press" && ok) {
        if (g.pad) click(1, cur);
        else {
          click(1, g.p);
          lastTap = { t: now(), cx: g.cx, cy: g.cy, p: g.p };
        }
        flash();
      } else if (g.mode === "hold" && ok) {
        click(3, cur); // touchpad: held without sliding
        flash();
      } else if (g.mode === "drag") {
        flushMove();
        button(1, false, cur);
      } else if (g.mode === "two" && !g.moved && ok && now() - g.t0 < 350) {
        click(3, g.pad ? cur : clamp(point(e)));
        flash();
      } else if (g.mode === "two" && g.kind === "view") {
        if (zoom.z < 1.1) setZoom(1, 0, 0); // pinched nearly all the way back: exactly back
        else if (load("selfrc.zoomHint") !== "1") {
          store("selfrc.zoomHint", "1");
          toast("放大了：两指在画面上拖动看别处，捏回去或点上面的「还原」回到原样", "ok");
        }
      }
      vcur.classList.remove("hold");
      // The fingers still down do nothing more until they lift too.
      if (fingers.size === 0) gest = null;
      else g.mode = "done";
    }
    function flash() {
      if (!tp && !lapOn && !body.classList.contains("padUse")) return;
      vcur.classList.add("hold");
      setTimeout(() => vcur.classList.remove("hold"), 120);
    }

    // Full screen needs a finger lifted (a finger going down does not count
    // as a user action), so the first tap is held back until it ends.
    function fsFirst(e) {
      if (e.pointerType !== "touch") return false;
      if (e.type === "pointerdown") {
        if (!autoFull || fsTap !== null || fingers.size || document.fullscreenElement) return false;
        autoFull = false;
        fsTap = e.pointerId;
        return true;
      }
      if (e.pointerId !== fsTap) return false;
      if (e.type !== "pointermove") {
        fsTap = null;
        if (e.type === "pointerup") goFull();
      }
      return true;
    }
    screen.addEventListener("pointerdown", (e) => { e.preventDefault(); if (fsFirst(e)) return; if (e.pointerType === "touch") touchDown(e); else mouse(e); });
    screen.addEventListener("pointermove", (e) => { if (fsFirst(e)) return; if (e.pointerType === "touch") touchMove(e); else mouse(e); });
    screen.addEventListener("pointerup", (e) => { if (fsFirst(e)) return; if (e.pointerType === "touch") touchUp(e); else mouse(e); });
    screen.addEventListener("pointercancel", (e) => { if (fsFirst(e)) return; if (e.pointerType === "touch") touchUp(e); else mouse(e); });
    screen.addEventListener("contextmenu", (e) => e.preventDefault());

    // The space around the picture (above and below it on a phone held
    // upright, beside it when sideways) is a touchpad in either mode: slide
    // = move the arrow, tap = left click, hold = right click (hold and
    // slide = drag), two fingers = scroll, two-finger tap = right click.
    // User, 2026-12-15, after ToDesk: "这几个空白的地方咋不利用好".
    const stage = screen.parentElement;
    const offPic = (e) => e.pointerType === "touch" && !screen.contains(e.target);
    let padUseTimer = 0;
    function padUse(on) {
      clearTimeout(padUseTimer);
      if (on) body.classList.add("padUse");
      else padUseTimer = setTimeout(() => body.classList.remove("padUse"), 1500);
    }
    stage.addEventListener("pointerdown", (e) => {
      if (!offPic(e)) return;
      e.preventDefault();
      if (fsFirst(e)) return;
      padUse(true);
      showCur();
      touchDown(e);
    });
    stage.addEventListener("pointermove", (e) => { if (offPic(e) && !fsFirst(e)) touchMove(e); });
    const stageUp = (e) => {
      if (!offPic(e) || fsFirst(e)) return;
      touchUp(e);
      if (!fingers.size) padUse(false);
    };
    stage.addEventListener("pointerup", stageUp);
    stage.addEventListener("pointercancel", stageUp);
    stage.addEventListener("contextmenu", (e) => { if (!screen.contains(e.target)) e.preventDefault(); });
    // Say so once, when there is room for it.
    if (touch) {
      setTimeout(() => {
        const s = stage.getBoundingClientRect(), p = screen.getBoundingClientRect();
        const room = Math.max(p.top - s.top, s.bottom - p.bottom, p.left - s.left, s.right - p.right);
        if (room < 60 || load("selfrc.padHint") === "1") return;
        store("selfrc.padHint", "1");
        toast("画面外的空白处可以当触控板：滑动移鼠标，点一下是左键，长按是右键，两指滑动是滚动；两指张开可以放大画面", "ok");
      }, 2500);
    }

    screen.addEventListener("wheel", (e) => {
      e.preventDefault();
      const unit = e.deltaMode === 1 ? 1 / 3 : e.deltaMode === 2 ? 3 : 1 / 100; // lines, pages, pixels
      queueWheel(e.deltaX * unit, -e.deltaY * unit);
    }, { passive: false });

    // Left / right buttons on the toolbar (virtual mouse): hold one and slide
    // a finger on the picture to drag.
    $$("[data-mbtn]").forEach((b) => {
      const which = Number(b.dataset.mbtn);
      let down = false;
      const release = () => { if (!down) return; down = false; b.classList.remove("down"); flushMove(); button(which, false, cur); };
      b.addEventListener("pointerdown", (e) => {
        e.preventDefault(); // keep the on-screen keyboard up
        try { b.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
        down = true; b.classList.add("down");
        flushMove();
        button(which, true, cur);
        flash();
      });
      b.addEventListener("pointerup", release);
      b.addEventListener("pointercancel", release);
      b.addEventListener("contextmenu", (e) => e.preventDefault());
    });

    // ----- keyboard: every key as the physical key it is -----
    const keys = new Set();
    function key(e, down) {
      if (!e.code || e.isComposing) return;
      e.preventDefault();
      if (down) keys.add(e.code); else keys.delete(e.code);
      send({ t: "kb", a: down ? 1 : 0, k: e.code });
    }
    screen.addEventListener("keydown", (e) => key(e, true));
    screen.addEventListener("keyup", (e) => key(e, false));
    // Leaving the page or the picture mid-press must not leave a key down there.
    function releaseAll() {
      if (!keys.size && !mask) return;
      keys.clear(); mask = 0;
      send({ t: "release" });
    }
    screen.addEventListener("blur", releaseAll);
    addEventListener("blur", releaseAll);
    // Ctrl+W and the like still go to this browser: ask before the page goes
    // away while typing into the computer (not inside the controller app,
    // which leaves the page on purpose).
    if (!/\bSelfRCApp\//.test(navigator.userAgent)) {
      addEventListener("beforeunload", (e) => {
        if (document.activeElement === screen && ws) { e.preventDefault(); e.returnValue = ""; }
      });
    }

    // ----- touch screens: the on-screen keyboard and a row of PC keys -----
    // Typed text arrives through a hidden input. It always holds two spaces
    // so Backspace has something to delete (keyboards send nothing for
    // Backspace in an empty field). A hardware keyboard on the phone sends
    // real key codes, which go out as keys like on a computer.
    const sink = $("kbd");
    const kbar = $("kbar");
    const PAD = "  ";
    let composing = false;
    const mods = new Set(); // Ctrl / Alt / Shift / Win tapped on the row, for the next key
    function resetSink() { sink.value = PAD; try { sink.setSelectionRange(PAD.length, PAD.length); } catch (e) { /* ignore */ } }
    function setMods() { $$("[data-mod]").forEach((b) => b.classList.toggle("on", mods.has(b.dataset.mod))); }
    // press sends one key with whatever modifiers are latched, then lets them go.
    function press(code) {
      const held = Array.from(mods);
      held.forEach((m) => send({ t: "kb", a: 1, k: m }));
      send({ t: "kb", a: 1, k: code });
      send({ t: "kb", a: 0, k: code });
      held.reverse().forEach((m) => send({ t: "kb", a: 0, k: m }));
      if (held.length) { mods.clear(); setMods(); }
    }
    // The key a typed character sits on (US layout), for Ctrl+C and friends.
    function codeOf(ch) {
      if (/^[a-z]$/i.test(ch)) return "Key" + ch.toUpperCase();
      if (/^[0-9]$/.test(ch)) return "Digit" + ch;
      return { " ": "Space", "-": "Minus", "=": "Equal", "[": "BracketLeft", "]": "BracketRight", ";": "Semicolon", "'": "Quote", ",": "Comma", ".": "Period", "/": "Slash", "\\": "Backslash", "`": "Backquote" }[ch] || "";
    }
    function flushSink() {
      const v = sink.value;
      if (v.length < PAD.length) {
        for (let i = v.length; i < PAD.length; i++) press("Backspace");
      } else if (v.length > PAD.length) {
        const text = v.slice(PAD.length);
        const code = mods.size && text.length === 1 ? codeOf(text) : "";
        if (code) press(code);
        else {
          send({ t: "text", s: text });
          if (mods.size) { mods.clear(); setMods(); }
        }
      }
      resetSink();
    }
    sink.addEventListener("compositionstart", () => { composing = true; });
    sink.addEventListener("compositionend", () => { composing = false; flushSink(); });
    sink.addEventListener("input", () => { if (!composing) flushSink(); });
    const hw = new Set(); // hardware keys held down
    sink.addEventListener("keydown", (e) => {
      if (e.isComposing || composing) return;
      if (e.code && e.code !== "Unidentified" && e.keyCode !== 229) {
        // A real keyboard: the key itself, like on a computer.
        e.preventDefault();
        hw.add(e.code);
        send({ t: "kb", a: 1, k: e.code });
        return;
      }
      const special = { Enter: "Enter", Tab: "Tab", Escape: "Escape", ArrowUp: "ArrowUp", ArrowDown: "ArrowDown", ArrowLeft: "ArrowLeft", ArrowRight: "ArrowRight" };
      if (special[e.key]) { e.preventDefault(); press(special[e.key]); }
    });
    sink.addEventListener("keyup", (e) => {
      if (!hw.has(e.code)) return;
      e.preventDefault();
      hw.delete(e.code);
      send({ t: "kb", a: 0, k: e.code });
    });
    // Keep the row on top of the keyboard: place it by the visual viewport.
    function placeKbar() {
      const vv = window.visualViewport;
      root.style.setProperty("--vvh", (vv ? vv.height : innerHeight) + "px");
      root.style.setProperty("--vvt", (vv ? vv.offsetTop : 0) + "px");
    }
    if (window.visualViewport) {
      visualViewport.addEventListener("resize", placeKbar);
      visualViewport.addEventListener("scroll", placeKbar);
    }
    function kbdShown(on) {
      if (on) placeKbar();
      kbar.hidden = !on;
      body.classList.toggle("kbd", on);
      $$(".kbdBtn").forEach((b) => b.classList.toggle("on", on));
    }
    sink.addEventListener("focus", () => kbdShown(true));
    sink.addEventListener("blur", () => {
      kbdShown(false);
      hw.forEach((c) => send({ t: "kb", a: 0, k: c }));
      hw.clear();
    });
    $$(".kbdBtn").forEach((b) => {
      b.addEventListener("pointerdown", (e) => e.preventDefault()); // a tap must not blur the input first
      b.addEventListener("click", () => {
        if (document.activeElement === sink) { sink.blur(); kbdShown(false); return; }
        resetSink();
        sink.focus({ preventScroll: true });
        // Some browsers skip the focus event (window not in front): show the row anyway.
        if (document.activeElement === sink) kbdShown(true);
      });
    });
    // The row's buttons must not take the focus (the keyboard would close).
    kbar.addEventListener("pointerdown", (e) => { if (e.target.closest("button")) e.preventDefault(); });
    $$("[data-mod]").forEach((b) => b.addEventListener("click", () => {
      const m = b.dataset.mod;
      if (mods.has(m)) mods.delete(m); else mods.add(m);
      setMods();
    }));
    $$("[data-key]").forEach((b) => b.addEventListener("click", () => press(b.dataset.key)));
    $("kdone").addEventListener("click", () => { sink.blur(); kbdShown(false); });

    // ----- 笔记本模式: the picture on top, a PC keyboard and a touchpad below -----
    // For a foldable held upright and half folded (the fold across the
    // middle: Apple's "laptop" pose), or turned on by hand on any phone.
    // Keys go out as the physical keys they are, so the computer's own
    // input method types Chinese. Modifiers: hold one and tap a key, or tap
    // it first (it stays down, highlighted, until the next key).
    const lap = $("lap"), lkeys = $("lkeys"), lpad = $("lpad"), lapSw = $("lapSw");
    const K = (code, label, top, w, cls) => ({ code: code, label: label, top: top || "", w: w || 1, cls: cls || "" });
    const letters = (s) => s.split("").map((c) => K("Key" + c, c));
    const LAP_ROWS = [
      [K("Escape", "Esc", "", 1.5, "fn")].concat([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12].map((n) => K("F" + n, "F" + n, "", 1, "fn sm")), [K("Delete", "Del", "", 1.5, "fn")]),
      [K("Backquote", "`", "~")].concat("1234567890".split("").map((d, i) => K("Digit" + d, d, "!@#$%^&*()"[i])), [K("Minus", "-", "_"), K("Equal", "=", "+"), K("Backspace", "⌫", "", 2, "fn")]),
      [K("Tab", "Tab", "", 1.5, "fn")].concat(letters("QWERTYUIOP"), [K("BracketLeft", "[", "{"), K("BracketRight", "]", "}"), K("Backslash", "\\", "|", 1.5)]),
      [K("CapsLock", "Caps", "", 1.75, "fn")].concat(letters("ASDFGHJKL"), [K("Semicolon", ";", ":"), K("Quote", "'", "\""), K("Enter", "Enter", "", 2.25, "fn")]),
      [K("ShiftLeft", "Shift", "", 2.25, "fn")].concat(letters("ZXCVBNM"), [K("Comma", ",", "<"), K("Period", ".", ">"), K("Slash", "/", "?"), K("ShiftRight", "Shift", "", 2.75, "fn")]),
      [K("ControlLeft", "Ctrl", "", 1.5, "fn"), K("MetaLeft", "Win", "", 1.25, "fn"), K("AltLeft", "Alt", "", 1.25, "fn"), K("Space", "滑动 = 鼠标", "", 5.5, "space"),
        K("AltRight", "Alt", "", 1.25, "fn"), K("ControlRight", "Ctrl", "", 1.25, "fn"), K("ArrowLeft", "←"), "updown", K("ArrowRight", "→")],
    ];
    const MODS = new Set(["ShiftLeft", "ShiftRight", "ControlLeft", "ControlRight", "AltLeft", "AltRight", "MetaLeft"]);
    function keyEl(k) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "lk" + (k.cls ? " " + k.cls : "") + (k.top ? " tall" : "");
      b.dataset.lk = k.code;
      if (k.w !== 1) b.style.setProperty("--w", k.w);
      if (k.top) { const s = document.createElement("small"); s.textContent = k.top; b.append(s); }
      const l = document.createElement("span");
      l.textContent = k.label;
      b.append(l);
      if (k.code === "Space") b.setAttribute("aria-label", "空格");
      return b;
    }
    LAP_ROWS.forEach((row) => {
      const r = document.createElement("div");
      r.className = "lrow";
      row.forEach((k) => {
        if (k !== "updown") { r.append(keyEl(k)); return; }
        const ud = document.createElement("div");
        ud.className = "lud";
        ud.append(keyEl(K("ArrowUp", "↑")), keyEl(K("ArrowDown", "↓")));
        r.append(ud);
      });
      lkeys.append(r);
    });

    const kb = (code, down) => send({ t: "kb", a: down ? 1 : 0, k: code });
    const lapPress = new Map(); // finger -> {code, el, rep, sp, gone}
    const lapMods = new Map();  // modifier -> {finger (null once lifted), used, latched}
    function modsUI() {
      lkeys.querySelectorAll("[data-lk]").forEach((el) => {
        const m = lapMods.get(el.dataset.lk);
        el.classList.toggle("on", !!(m && m.latched));
      });
    }
    // A key went down: the modifiers held with it count as used (they go up
    // with their finger); latched ones go up after the key.
    function useMods() { lapMods.forEach((m) => { m.used = true; }); }
    function dropLatched() {
      let n = 0;
      lapMods.forEach((m, code) => { if (m.latched && m.finger === null) { kb(code, false); lapMods.delete(code); n++; } });
      if (n) modsUI();
    }
    lkeys.addEventListener("pointerdown", (e) => {
      e.preventDefault();
      const el = e.target.closest("[data-lk]");
      if (!el) return;
      try { el.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
      startPlay();
      const code = el.dataset.lk;
      if (MODS.has(code)) {
        const m = lapMods.get(code);
        if (m && m.latched) { // tapped again: let it go
          kb(code, false);
          lapMods.delete(code);
          modsUI();
          lapPress.set(e.pointerId, { code: code, el: el, gone: true });
          return;
        }
        if (m) return; // already held by another finger
        kb(code, true);
        lapMods.set(code, { finger: e.pointerId, used: false, latched: false });
        el.classList.add("down");
        lapPress.set(e.pointerId, { code: code, el: el });
        return;
      }
      el.classList.add("down");
      if (code === "Space") {
        // Space doubles as a touchpad (like Ferry): slide on it to move the pointer.
        lapPress.set(e.pointerId, { code: code, el: el, sp: { x0: e.clientX, y0: e.clientY, x: e.clientX, y: e.clientY, t: now(), moved: false } });
        return;
      }
      useMods();
      kb(code, true);
      const p = { code: code, el: el, rep: 0 };
      // Held down: repeat like a real keyboard (Windows does not repeat keys sent to it).
      if (code !== "CapsLock") p.rep = setTimeout(function again() { kb(code, true); p.rep = setTimeout(again, 45); }, 420);
      lapPress.set(e.pointerId, p);
    });
    lkeys.addEventListener("pointermove", (e) => {
      const p = lapPress.get(e.pointerId);
      if (!p || !p.sp) return;
      const s = p.sp;
      if (!s.moved) {
        if (Math.hypot(e.clientX - s.x0, e.clientY - s.y0) < 8) return;
        s.moved = true;
        p.el.classList.remove("down");
      }
      const t = now();
      nudge(e.clientX - s.x, e.clientY - s.y, t - s.t);
      s.x = e.clientX; s.y = e.clientY; s.t = t;
    });
    function lapUp(e) {
      const p = lapPress.get(e.pointerId);
      if (!p) return;
      lapPress.delete(e.pointerId);
      p.el.classList.remove("down");
      if (p.gone) return;
      if (MODS.has(p.code)) {
        const m = lapMods.get(p.code);
        if (!m) return;
        if (m.used || e.type !== "pointerup") { kb(p.code, false); lapMods.delete(p.code); }
        else { m.latched = true; m.finger = null; } // tapped on its own: stays down for the next key
        modsUI();
        return;
      }
      if (p.sp) {
        if (p.sp.moved) { flushMove(); return; }
        if (e.type !== "pointerup") return;
        useMods();
        kb("Space", true);
        kb("Space", false);
        dropLatched();
        return;
      }
      clearTimeout(p.rep);
      kb(p.code, false);
      dropLatched();
    }
    lkeys.addEventListener("pointerup", lapUp);
    lkeys.addEventListener("pointercancel", lapUp);
    lkeys.addEventListener("contextmenu", (e) => e.preventDefault());
    // Nothing may stay pressed on the computer when the page or the mode goes away.
    function lapReset() {
      lapPress.forEach((p) => {
        clearTimeout(p.rep);
        p.el.classList.remove("down");
        if (!p.gone && !p.sp && !MODS.has(p.code)) kb(p.code, false);
      });
      lapPress.clear();
      lapMods.forEach((m, code) => kb(code, false));
      lapMods.clear();
      modsUI();
    }
    addEventListener("blur", lapReset);

    // The touchpad: the same gestures as 虚拟鼠标 (tap = left, two fingers =
    // wheel, two-finger tap = right, hold then slide = drag), plus the two
    // buttons under it (hold one and slide to drag).
    lpad.addEventListener("pointerdown", (e) => { e.preventDefault(); touchDown(e); });
    lpad.addEventListener("pointermove", touchMove);
    lpad.addEventListener("pointerup", touchUp);
    lpad.addEventListener("pointercancel", touchUp);
    lpad.addEventListener("contextmenu", (e) => e.preventDefault());

    // Where the fold is, in page pixels ({top, bottom} of the gap), when the
    // phone is half folded with the fold across the screen:
    //   window.viewport.segments: Safari 27.1 on iPhone Duo (feature flag);
    //   window.viewportSegments: Chrome on Android foldables;
    //   window.selfrcFold: set by the iPhone controller app, which then fires "selfrcfold".
    function halfFolded() {
      const segs = (window.viewport && window.viewport.segments) || window.viewportSegments;
      if (segs && segs.length === 2) {
        const a = segs[0], b = segs[1];
        const stacked = b.top >= a.bottom - 1 && Math.abs(a.left - b.left) < 2 && Math.abs(a.width - b.width) < 2;
        const dp = navigator.devicePosture;
        if (stacked && (!dp || !dp.type || dp.type === "folded")) return { top: a.bottom, bottom: b.top };
      }
      const f = window.selfrcFold;
      if (f && typeof f.top === "number" && typeof f.bottom === "number" && f.top > 80 && f.bottom >= f.top) return { top: f.top, bottom: f.bottom };
      return null;
    }
    layLap = function () {
      const f = halfFolded();
      if (!f) lapSnooze = false; // unfolded: the next fold turns it on again
      const on = lapHand || (!!f && !lapSnooze);
      if (on !== lapOn) {
        lapOn = on;
        if (!on) lapReset();
        else if (document.activeElement === sink) sink.blur();
        body.classList.toggle("laptop", on);
        lap.hidden = !on;
        lapSw.checked = on;
        showCur();
      }
      if (!on) return;
      let top, bot;
      if (f) { top = f.top; bot = f.bottom; }
      else {
        const ar = parseFloat(screen.style.getPropertyValue("--ar")) || 1.6;
        top = bot = Math.round(Math.min(innerHeight * 0.5, innerWidth / ar + 24));
      }
      root.style.setProperty("--lap-top", top + "px");
      root.style.setProperty("--lap-bot", bot + "px");
      // About half of the lower part for the six rows of keys, the rest for the touchpad.
      const h = innerHeight - bot - 16 - 30 - 12 - 20;
      lap.style.setProperty("--kh", Math.max(24, Math.min(44, h * 0.56 / 6)).toFixed(1) + "px");
    };
    function lapSet(on) {
      lapHand = on;
      if (!on && halfFolded()) lapSnooze = true; // put away for this fold
      pickSide();
    }
    lapSw.addEventListener("change", () => lapSet(lapSw.checked));
    $("lapExit").addEventListener("click", () => {
      lapSet(false);
      toast("笔记本模式在「更多」里可以再打开", "ok");
    });
    if (navigator.devicePosture && navigator.devicePosture.addEventListener) navigator.devicePosture.addEventListener("change", pickSide);
    addEventListener("selfrcfold", pickSide);

    // ----- 常用组合键 -----
    // Shown above the laptop keyboard and in the row over the phone's
    // keyboard; the list is kept in this browser and can be edited in 更多.
    const COMBO_DEFAULT = [
      ["复制", "Ctrl+C"], ["粘贴", "Ctrl+V"], ["剪切", "Ctrl+X"], ["撤销", "Ctrl+Z"], ["重做", "Ctrl+Y"], ["全选", "Ctrl+A"],
      ["保存", "Ctrl+S"], ["查找", "Ctrl+F"], ["切换窗口", "Alt+Tab"], ["关闭窗口", "Alt+F4"], ["显示桌面", "Win+D"],
      ["截图", "Win+Shift+S"], ["切换输入法", "Win+Space"], ["任务管理器", "Ctrl+Shift+Esc"], ["锁定电脑", "Win+L"],
    ];
    // These the computer does itself (some, like Win+L, Windows will not take as typed keys).
    const SERVER_COMBO = { "win+l": "lock", "ctrl+alt+del": "cad", "ctrl+alt+delete": "cad", "ctrl+shift+esc": "taskmgr", "win+d": "desktop", "win+e": "explorer" };
    const KEY_NAMES = {
      ctrl: "ControlLeft", control: "ControlLeft", shift: "ShiftLeft", alt: "AltLeft", win: "MetaLeft", windows: "MetaLeft",
      esc: "Escape", escape: "Escape", tab: "Tab", enter: "Enter", space: "Space", "空格": "Space", del: "Delete", delete: "Delete",
      backspace: "Backspace", home: "Home", end: "End", pgup: "PageUp", pageup: "PageUp", pgdn: "PageDown", pagedown: "PageDown",
      ins: "Insert", insert: "Insert", up: "ArrowUp", down: "ArrowDown", left: "ArrowLeft", right: "ArrowRight",
      "↑": "ArrowUp", "↓": "ArrowDown", "←": "ArrowLeft", "→": "ArrowRight", prtsc: "PrintScreen", printscreen: "PrintScreen",
      caps: "CapsLock", capslock: "CapsLock", menu: "ContextMenu",
    };
    const tidy = (s) => s.replace(/＋/g, "+").replace(/\s+/g, "");
    function parseCombo(s) {
      const parts = tidy(s).split("+").filter(Boolean);
      if (!parts.length || parts.length > 5) return null;
      const codes = [];
      for (const p of parts) {
        const low = p.toLowerCase();
        const c = KEY_NAMES[low] || (/^f([1-9]|1[0-2])$/.test(low) ? "F" + low.slice(1) : "") || (p.length === 1 ? codeOf(low) : "");
        if (!c) return null;
        codes.push(c);
      }
      return codes;
    }
    // "ctrl + shift + t" -> "Ctrl+Shift+T", the way it is shown.
    const SHOW = { ctrl: "Ctrl", control: "Ctrl", shift: "Shift", alt: "Alt", win: "Win", windows: "Win", esc: "Esc", escape: "Esc", del: "Del", delete: "Del", pgup: "PgUp", pageup: "PgUp", pgdn: "PgDn", pagedown: "PgDn", prtsc: "PrtSc", printscreen: "PrtSc", capslock: "Caps", caps: "Caps" };
    function prettyCombo(s) {
      return tidy(s).split("+").filter(Boolean).map((p) => {
        const low = p.toLowerCase();
        return SHOW[low] || (p.length === 1 || /^f\d+$/.test(low) ? p.toUpperCase() : p.charAt(0).toUpperCase() + p.slice(1).toLowerCase());
      }).join("+");
    }
    function sendCombo(keys) {
      dropLatched();
      const server = SERVER_COMBO[tidy(keys).toLowerCase()];
      if (server) { send({ t: "combo", k: server }); return; }
      const codes = parseCombo(keys);
      if (!codes) return;
      codes.forEach((c) => kb(c, true));
      codes.slice().reverse().forEach((c) => kb(c, false));
    }
    function combos() {
      try {
        const v = JSON.parse(load("selfrc.combos") || "null");
        if (Array.isArray(v)) return v.filter((x) => Array.isArray(x) && typeof x[0] === "string" && typeof x[1] === "string" && parseCombo(x[1]));
      } catch (e) { /* fall through */ }
      return COMBO_DEFAULT.slice();
    }
    function saveCombos(l) { store("selfrc.combos", JSON.stringify(l)); drawCombos(); }
    function drawCombos() {
      const list = combos();
      [$("lcombos"), $("kcombos")].forEach((box) => {
        box.textContent = "";
        list.forEach((c) => {
          const b = document.createElement("button");
          b.type = "button";
          b.textContent = c[0] || c[1];
          b.title = c[1];
          b.addEventListener("click", () => sendCombo(c[1]));
          box.append(b);
        });
      });
      const ul = $("comboList");
      ul.textContent = "";
      list.forEach((c, i) => {
        const row = document.createElement("div");
        row.className = "row combo-row";
        const k = document.createElement("span");
        k.className = "k";
        k.textContent = c[0] || c[1];
        const v = document.createElement("span");
        v.className = "v";
        v.textContent = c[1];
        const del = document.createElement("button");
        del.type = "button";
        del.className = "btn sm del";
        del.textContent = "删除";
        del.addEventListener("click", () => { const l = combos(); l.splice(i, 1); saveCombos(l); });
        row.append(k, v, del);
        ul.append(row);
      });
      if (!list.length) {
        const row = document.createElement("div");
        row.className = "row";
        row.innerHTML = '<span class="k" style="color:var(--mute)">一个都没有了，在下面添加</span>';
        ul.append(row);
      }
    }
    $("comboAdd").addEventListener("submit", (e) => {
      e.preventDefault();
      const name = $("comboName").value.trim(), keys = prettyCombo($("comboKeys").value);
      if (!parseCombo(keys)) { toast("看不懂这个组合键，照 Ctrl+Shift+T 这样写", "bad"); return; }
      const l = combos();
      l.push([name, keys]);
      saveCombos(l);
      $("comboName").value = "";
      $("comboKeys").value = "";
      toast("已添加「" + (name || keys) + "」", "ok");
    });
    $("comboReset").addEventListener("click", () => { store("selfrc.combos", ""); drawCombos(); toast("已恢复默认的组合键", "ok"); });
    drawCombos();
    pickSide();

    // ----- buttons -----
    $$("[data-combo]").forEach((b) => { b.addEventListener("click", () => { send({ t: "combo", k: b.dataset.combo }); }); });
    $$("[data-kbd]").forEach((b) => { b.addEventListener("click", () => press(b.dataset.kbd)); });
  }

  // ---------- buttons ----------
  $$("[data-k]").forEach((b) => { b.addEventListener("click", () => send({ t: "key", k: b.dataset.k })); });
  $$("[data-act]").forEach((b) => {
    b.addEventListener("click", () => {
      if (send({ t: b.dataset.act }) && b.dataset.act === "unlock") toast("已点亮屏幕并解锁", "ok");
    });
  });
  $$(".tierSeg").forEach((seg) => {
    seg.addEventListener("click", (e) => {
      const b = e.target.closest("button");
      if (!b) return;
      const v = Number(b.dataset.v);
      if (send({ t: "tier", v: v })) { want.tier = String(v); setTierUI(v); veil("正在切换到 " + tierName(v) + "…"); playing = false; }
    });
  });
  $$(".screenOff").forEach((c) => {
    c.addEventListener("change", () => {
      screenOffTouched = Date.now();
      $$(".screenOff").forEach((o) => { o.checked = c.checked; });
      want.off = c.checked ? "1" : "0";
      send({ t: "screen", off: c.checked });
    });
  });
  $$(".showTaps").forEach((c) => {
    c.addEventListener("change", () => {
      showTaps = c.checked;
      $$(".showTaps").forEach((o) => { o.checked = showTaps; });
      try { localStorage.setItem("selfrc.taps", showTaps ? "1" : "0"); } catch (e) { /* ignore */ }
    });
  });
  $$(".typeForm").forEach((f) => {
    f.addEventListener("submit", (e) => {
      e.preventDefault();
      const input = f.querySelector("input");
      if (!input.value) return;
      if (send({ t: "text", s: input.value })) { input.value = ""; toast(DESK ? "已发送到电脑" : "已发送到手机", "ok"); }
      else toast("还没连上", "bad");
    });
  });
  $$(".logoutBtn").forEach((b) => {
    b.addEventListener("click", () => {
      fetch("/api/logout", { method: "POST", headers: { "Content-Type": "application/json" }, credentials: "same-origin", body: "{}" })
        .finally(() => location.replace("/"));
    });
  });

  // ---------- "more" sheet (phones) ----------
  const sheet = $("sheet");
  const scrim = $("scrim");
  function setSheet(open) {
    sheet.style.transform = "";
    sheet.classList.toggle("in", open);
    scrim.classList.toggle("in", open);
    document.body.classList.toggle("sheet-open", open);
  }
  $("moreBtn").onclick = () => setSheet(true);
  $("tierBtn").onclick = () => setSheet(true); // the tiers sit at the top of the sheet
  // Inside the SelfRC controller app (UA carries "SelfRCApp/"), show a back
  // button: iPhone has no system back key. The app shell intercepts the
  // /__selfrc_leave navigation itself, so the page needs no JS bridge.
  if (/\bSelfRCApp\//.test(navigator.userAgent)) {
    document.querySelectorAll(".app-back").forEach((a) => { a.hidden = false; });
  }
  // Phone: back / home / recent in a row at the bottom, or in a column on the
  // right (body.keys-right) when that makes the picture clearly bigger: the iPhone
  // Duo folded or open, small iPhones, iPhones in Safari. Tall iPhones in the
  // app get about the same either way and keep the row. User, 2026-12-12, on
  // the Duo: "下面这个你不能放到右边吗，这样画面更大". The sums are the ones in
  // make_app_css.py, with the bars hidden so that showing them never flips it.
  // The probe is as wide as the left + right safe areas and as tall as top +
  // bottom, so a ResizeObserver sees the safe area change even when the
  // window does not (the app hides the status bar on entering this page; the
  // Duo's safe area follows the status bar a moment after a fold / unfold).
  const saProbe = document.createElement("div");
  saProbe.style.cssText = "position:fixed;left:0;top:0;visibility:hidden;pointer-events:none;" +
    "width:calc(env(safe-area-inset-left) + env(safe-area-inset-right));height:calc(env(safe-area-inset-top) + env(safe-area-inset-bottom))";
  document.body.appendChild(saProbe);
  function pickSide() {
    if (DESK) { pickDock(); return; }
    const r = saProbe.getBoundingClientRect();
    const w = innerWidth - r.width, h = innerHeight - r.height;
    const ar = parseFloat(screen.style.getPropertyValue("--ar")) || 0.45;
    const row = Math.min(w - 16, (h - 102) * ar); // picture width, keys at the bottom
    const col = Math.min(w - 96, (h - 16) * ar); // picture width, keys on the right
    document.body.classList.toggle("keys-right", innerWidth <= 760 && col > row * 1.05);
  }
  pickSide();
  addEventListener("resize", pickSide);
  if (window.ResizeObserver) new ResizeObserver(pickSide).observe(saProbe);
  // Phone: this button adds the top bar and the 画质 / 更多 tabs (and hides them again).
  $("ctlBtn").onclick = () => {
    const on = document.body.classList.toggle("ctl");
    $("ctlBtn").setAttribute("aria-label", on ? "收起" : "显示画质和更多");
    $("ctlBtn").querySelector("use").setAttribute("href", on ? "#i-down" : "#i-up");
    $("ctlTip").classList.remove("in");
    try { localStorage.setItem("selfrc.ctlSeen", "1"); } catch (e) { /* ignore */ }
  };
  // First visits on a phone: point at the button once the picture is up.
  if (getComputedStyle($("ctlBtn")).display !== "none") {
    let seen = false;
    try { seen = localStorage.getItem("selfrc.ctlSeen") === "1"; } catch (e) { /* ignore */ }
    if (!seen) {
      setTimeout(() => {
        if (document.body.classList.contains("ctl")) return;
        $("ctlTip").classList.add("in");
        setTimeout(() => $("ctlTip").classList.remove("in"), 5000);
      }, 2500);
    }
  }
  $("sheetClose").onclick = () => setSheet(false);
  scrim.onclick = () => setSheet(false);

  // Drag the grabber down to dismiss.
  let dragY = null, dragStart = 0, dragT = 0;
  function dragDown(e) {
    if (e.target.closest("button")) return;
    dragY = e.clientY; dragStart = performance.now(); dragT = 0;
    sheet.style.transition = "none";
    e.currentTarget.setPointerCapture(e.pointerId);
  }
  function dragMove(e) {
    if (dragY === null) return;
    dragT = Math.max(0, e.clientY - dragY);
    sheet.style.transform = "translateY(" + dragT + "px)";
  }
  function dragEnd() {
    if (dragY === null) return;
    const fast = dragT > 40 && performance.now() - dragStart < 250;
    dragY = null;
    sheet.style.transition = "";
    if (fast || dragT > sheet.offsetHeight / 4) setSheet(false);
    else sheet.style.transform = "";
  }
  [$("grab"), $("sheetHead")].forEach((el) => {
    el.addEventListener("pointerdown", dragDown);
    el.addEventListener("pointermove", dragMove);
    el.addEventListener("pointerup", dragEnd);
    el.addEventListener("pointercancel", dragEnd);
  });

  if (DESK) deskInput(); else phoneInput();
  connect();
})();
