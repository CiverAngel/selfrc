// Apple-style continuous corners for browsers without CSS corner-shape
// (Android WebView before Chrome 139, Safari / WKWebView on iPhone).
// For each rounded element it computes a smoothed-corner path (the "corner
// smoothing 60%" geometry Figma uses to match iOS) and hands it to CSS as
// --sq (the shape) and --sq-ring (a 1px outline of it); app.css does the
// rest under html.sq. Browsers with corner-shape keep using that instead.
(() => {
  "use strict";
  const CSSx = window.CSS;
  const force = /[?&]sq=force\b/.test(location.search); // preview the fallback on a new browser
  if (!CSSx || !CSSx.supports || (!force && CSSx.supports("corner-shape", "squircle"))) return;
  if (!CSSx.supports("clip-path", "path('M0 0H1V1Z')") || !window.ResizeObserver) return;
  document.documentElement.classList.add("sq");

  const SEL = ".hero, .group, .m-kpis, .guide, .note, .panel, .key, .sheet, .l-card, .who, .ri, .logo, .screen";
  const SMOOTH = 0.6;
  const f = (n) => Math.round(n * 100) / 100;

  function corner(r, budget) {
    let s = SMOOTH;
    let p = (1 + s) * r;
    if (p > budget) { // not enough room: smooth less, then shrink
      s = Math.max(0, Math.min(s, budget / r - 1));
      p = Math.min(p, budget);
    }
    const arc = 90 * (1 - s);
    const arcLen = Math.sin((arc / 2) * Math.PI / 180) * r * Math.SQRT2;
    const alpha = (90 - arc) / 2;
    const p3p4 = r * Math.tan((alpha / 2) * Math.PI / 180);
    const beta = 45 * s;
    const c = p3p4 * Math.cos(beta * Math.PI / 180);
    const d = c * Math.tan(beta * Math.PI / 180);
    const b = (p - arcLen - c - d) / 3;
    return { r, p, a: 2 * b, b, c, d, arcLen };
  }

  // Path of a w×h smoothed rectangle with radius r, offset by (x, y).
  function shape(x, y, w, h, r) {
    r = Math.max(0, Math.min(r, Math.min(w, h) / 2));
    if (r === 0) return `M${f(x)} ${f(y)}H${f(x + w)}V${f(y + h)}H${f(x)}Z`;
    const k = corner(r, Math.min(w, h) / 2);
    const { a, b, c, d, p, arcLen: l } = k;
    return [
      `M${f(x + w - p)} ${f(y)}`,
      `c${f(a)} 0 ${f(a + b)} 0 ${f(a + b + c)} ${f(d)}`,
      `a${f(r)} ${f(r)} 0 0 1 ${f(l)} ${f(l)}`,
      `c${f(d)} ${f(c)} ${f(d)} ${f(b + c)} ${f(d)} ${f(a + b + c)}`,
      `L${f(x + w)} ${f(y + h - p)}`,
      `c0 ${f(a)} 0 ${f(a + b)} ${f(-d)} ${f(a + b + c)}`,
      `a${f(r)} ${f(r)} 0 0 1 ${f(-l)} ${f(l)}`,
      `c${f(-c)} ${f(d)} ${f(-(b + c))} ${f(d)} ${f(-(a + b + c))} ${f(d)}`,
      `L${f(x + p)} ${f(y + h)}`,
      `c${f(-a)} 0 ${f(-(a + b))} 0 ${f(-(a + b + c))} ${f(-d)}`,
      `a${f(r)} ${f(r)} 0 0 1 ${f(-l)} ${f(-l)}`,
      `c${f(-d)} ${f(-c)} ${f(-d)} ${f(-(b + c))} ${f(-d)} ${f(-(a + b + c))}`,
      `L${f(x)} ${f(y + p)}`,
      `c0 ${f(-a)} 0 ${f(-(a + b))} ${f(d)} ${f(-(a + b + c))}`,
      `a${f(r)} ${f(r)} 0 0 1 ${f(l)} ${f(-l)}`,
      `c${f(c)} ${f(-d)} ${f(b + c)} ${f(-d)} ${f(a + b + c)} ${f(-d)}`,
      "Z",
    ].join("");
  }

  function apply(el) {
    const w = el.offsetWidth, h = el.offsetHeight;
    if (!w || !h) return;
    const r = parseFloat(getComputedStyle(el).getPropertyValue("--r")) || 0;
    const key = w + "x" + h + "@" + r;
    if (el.__sq === key) return;
    el.__sq = key;
    const outer = shape(0, 0, w, h, r);
    el.style.setProperty("--sq", `path('${outer}')`);
    el.style.setProperty("--sq-ring", `path(evenodd, '${outer}${shape(1, 1, w - 2, h - 2, Math.max(0, r - 1))}')`);
  }

  const ro = new ResizeObserver((list) => { for (const e of list) apply(e.target); });
  const seen = new WeakSet();
  function scan(root) {
    if (root.nodeType !== 1) return;
    if (root.matches(SEL) && !seen.has(root)) { seen.add(root); ro.observe(root); apply(root); }
    root.querySelectorAll(SEL).forEach((el) => { if (!seen.has(el)) { seen.add(el); ro.observe(el); apply(el); } });
  }
  function start() {
    scan(document.body);
    new MutationObserver((muts) => { for (const m of muts) m.addedNodes.forEach(scan); }).observe(document.body, { childList: true, subtree: true });
  }
  if (document.body) start(); else document.addEventListener("DOMContentLoaded", start);
})();
