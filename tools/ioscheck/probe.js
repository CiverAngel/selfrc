// WebCodecs probe for the iOS check: decodes the start of each fixture segment
// in several ways and reports, per way, how many frames came out and how bright
// the picture is (the fixture shows a white settings page: bright = right,
// ~0 = black). Found because iOS 16.4 drew 480p / 720p black while Chrome did not.
//   GET /probe.html?run=probe-old   (server.py) -> <out>/probe-old.jsonl
(async function () {
  "use strict";
  const RUN = new URLSearchParams(location.search).get("run") || "probe";
  const out = document.getElementById("out");
  const report = (o) => {
    o.at = Math.round(performance.now());
    out.textContent = JSON.stringify(o);
    try { navigator.sendBeacon("/report?run=" + RUN, JSON.stringify(o)); } catch (e) { /* ignore */ }
  };
  report({ ev: "probe-start", ua: navigator.userAgent, VideoDecoder: !!window.VideoDecoder });
  if (!window.VideoDecoder) { report({ ev: "done" }); return; }
  const fx = await (await fetch("/fixture.json")).json();
  const b64 = (s) => { const t = atob(s); const u = new Uint8Array(t.length); for (let i = 0; i < t.length; i++) u[i] = t.charCodeAt(i); return u; };
  const hex2 = (n) => (n < 16 ? "0" : "") + n.toString(16);

  function boxes(b, from, to) {
    const r = [];
    const dv = new DataView(b.buffer, b.byteOffset, b.byteLength);
    for (let i = from; i + 8 <= to;) {
      const size = dv.getUint32(i);
      if (size < 8 || i + size > to) break;
      r.push({ type: String.fromCharCode(b[i + 4], b[i + 5], b[i + 6], b[i + 7]), start: i + 8, end: i + size });
      i += size;
    }
    return r;
  }
  function avcC(b) {
    let lvl = boxes(b, 0, b.length);
    for (const w of ["moov", "trak", "mdia", "minf", "stbl", "stsd"]) {
      const x = lvl.find((y) => y.type === w);
      lvl = boxes(b, w === "stsd" ? x.start + 8 : x.start, x.end);
    }
    const c = boxes(b, lvl[0].start + 78, lvl[0].end).find((y) => y.type === "avcC");
    return b.slice(c.start, c.end);
  }
  const mdat = (b) => { const m = boxes(b, 0, b.length).find((y) => y.type === "mdat"); return b.subarray(m.start, m.end); };
  function params(c) {
    const nal = []; let i = 5;
    for (let pass = 0; pass < 2; pass++) {
      const n = pass === 0 ? c[i++] & 31 : c[i++];
      for (let k = 0; k < n; k++) { const len = (c[i] << 8) | c[i + 1]; i += 2; nal.push(c.subarray(i, i + len)); i += len; }
    }
    return { nal, lenSize: (c[4] & 3) + 1 };
  }
  function annexB(sample, lenSize, front) {
    const parts = front ? front.slice() : [];
    for (let i = 0; i + lenSize <= sample.length;) {
      let n = 0; for (let k = 0; k < lenSize; k++) n = n * 256 + sample[i + k];
      i += lenSize; parts.push(sample.subarray(i, i + n)); i += n;
    }
    const o = new Uint8Array(parts.reduce((a, p) => a + 4 + p.length, 0)); let j = 0;
    for (const p of parts) { o[j + 3] = 1; o.set(p, j + 4); j += 4 + p.length; }
    return o;
  }
  // The phone's encoder writes level_idc 10 (level 1.0) whatever the size.
  // avcC: [3] level; first SPS NAL at [8]: [11] its level_idc.
  function withLevel(c, lvl) { const o = c.slice(); o[3] = lvl; if (o[8] === 0x67) o[11] = lvl; return o; }

  function segment(i) {
    const seg = fx[i];
    let codec = "", cfg = null; const frames = [];
    for (const m of seg.msgs) {
      if (m.s !== undefined) { const j = JSON.parse(m.s); if (j.t === "init") codec = j.codec; continue; }
      const raw = b64(m.b); const kind = raw[0]; const b = raw.subarray(1);
      if (kind === 0) { cfg = avcC(b); continue; }
      if (!cfg || (!frames.length && kind !== 2)) continue;
      frames.push({ key: kind === 2, data: mdat(b) });
      if (frames.length >= 61) break;
    }
    return { codec, cfg, frames };
  }
  const segs = { 240: segment(0), 480: segment(fx.findIndex((x) => x.tier === 480)), 720: segment(fx.findIndex((x) => x.tier === 720)) };

  function brightness(cv, ctx) { // mean luma of the middle half
    const w = cv.width, h = cv.height;
    const d = ctx.getImageData(Math.floor(w / 4), Math.floor(h / 4), Math.max(1, Math.floor(w / 2)), Math.max(1, Math.floor(h / 2))).data;
    let s = 0;
    for (let i = 0; i < d.length; i += 4) s += 0.299 * d[i] + 0.587 * d[i + 1] + 0.114 * d[i + 2];
    return Math.round(s / (d.length / 4));
  }

  async function run(name, tier, o) {
    const s = segs[tier];
    let c = s.cfg, codec = s.codec;
    if (o.level) { c = withLevel(c, o.level); codec = "avc1." + hex2(c[1]) + hex2(c[2]) + hex2(c[3]); }
    const p = o.annexb ? params(c) : null;
    const cv = document.createElement("canvas");
    const ctx = cv.getContext("2d");
    let outputs = 0, first = null, last = null;
    const errors = [];
    const dec = new VideoDecoder({
      output: (f) => {
        try {
          if (cv.width !== f.displayWidth) { cv.width = f.displayWidth; cv.height = f.displayHeight; }
          ctx.drawImage(f, 0, 0);
          const L = brightness(cv, ctx);
          if (first === null) first = L;
          last = L;
        } catch (e) { errors.push("draw " + e.name + " " + e.message); }
        f.close();
        outputs++;
      },
      error: (e) => errors.push("error " + e.name + " " + e.message),
    });
    const cfg = { codec: codec, optimizeForLatency: true };
    if (!o.annexb) cfg.description = c;
    if (o.sw) cfg.hardwareAcceleration = "prefer-software";
    let supported;
    try { supported = (await VideoDecoder.isConfigSupported(cfg)).supported; } catch (e) { supported = "throws " + e.message; }
    try { dec.configure(cfg); } catch (e) { errors.push("configure " + e.name + " " + e.message); }
    if (o.wait) await new Promise((r) => setTimeout(r, o.wait));
    const list = o.twiceKey ? [s.frames[0]].concat(s.frames) : s.frames;
    let ts = 0;
    for (const f of list) {
      if (dec.state !== "configured") break;
      const data = p ? annexB(f.data, p.lenSize, f.key ? p.nal : null) : f.data.slice();
      try { dec.decode(new EncodedVideoChunk({ type: f.key ? "key" : "delta", timestamp: ts, data: data })); }
      catch (e) { errors.push("decode " + e.name + " " + e.message); break; }
      ts += 16667;
      if (o.paced) await new Promise((r) => setTimeout(r, 16));
    }
    try {
      await Promise.race([dec.flush(), new Promise((_, no) => setTimeout(() => no(new Error("timeout")), 8000))]);
    } catch (e) { errors.push("flush " + (e.name || "") + " " + e.message); }
    try { dec.close(); } catch (e) { /* closed */ }
    report({ ev: "probe", name: name, codec: codec, supported: supported, sent: list.length, outputs: outputs, firstLum: first, lastLum: last, errors: errors.slice(0, 3) });
  }

  const ways = [
    ["annexb-240", 240, { annexb: true }],
    ["annexb-480", 480, { annexb: true }],
    ["annexb-720", 720, { annexb: true }],
    ["annexb-480-level4.0", 480, { annexb: true, level: 0x28 }],
    ["annexb-720-level5.1", 720, { annexb: true, level: 0x33 }],
    ["annexb-480-twicekey", 480, { annexb: true, twiceKey: true }],
    ["annexb-480-wait500", 480, { annexb: true, wait: 500 }],
    ["annexb-480-paced", 480, { annexb: true, paced: true }],
    ["annexb-480-sw", 480, { annexb: true, sw: true }],
    ["avcc-240", 240, {}],
    ["avcc-480", 480, {}],
    ["avcc-240-level4.0", 240, { level: 0x28 }],
    ["avcc-480-level4.0", 480, { level: 0x28 }],
    ["avcc-720-level5.1", 720, { level: 0x33 }],
  ];
  for (const [n, t, o] of ways) {
    try { await run(n, t, o); } catch (e) { report({ ev: "probe", name: n, crash: String(e) }); }
  }
  report({ ev: "done" });
})();
