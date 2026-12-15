// SelfRC controller app UI: boot → Tailscale login → device list.
// The native shell (Android MainActivity / iOS) exposes window.SelfRC:
//   SelfRC.call(id, method, arg)  async; answers with __selfrc.done(id, ok, data)
//                                 methods: state, devices, open, logout, restart,
//                                 prefs (save one phone's note / connect settings), app (version)
//   SelfRC.openUrl(url)           opens the Tailscale login page in the browser
//   SelfRC.theme(t)               "light" | "dark", so system bars follow
// and calls back into window.__selfrc (insets, fail, pause, toast, back).
// Opened in a desktop browser without the shell, it runs on demo data.
(() => {
  "use strict";
  const $ = (id) => document.getElementById(id);
  const root = document.documentElement;
  const body = document.body;
  // ?demo=… (desktop preview, or the iOS simulator in CI) runs on demo data even
  // inside the app; the shells never load the page with a query.
  const demo = new URLSearchParams(location.search).get("demo");
  const native = (!demo && window.SelfRC) || demoBridge();
  let demoShot = demo ? new URLSearchParams(location.search).get("shot") : ""; // "sheet": open the first phone's settings

  // ---------- bridge ----------
  const pending = new Map();
  let seq = 0;
  function call(method, arg) {
    return new Promise((resolve, reject) => {
      const id = String(++seq);
      pending.set(id, { resolve, reject });
      native.call(id, method, arg || "");
    });
  }
  let paused = false;
  window.__selfrc = {
    done(id, ok, data) {
      const p = pending.get(id);
      if (!p) return;
      pending.delete(id);
      ok ? p.resolve(data) : p.reject(new Error(data || "出错了"));
    },
    insets(top, bottom) {
      root.style.setProperty("--sat", top + "px");
      root.style.setProperty("--sab", bottom + "px");
    },
    fail(msg) { $("errText").textContent = msg; show("error"); },
    pause(p) { paused = !!p; if (!p) tick(); },
    toast,
    back() { // Android back key on the list: close the sheet, else let the shell go
      if (!sheet.classList.contains("in")) return false;
      closeSheet();
      return true;
    },
  };

  // ---------- helpers ----------
  let toastTimer = 0;
  function toast(text, kind) {
    const t = $("toast");
    t.className = "toast frost bar " + (kind || "");
    t.querySelector(".ic").innerHTML = kind === "bad"
      ? '<svg viewBox="0 0 24 24"><path d="M7 7l10 10M17 7 7 17"/></svg>'
      : '<svg viewBox="0 0 24 24"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>';
    t.querySelector(".tx").textContent = text;
    requestAnimationFrame(() => t.classList.add("in"));
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.classList.remove("in"), 2800);
  }
  function show(view) { if (body.dataset.view !== view) body.dataset.view = view; }
  function esc(s) { return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]); }
  function ago(iso) {
    const s = (Date.now() - Date.parse(iso)) / 1000;
    if (!(s >= 0)) return "离线";
    if (s < 120) return "刚刚离线";
    if (s < 3600) return Math.floor(s / 60) + " 分钟前在线";
    if (s < 86400) return Math.floor(s / 3600) + " 小时前在线";
    return Math.floor(s / 86400) + " 天前在线";
  }

  // ---------- theme ----------
  function setTheme(t) {
    root.dataset.theme = t;
    try { localStorage.setItem("theme", t); } catch (e) { /* private mode */ }
    if (native.theme) native.theme(t);
  }
  document.querySelectorAll(".theme-btn").forEach((b) => {
    b.onclick = () => setTheme(root.dataset.theme === "dark" ? "light" : "dark");
  });
  if (native.theme) native.theme(root.dataset.theme || "light");

  // ---------- state machine ----------
  let authURL = "";
  let timer = 0;
  let lastDevs = "";
  async function tick() {
    clearTimeout(timer);
    if (paused) return;
    if (body.dataset.view === "setup") { timer = setTimeout(tick, 1000); return; } // Windows: the install page stays put
    let next = 1000;
    try {
      const st = JSON.parse(await call("state"));
      switch (st.state) {
        case "Running":
          $("user").textContent = st.user || "—";
          if (WIN && body.dataset.view !== "list") refreshHost();
          show("list");
          await refresh();
          next = 4000;
          break;
        case "NeedsLogin":
          show("login");
          authURL = st.auth_url || "";
          $("loginBtn").disabled = !authURL;
          $("loginBtn").textContent = authURL ? "登录" : "正在准备…";
          break;
        case "NeedsMachineAuth":
          show("login");
          $("loginBtn").disabled = true;
          $("loginBtn").textContent = "等待管理员批准这台设备";
          break;
        default: // NoState, Starting, Stopped: still coming up
          if (body.dataset.view !== "list") show("boot");
      }
    } catch (e) {
      if (body.dataset.view === "boot") next = 1500;
    }
    timer = setTimeout(tick, next);
  }

  // Each phone: the note the owner gave it (else the model name), whether it
  // is online, and the module version it runs. Tap the row to connect, ⓘ for
  // its settings.
  let devs = [];
  const label = (d) => d.note || d.title;
  // Computers (SelfRC for Windows) call themselves selfrc-desktop-… until they answer /api/me.
  const isPC = (d) => d.kind === "desktop" || /^selfrc-desktop-/.test(d.name || "");
  function status(d) { return d.online ? "在线" : d.last_seen ? ago(d.last_seen) : "离线"; }
  const ver = (v) => v ? (/^\d/.test(v) ? "v" + v : v) : ""; // the module says "0.1.13" (or "dev")
  function version(d) { return ver(d.version) || (d.asked ? "较旧（没有版本号）" : d.online ? "正在读取…" : "—"); }
  async function refresh() {
    const raw = await call("devices");
    if (raw === lastDevs) return;
    lastDevs = raw;
    devs = JSON.parse(raw);
    $("empty").hidden = devs.length > 0;
    $("guide").open = devs.length === 0;
    const busy = [...document.querySelectorAll("#devs .row.busy")].map((r) => r.dataset.dns);
    $("devs").innerHTML = devs.map((d, i) => {
      const meta = [d.note ? d.title : "", ver(d.version)].filter(Boolean).join(" · ");
      return `
      <div class="row ${d.online ? "on" : "off"}${busy.includes(d.dns) ? " busy" : ""}" role="listitem" data-i="${i}" data-dns="${esc(d.dns)}">
        <button class="hit" type="button">
          <span class="ri"><svg class="i"><use href="#i-${isPC(d) ? "pc" : "phone"}"/></svg></span>
          <span class="t"><span class="name">${esc(label(d))}</span>
            <span class="sub"><span class="dot"></span><span>${status(d)}</span>${meta ? `<span class="meta">· ${esc(meta)}</span>` : ""}</span></span>
          <span class="spin ink" aria-hidden="true"></span>
        </button>
        <button class="ibtn info" type="button" aria-label="${esc(label(d))} 的设置"><svg class="i"><use href="#i-info"/></svg></button>
      </div>`;
    }).join("");
    if (sheetDns) {
      const d = devs.find((x) => x.dns === sheetDns);
      if (d) fillAbout(d);
    }
    if (demoShot === "sheet" && devs.length) { demoShot = ""; openSheet(devs[0]); }
  }

  $("devs").addEventListener("click", async (e) => {
    const row = e.target.closest(".row");
    const d = row && devs[Number(row.dataset.i)];
    if (!d) return;
    if (e.target.closest(".info")) { openSheet(d); return; }
    if (!e.target.closest(".hit") || row.classList.contains("busy")) return;
    if (!d.online) {
      toast(label(d) + " 现在不在线，等它连上网再试");
      return;
    }
    row.classList.add("busy");
    try {
      await call("open", d.dns); // the shell switches to the console
    } catch (err) {
      toast("连不上 " + label(d) + "：" + err.message, "bad");
    }
    setTimeout(() => {
      document.querySelectorAll("#devs .row.busy").forEach((r) => { if (r.dataset.dns === d.dns) r.classList.remove("busy"); });
    }, 1200);
  });

  // ---------- one phone's settings (bottom sheet) ----------
  // Saved as soon as something changes, like iOS Settings. Fields the owner
  // never touched stay unset, so the phone's own defaults keep applying; the
  // controls show those defaults (def_tier / def_off from the phone).
  const sheet = $("sheet");
  const scrim = $("scrim");
  let sheetDns = "";
  let sp = {}; // what is saved for the phone in the sheet
  let noteTimer = 0;
  function fillAbout(d) {
    $("sModel").textContent = d.title;
    $("sVer").textContent = version(d);
  }
  const TIERS = { phone: [120, 240, 360, 480, 720], pc: [360, 480, 720, 1080, 1440, 2160] };
  function drawTierSeg(pc) {
    $("sTier").innerHTML = TIERS[pc ? "pc" : "phone"].map((v) => `<button type="button" data-v="${v}">${v === 2160 ? "原画" : v + "p"}</button>`).join("");
  }
  function setTierSeg(v) {
    $("sTier").querySelectorAll("button").forEach((b) => b.classList.toggle("on", Number(b.dataset.v) === v));
  }
  function openSheet(d) {
    clearTimeout(noteTimer);
    sheetDns = d.dns;
    sp = {};
    if (d.note) sp.note = d.note;
    if (d.tier) sp.tier = d.tier;
    if (typeof d.off === "boolean") sp.off = d.off;
    if (typeof d.taps === "boolean") sp.taps = d.taps;
    $("sTitle").textContent = label(d);
    $("sNote").value = d.note || "";
    $("sNote").placeholder = d.title;
    const pc = isPC(d);
    $("sOffRow").hidden = pc; // a computer has no screen to turn off
    $("sAboutH").textContent = pc ? "关于这台电脑" : "关于这台手机";
    $("sVerK").textContent = pc ? "SelfRC 版本" : "远控模块";
    $("sOff").checked = typeof d.off === "boolean" ? d.off : typeof d.def_off === "boolean" ? d.def_off : true;
    $("sTaps").checked = d.taps !== false;
    drawTierSeg(pc);
    setTierSeg(d.tier || d.def_tier || (pc ? 1080 : 240));
    fillAbout(d);
    sheet.style.transform = "";
    sheet.scrollTop = 0;
    sheet.classList.add("in");
    scrim.classList.add("in");
    body.classList.add("sheet-open");
  }
  function closeSheet() {
    if (!sheet.classList.contains("in")) return;
    if (noteTimer) { clearTimeout(noteTimer); noteTimer = 0; save(); }
    if (document.activeElement === $("sNote")) $("sNote").blur();
    sheet.style.transform = "";
    sheet.classList.remove("in");
    scrim.classList.remove("in");
    body.classList.remove("sheet-open");
    sheetDns = "";
  }
  async function save() {
    if (!sheetDns) return;
    const out = Object.assign({ dns: sheetDns }, sp);
    try {
      await call("prefs", JSON.stringify(out));
      lastDevs = "";
      refresh().catch(() => {});
    } catch (err) {
      toast("没存上：" + err.message, "bad");
    }
  }
  $("sNote").addEventListener("input", () => {
    const v = $("sNote").value.trim();
    if (v) sp.note = v; else delete sp.note;
    $("sTitle").textContent = v || $("sNote").placeholder;
    clearTimeout(noteTimer);
    noteTimer = setTimeout(() => { noteTimer = 0; save(); }, 600);
  });
  $("sNote").addEventListener("keydown", (e) => { if (e.key === "Enter") $("sNote").blur(); });
  $("sNote").addEventListener("blur", () => { if (noteTimer) { clearTimeout(noteTimer); noteTimer = 0; save(); } });
  $("sOff").addEventListener("change", () => { sp.off = $("sOff").checked; save(); });
  $("sTaps").addEventListener("change", () => { sp.taps = $("sTaps").checked; save(); });
  $("sTier").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    sp.tier = Number(b.dataset.v);
    setTierSeg(sp.tier);
    save();
  });
  $("sheetDone").onclick = closeSheet;
  scrim.onclick = closeSheet;
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") closeSheet(); });

  // Drag the grabber or the title down to dismiss.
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
    if (fast || dragT > sheet.offsetHeight / 4) closeSheet();
    else sheet.style.transform = "";
  }
  [$("grab"), $("sheetHead")].forEach((el) => {
    el.addEventListener("pointerdown", dragDown);
    el.addEventListener("pointermove", dragMove);
    el.addEventListener("pointerup", dragEnd);
    el.addEventListener("pointercancel", dragEnd);
  });

  $("loginBtn").onclick = () => {
    if (!authURL) return;
    native.openUrl(authURL);
    $("loginHint").hidden = false;
  };

  let armed = 0;
  $("logoutBtn").onclick = async () => {
    const b = $("logoutBtn");
    if (!armed) {
      b.classList.add("armed");
      b.querySelector(".k").textContent = native.platform === "windows" ? "再点一次确认退出（别的设备也连不上这台电脑了）" : "再点一次确认退出";
      armed = setTimeout(() => { armed = 0; b.classList.remove("armed"); b.querySelector(".k").textContent = "退出登录"; }, 3000);
      return;
    }
    clearTimeout(armed); armed = 0;
    b.classList.remove("armed");
    b.querySelector(".k").textContent = "退出登录";
    lastDevs = "";
    $("devs").innerHTML = "";
    show("boot");
    try { await call("logout"); } catch (e) { toast("退出失败：" + e.message, "bad"); }
    tick();
  };

  $("retryBtn").onclick = () => { show("boot"); call("restart").catch(() => {}); tick(); };

  // ---------- SelfRC for Windows: this computer, key login, install ----------
  // The same program also lets other devices control this computer; the
  // engine answers "host" with how that side is doing.
  const WIN = native.platform === "windows";
  // A button that needs a second click within 3 s (like 退出登录).
  function armed2(b, text, run, lab = b) {
    let t = 0;
    const label = lab.textContent;
    const reset = () => { clearTimeout(t); t = 0; b.classList.remove("armed"); lab.textContent = label; };
    b.onclick = () => {
      if (!t) {
        b.classList.add("armed");
        lab.textContent = text;
        t = setTimeout(reset, 3000);
        return;
      }
      reset();
      run();
    };
  }
  async function refreshHost() {
    let h;
    try { h = JSON.parse(await call("host")); } catch (e) { return; }
    const up = h.state === "Running";
    $("hTitle").textContent = h.title;
    $("hDot").classList.toggle("on", up);
    $("hState").textContent = !up ? "正在连接 Tailscale…" : h.watching ? "有 " + h.watching + " 台设备正在看" : "别的设备可以控制它";
    $("hPass").textContent = h.passcode ? "已设置" : "还没设";
    $("hPassReset").hidden = !h.passcode;
    const svc = h.mode === "service";
    $("hSvc").textContent = svc ? "已开启" : "没安装";
    // A newer SelfRC.exe opened beside the installed one offers to update it.
    const me = window.selfrcWin || {};
    const upd = svc && me.version && h.version && me.version !== h.version && !me.installed;
    $("installBtn").hidden = svc && !upd;
    $("installBtn").querySelector("b").textContent = upd ? "把这台电脑上的 SelfRC 更新到 v" + me.version : "安装到这台电脑";
    $("uninstallBtn").hidden = !svc;
    $("hNote").textContent = (h.passcode ? "" : "还没有访问口令：第一台连进来的设备会让你设一个。")
      + (svc ? "已经装成系统服务：开机自动运行，不用开着这个窗口，锁屏和管理员确认框也能控制。"
             : "现在没安装：关掉这个窗口，别的设备就不能控制这台电脑了。安装后开机自动运行，锁屏也能控制。");
    $("hTier").querySelectorAll("button").forEach((b) => b.classList.toggle("on", Number(b.dataset.v) === h.tier));
  }
  if (WIN) {
    $("appName").textContent = "SelfRC for Windows";
    $("keyForm").addEventListener("submit", async (e) => {
      e.preventDefault();
      const k = $("keyInp").value.trim();
      if (!k) { $("keyInp").focus(); return; }
      const b = $("keyForm").querySelector("button");
      b.disabled = true;
      b.textContent = "正在登录…";
      try {
        await call("keyLogin", k);
        $("keyInp").value = "";
        toast("登录成功");
        tick();
      } catch (err) {
        toast(err.message, "bad");
      } finally {
        b.disabled = false;
        b.textContent = "登录";
      }
    });
    armed2($("hPassReset"), "再点一次", async () => {
      try {
        await call("resetPass");
        toast("口令已清除，下一台连进来的设备会重新设置");
      } catch (err) { toast(err.message, "bad"); }
      refreshHost();
    });
    $("hTier").addEventListener("click", async (e) => {
      const b = e.target.closest("button");
      if (!b) return;
      try {
        await call("setTier", b.dataset.v);
        toast("别的设备下次连过来时用 " + b.textContent);
      } catch (err) { toast(err.message, "bad"); }
      refreshHost();
    });
    $("installBtn").onclick = () => install();
    armed2($("uninstallBtn"), "再点一次确认卸载（卸载后别人就控制不了这台电脑）", async () => {
      setupPage("busy", "正在卸载…");
      try {
        await call("uninstall");
        setupPage("removed");
      } catch (err) {
        toast(err.message, "bad");
        show("list");
        tick();
      }
    }, $("uninstallBtn").querySelector(".k"));

    // The install page: shown when SelfRC.exe is opened and not installed.
    // After installing, the user decides about the desktop icon.
    let setupState = "";
    let canStart = false;
    const SETUP_P = {
      ask: "装好后开机自动运行：用手机或别的电脑随时能控制这台电脑，锁屏时也行；在这里也能控制你的手机和别的电脑。",
      busy: "请在 Windows 弹出的窗口里点「是」。",
      repair: "已经安装了，但后台服务还没准备好。好了以后这里会自动打开；一直不行的话点「修复」重新安装一次。",
      done: "已经装成系统服务：开机自动运行，关掉这个窗口也能被控制。以后从开始菜单打开 SelfRC。",
      removed: "SelfRC 已经从这台电脑上移除，别的设备不能再控制它了。",
    };
    function setupPage(state, busyText, busyNote) {
      setupState = state;
      $("setupH").textContent = { ask: "安装 SelfRC", busy: busyText || "正在安装…", done: "安装好了", removed: "已经卸载", repair: "SelfRC 还没启动起来" }[state];
      $("setupP").textContent = (state === "busy" && busyNote) || SETUP_P[state];
      $("setupWho").hidden = state !== "ask" && state !== "repair";
      $("deskRow").hidden = state !== "done";
      $("setupBtn").textContent = { ask: "安装", busy: "请稍候…", done: "完成", removed: "关闭", repair: "修复" }[state];
      $("setupBtn").disabled = state === "busy";
      $("tryBtn").hidden = state !== "ask" || !canStart;
      show("setup");
    }
    async function install() {
      const from = body.dataset.view;
      setupPage("busy");
      try {
        await call("install");
        setupPage("done");
      } catch (err) {
        toast(err.message, "bad");
        if (from === "list") { show("list"); tick(); } else setupPage("ask");
      }
    }
    $("setupBtn").onclick = async () => {
      if (setupState === "ask" || setupState === "repair") return install();
      if (setupState === "removed") return call("quit");
      if (setupState !== "done") return;
      setupPage("busy", "正在打开…", "正在等 SelfRC 服务启动，一般几秒钟。");
      try {
        await call("finish", $("deskChk").checked ? "1" : ""); // the window then shows the installed SelfRC
      } catch (err) {
        toast(err.message, "bad");
        setupPage("done");
      }
    };
    $("tryBtn").onclick = async () => {
      show("boot");
      try {
        await call("start");
      } catch (err) {
        toast(err.message, "bad");
        setupPage("ask");
        return;
      }
      tick();
    };
    call("app").then((raw) => {
      const a = JSON.parse(raw);
      canStart = !!a.canStart;
      if (a.mode === "setup") setupPage("ask");
      else if (a.mode === "repair") setupPage("repair");
    }).catch(() => {});
    setInterval(() => { if (body.dataset.view === "list" && !document.hidden) refreshHost(); }, 4000);
  }

  call("app").then((raw) => {
    const a = JSON.parse(raw);
    $("appVer").textContent = "v" + a.version + (a.build ? " (" + a.build + ")" : "");
  }).catch(() => {});

  tick();

  // ---------- demo bridge (desktop preview only, no real data) ----------
  function demoBridge() {
    const q = new URLSearchParams(location.search);
    let state = q.get("demo") === "list" ? "Running" : "Starting";
    const t0 = Date.now();
    const devices = q.get("demo") === "empty" ? [] : [
      { name: "selfrc-pixel-8", title: "Pixel 8", dns: "selfrc-pixel-8.example.ts.net", ip: "100.64.0.2", online: true, note: "客厅", tier: 480, asked: true, version: "0.1.13", def_tier: 240, def_off: true },
      { name: "selfrc-galaxy-s23", title: "Galaxy S23", dns: "selfrc-galaxy-s23.example.ts.net", ip: "100.64.0.4", online: true, asked: true, version: "0.1.13", def_tier: 240, def_off: true },
      { name: "selfrc-desktop-study", title: "Desktop Study", dns: "selfrc-desktop-study.example.ts.net", ip: "100.64.0.5", online: true, asked: true, kind: "desktop", version: "0.2.0", def_tier: 1080, def_off: false },
      { name: "selfrc-xiaomi-13", title: "Xiaomi 13", dns: "selfrc-xiaomi-13.example.ts.net", ip: "100.64.0.3", online: false, last_seen: new Date(Date.now() - 3 * 3600e3).toISOString() },
    ];
    if (q.get("demo") === "empty") state = "Running";
    const answer = (id, ok, data) => setTimeout(() => window.__selfrc.done(id, ok, data), 120);
    return {
      call(id, method, arg) {
        if (method === "state") {
          if (state === "Starting" && Date.now() - t0 > 900) state = "NeedsLogin";
          answer(id, true, JSON.stringify({ state, auth_url: state === "NeedsLogin" ? "https://login.tailscale.com/a/demo" : "", user: "you@example.com" }));
        } else if (method === "devices") answer(id, true, JSON.stringify(devices));
        else if (method === "open") answer(id, false, "演示模式，没有真的设备");
        else if (method === "logout") { state = "NeedsLogin"; answer(id, true, ""); }
        else if (method === "app") answer(id, true, JSON.stringify({ version: "0.1.7", build: "8" }));
        else if (method === "prefs") {
          const p = JSON.parse(arg);
          const d = devices.find((x) => x.dns === p.dns);
          if (d) { ["note", "tier", "off", "taps"].forEach((k) => { if (k in p) d[k] = p[k]; else delete d[k]; }); }
          answer(id, !!d, d ? "" : "没有这台设备");
        }
        else answer(id, true, "");
      },
      openUrl() { setTimeout(() => { state = "Running"; }, 1500); },
    };
  }
})();
