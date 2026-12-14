(function () {
  "use strict";
  const $ = (id) => document.getElementById(id);
  const $$ = (sel) => Array.from(document.querySelectorAll(sel));
  const root = document.documentElement;
  const video = $("video");
  const screen = $("screen");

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
      try { amb.drawImage(media(), 0, 0, 24, 52); } catch (e) { /* not ready */ }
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
    if (/^(120|240|360|480|720)$/.test(q.get("tier") || "")) want.tier = q.get("tier");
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
    veil("正在连接家里的手机…");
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

  function setTierUI(v) {
    $$(".tierSeg button").forEach((b) => b.classList.toggle("on", Number(b.dataset.v) === v));
    bind("tier", v + "p");
  }

  function onText(m) {
    switch (m.t) {
      case "hello":
        bind("device", m.device || "家里的手机");
        bind("node", m.node || "—");
        bind("version", m.version ? (/^\d/.test(m.version) ? "v" : "") + m.version : "—");
        document.title = (m.device || "家里的手机") + " · SelfRC";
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
      if (send({ t: "tier", v: v })) { want.tier = String(v); setTierUI(v); veil("正在切换到 " + v + "p…"); playing = false; }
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
      if (send({ t: "text", s: input.value })) { input.value = ""; toast("已发送到手机", "ok"); }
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

  connect();
})();
