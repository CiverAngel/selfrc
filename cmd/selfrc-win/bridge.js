// SelfRC for Windows: the controller page's bridge (what window.SelfRC is
// in the Android and iOS shells). Calls go to the engine's local API; what
// only the window itself can do (open a device in its own window, open the
// browser, install) goes through window.selfrcNative, which the window
// provides. Opened in a plain browser, those go to the API or the browser.
(() => {
  "use strict";
  async function api(m, a) {
    const r = await fetch("/api/call", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ m: m, a: a || "" }),
    });
    if (!r.ok) throw new Error(r.status === 403 ? "请从 SelfRC 的窗口打开" : "出错了（" + r.status + "）");
    const j = await r.json();
    if (!j.ok) throw new Error(j.e || "出错了");
    return j.d || "";
  }
  // window.selfrcNative(id, m, a) answers later through __selfrcNativeDone,
  // so that installing (with Windows asking first) never freezes the window.
  const waits = new Map();
  let seq = 0;
  window.__selfrcNativeDone = (id, ok, d) => {
    const w = waits.get(id);
    if (!w) return;
    waits.delete(id);
    ok ? w.resolve(d) : w.reject(new Error(d || "出错了"));
  };
  function native(m, a) {
    if (!window.selfrcNative) return api(m, a);
    return new Promise((resolve, reject) => {
      const id = String(++seq);
      waits.set(id, { resolve, reject });
      Promise.resolve(window.selfrcNative(id, m, a || "")).catch((e) => {
        waits.delete(id);
        reject(e);
      });
    });
  }
  async function open(dns) {
    const j = JSON.parse(await api("open", dns));
    if (!window.selfrcNative) {
      window.open(j.url, "_blank");
      return "";
    }
    await native("view", JSON.stringify(j));
    return "";
  }
  const NATIVE = { install: 1, uninstall: 1, finish: 1, quit: 1 };
  document.body.classList.add("win");
  window.SelfRC = {
    platform: "windows",
    call(id, m, a) {
      const p = m === "open" ? open(a) : NATIVE[m] ? native(m, a) : api(m, a);
      p.then(
        (d) => window.__selfrc.done(id, true, d == null ? "" : String(d)),
        (e) => window.__selfrc.done(id, false, (e && e.message) || String(e))
      );
    },
    openUrl(u) {
      if (window.selfrcNative) native("openUrl", u).catch(() => window.open(u, "_blank"));
      else window.open(u, "_blank");
    },
    theme() {},
  };
})();
