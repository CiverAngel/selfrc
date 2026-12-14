(function () {
  "use strict";
  // The same page runs inside the 小豆爱控 app: there window.ksu runs
  // commands in the app's root shell and window.selfrcApp does the app's own
  // steps (put the service in place, start, stop).
  const app = window.selfrcApp || null;
  const MOD_BIN = "/data/adb/modules/selfrc/bin/selfrcd";
  const APP_BIN = "/data/adb/selfrc-app/bin/selfrcd";
  let BIN = MOD_BIN;
  const $ = (id) => document.getElementById(id);
  const $$ = (sel) => Array.from(document.querySelectorAll(sel));
  const root = document.documentElement;

  // Inside the app the page carries the app's own name (header, root prompt).
  const appName = app && app.name ? app.name() : "";
  if (appName) {
    document.title = appName;
    document.querySelector(".a-top b").textContent = appName;
    $$(".app-name").forEach((e) => { e.textContent = appName; });
  }

  // ---------- running shell commands through the root manager ----------
  let cbSeq = 0;
  function exec(cmd) {
    if (typeof window.ksu === "undefined") return demoExec(cmd);
    return new Promise((resolve, reject) => {
      const name = "selfrc_cb_" + Date.now() + "_" + (cbSeq++);
      window[name] = (errno, stdout, stderr) => {
        delete window[name];
        resolve({ errno: errno, stdout: stdout || "", stderr: stderr || "" });
      };
      try { window.ksu.exec(cmd, "{}", name); } catch (e) { delete window[name]; reject(e); }
    });
  }
  async function run(args) {
    const r = await exec(BIN + " " + args);
    if (r.errno !== 0) throw new Error((r.stderr || r.stdout || "命令失败").replace(/^出错了：/, "").trim());
    return r.stdout.trim();
  }
  // Single-quote for sh.
  const q = (s) => "'" + String(s).replace(/'/g, "'\\''") + "'";

  // ---------- small UI helpers ----------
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
    toastTimer = setTimeout(() => t.classList.remove("in"), 2600);
  }

  function sheet(opts) {
    return new Promise((resolve) => {
      $("sheetTitle").textContent = opts.title;
      $("sheetText").textContent = opts.text || "";
      const input = $("sheetInput");
      input.hidden = !opts.input;
      if (opts.input) {
        input.value = opts.value || "";
        input.placeholder = opts.placeholder || "";
        input.type = opts.secret ? "password" : "text";
      }
      const ok = $("sheetOk");
      ok.textContent = opts.ok || "确定";
      ok.className = "btn lg block " + (opts.danger ? "danger-ink" : "pri");
      const done = (v) => {
        $("sheet").classList.remove("in");
        $("scrim").classList.remove("in");
        ok.onclick = $("sheetCancel").onclick = $("scrim").onclick = null;
        resolve(v);
      };
      ok.onclick = () => done(opts.input ? input.value.trim() : true);
      $("sheetCancel").onclick = $("scrim").onclick = () => done(opts.input ? null : false);
      $("sheet").classList.add("in");
      $("scrim").classList.add("in");
      if (opts.input) setTimeout(() => input.focus(), 300);
    });
  }

  function busy(btn, p) {
    btn.disabled = true;
    return p.finally(() => { btn.disabled = false; });
  }

  // ---------- theme ----------
  $("themeBtn").onclick = () => {
    const d = root.dataset.theme === "dark" ? "light" : "dark";
    root.dataset.theme = d;
    try { localStorage.setItem("theme", d); } catch (e) { /* ignore */ }
    if (app) app.theme(d);
  };

  // ---------- tabs ----------
  let tab = "status";
  $$("#tabs button").forEach((b) => {
    b.onclick = () => {
      $$("#tabs button").forEach((x) => x.classList.toggle("on", x === b));
      tab = b.dataset.t === "guide" ? "status" : b.dataset.t;
      $$(".page").forEach((p) => { p.hidden = p.dataset.tab !== tab; });
      if (b.dataset.t === "guide") {
        const g = $("guide");
        g.open = true;
        g.scrollIntoView({ behavior: "smooth" });
      } else {
        scrollTo(0, 0);
      }
      if (tab === "log") loadLogs();
    };
  });

  // ---------- status ----------
  let st = null;

  function fmtUptime(sec) {
    const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
    if (d) return d + " 天 " + h + " 小时";
    if (h) return h + " 小时 " + m + " 分";
    return m + " 分钟";
  }
  function fmtWhen(iso) {
    const t = new Date(iso), now = new Date();
    const hm = String(t.getHours()).padStart(2, "0") + ":" + String(t.getMinutes()).padStart(2, "0");
    if (t.toDateString() === now.toDateString()) return "今天 " + hm;
    const y = new Date(now); y.setDate(now.getDate() - 1);
    if (t.toDateString() === y.toDateString()) return "昨天 " + hm;
    return (t.getMonth() + 1) + "月" + t.getDate() + "日 " + hm;
  }

  function showHero(id) {
    ["heroOn", "heroLogin", "heroWait", "heroDown", "heroRoot"].forEach((h) => { $(h).hidden = h !== id; });
  }

  function render(s) {
    st = s;
    if (!s.running) {
      showHero("heroDown");
      $("kBat").textContent = $("kChg").textContent = $("kView").textContent = $("kTier").textContent = "—";
      $("expiryNote").hidden = $("passNote").hidden = true;
      return;
    }
    const ts = s.tailscale || {};
    switch (ts.state) {
      case "Running":
      case "Dev":
        showHero("heroOn");
        $("url").textContent = s.url || (ts.state === "Dev" ? "调试模式" : "—");
        $("fHost").textContent = ts.hostname || "—";
        $("fIP").textContent = (ts.ips && ts.ips[0]) || "—";
        $("fUp").textContent = fmtUptime(s.uptime_sec || 0);
        $("fLast").textContent = s.last_access ? fmtWhen(s.last_access.time) + " · " + (s.last_access.node || "") : "还没有";
        break;
      case "NeedsLogin":
        showHero("heroLogin");
        break;
      case "NeedsMachineAuth":
        showHero("heroWait");
        $("waitTitle").textContent = "等你批准";
        $("waitText").textContent = "到 Tailscale 管理后台批准这台设备后就能用了。";
        break;
      default:
        showHero("heroWait");
        $("waitTitle").textContent = "正在连接";
        $("waitText").textContent = "Tailscale 正在启动（" + (ts.state || "…") + "），稍等几秒。";
    }

    const b = s.battery;
    $("kBat").innerHTML = b ? b.level + "<small>%</small>" : "—";
    $("kChg").textContent = b ? (b.charging ? "充电中" : "没充电") : "—";
    const v = s.video || {};
    $("kView").innerHTML = (v.viewers || 0) + "<small>人</small>";
    $("kTier").textContent = ((v.viewers ? v.tier : 0) || s.settings.tier) + "p";

    let days = null;
    if (!ts.expiry_disabled && ts.key_expiry && !ts.key_expiry.startsWith("0001")) {
      days = Math.floor((new Date(ts.key_expiry) - Date.now()) / 86400000);
    }
    $("expiryNote").hidden = days === null || ts.state !== "Running";
    if (days !== null) {
      $("expiryText").textContent = "Tailscale 登录 " + Math.max(days, 0) + " 天后过期，过期后在外面连不上。到管理后台关闭这台手机的密钥过期。";
    }
    $("passNote").hidden = !!s.passcode_set || ts.state !== "Running";

    // settings tab
    const set = s.settings || {};
    $$("#tierSeg button").forEach((x) => x.classList.toggle("on", Number(x.dataset.v) === set.tier));
    $$("#idleSeg button").forEach((x) => x.classList.toggle("on", Number(x.dataset.v) === set.idle_stop_sec));
    $$("[data-set]").forEach((c) => { c.checked = !!set[c.dataset.set]; });
    $("vName").textContent = set.name || s.name || "—";
    $("vUser").textContent = ts.user || "—";
    $("vVer").textContent = "v" + (s.version || "?") + (app ? " · App v" + app.version() : "");
  }

  async function refresh() {
    try {
      render(JSON.parse(await run("status --json")));
    } catch (e) {
      render({ running: false });
      $("downText").textContent = "读不到服务状态：" + e.message;
    }
  }

  // ---------- logs ----------
  const kindText = { setup: "设置口令", login: "输入口令", logout: "退出登录", open: "开始控制", close: "结束控制", denied: "拒绝访问", "passcode-reset": "重置口令", "tailscale-logout": "退出 Tailscale" };
  async function loadLogs() {
    try {
      const list = JSON.parse(await run("log --json -n 60")) || [];
      const ul = $("logList");
      ul.textContent = "";
      if (!list.length) {
        ul.innerHTML = "<li><b>还没有记录</b><small>有人打开网址后会出现在这里</small></li>";
      }
      list.reverse().forEach((e) => {
        const li = document.createElement("li");
        const title = document.createElement("b");
        title.textContent = (e.node ? e.node + " " : "") + (kindText[e.kind] || e.kind);
        const chip = document.createElement("span");
        chip.className = "chip " + (!e.ok ? "bad" : e.kind === "open" ? "info" : e.kind === "close" ? "plain" : "ok");
        chip.textContent = !e.ok ? "失败" : e.kind === "open" ? "控制" : e.kind === "close" ? "结束" : "成功";
        const small = document.createElement("small");
        small.className = "mono";
        small.textContent = fmtWhen(e.time) + (e.detail ? " · " + e.detail : "");
        li.append(title, chip, small);
        ul.appendChild(li);
      });
    } catch (e) { /* daemon down: keep old list */ }
    try {
      const lines = JSON.parse(await run("log daemon --json -n 80")) || [];
      $("daemonLog").textContent = lines.length ? lines.join("\n") : "—";
    } catch (e) { $("daemonLog").textContent = "读不到日志：" + e.message; }
  }

  // ---------- actions ----------
  $("copyUrl").onclick = () => {
    const text = $("url").textContent;
    const fallback = () => {
      const ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      try { document.execCommand("copy"); } catch (e) { /* ignore */ }
      ta.remove();
    };
    (navigator.clipboard ? navigator.clipboard.writeText(text).catch(fallback) : Promise.resolve(fallback()))
      .then(() => toast("网址已复制", "ok"));
  };

  $("loginBtn").onclick = (e) => busy(e.currentTarget, (async () => {
    try {
      await run("login");
      await run("open-login");
      toast("已在浏览器打开登录页", "ok");
    } catch (err) { toast(err.message, "bad"); }
    refresh();
  })());

  $("keyBtn").onclick = async () => {
    const key = await sheet({
      title: "用认证密钥登录",
      text: "在 Tailscale 管理后台 Settings → Keys 生成一个 Auth key，粘贴到这里。",
      input: true, secret: true, placeholder: "tskey-auth-…", ok: "登录"
    });
    if (!key) return;
    if (!/^tskey-[A-Za-z0-9_-]+$/.test(key)) { toast("这不像 Tailscale 的认证密钥", "bad"); return; }
    // The answer can take a while on a slow network: say so meanwhile.
    showHero("heroWait");
    $("waitTitle").textContent = "正在登录";
    $("waitText").textContent = "正在用认证密钥登录 Tailscale，网络慢的话要十几秒。";
    try {
      const out = await run("login --authkey " + q(key));
      toast(/已登录/.test(out) ? "已登录 Tailscale" : "还在登录，稍等一会", "ok");
    } catch (err) { toast(err.message, "bad"); }
    refresh();
  };

  $("startBtn").onclick = (e) => busy(e.currentTarget, (async () => {
    try {
      if (app) {
        const r = await exec(app.setup("start"));
        if (r.errno !== 0) throw new Error(r.stdout.trim() || "启动失败");
        toast("正在启动", "ok");
        await waitRunning(12);
        refresh();
        return;
      }
      await run("start");
      toast("正在启动", "ok");
    } catch (err) { toast(err.message, "bad"); }
    setTimeout(refresh, 3000);
  })());

  // Only in the app, when it runs the service itself (not the module).
  $("stopBtn").onclick = async () => {
    if (!(await sheet({ title: "停止远控？", text: "停止后在外面就连不上这台手机了，开机也不会自动启动。回到这里点「启动远控服务」可以重新开启。", ok: "停止", danger: true }))) return;
    try {
      const r = await exec(app.setup("stop"));
      if (r.errno !== 0) throw new Error(r.stdout.trim() || "停止失败");
      toast("远控服务几秒内停止", "ok");
    } catch (err) { toast(err.message, "bad"); }
    setTimeout(refresh, 6000);
  };

  $("restartBtn").onclick = async () => {
    if (!(await sheet({ title: "重启远控服务？", text: "正在控制的人会断开几秒，然后自动重连。", ok: "重启" }))) return;
    try { await run("restart"); toast("远控服务正在重启", "ok"); } catch (err) { toast(err.message, "bad"); }
    setTimeout(refresh, 4000);
  };

  $("resetPassBtn").onclick = async () => {
    if (!(await sheet({ title: "重置访问口令？", text: "所有已登录的设备都会退出。下次打开网址时重新设置口令。", ok: "重置", danger: true }))) return;
    try { await run("passcode-reset"); toast("访问口令已重置", "ok"); } catch (err) { toast(err.message, "bad"); }
    refresh();
  };

  $("logoutBtn").onclick = async () => {
    if (!(await sheet({ title: "退出 Tailscale 登录？", text: "退出后在外面就连不上这台手机了，要回到手机旁边重新登录。", ok: "退出登录", danger: true }))) return;
    try { await run("logout"); toast("已退出 Tailscale", "ok"); } catch (err) { toast(err.message, "bad"); }
    refresh();
  };

  $("nameBtn").onclick = async () => {
    const name = await sheet({ title: "显示的名字", text: "在外面打开控制台时看到的名字，最多 24 个字。", input: true, value: $("vName").textContent, ok: "保存" });
    if (name === null) return;
    try { await run("set name " + q(name)); toast("已保存", "ok"); } catch (err) { toast(err.message, "bad"); }
    refresh();
  };

  function segSetting(segId, key) {
    $(segId).addEventListener("click", async (e) => {
      const b = e.target.closest("button");
      if (!b) return;
      $$("#" + segId + " button").forEach((x) => x.classList.toggle("on", x === b));
      try { await run("set " + key + " " + q(b.dataset.v)); } catch (err) { toast(err.message, "bad"); }
      refresh();
    });
  }
  segSetting("tierSeg", "tier");
  segSetting("idleSeg", "idle_stop_sec");

  $$("[data-set]").forEach((c) => {
    c.addEventListener("change", async () => {
      try { await run("set " + c.dataset.set + " " + (c.checked ? "true" : "false")); } catch (err) { toast(err.message, "bad"); }
      refresh();
    });
  });

  // ---------- start ----------
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  // The service needs a second or two before it answers.
  async function waitRunning(sec) {
    for (let i = 0; i < sec; i++) {
      try { if (JSON.parse(await run("status --json")).running) return; } catch (e) { /* not yet */ }
      await sleep(1000);
    }
  }

  // In the app: get root, put the service in place and start it.
  // false = no root yet (the page asks for it).
  async function appSetup() {
    showHero("heroWait");
    $("waitTitle").textContent = "正在开启";
    $("waitText").textContent = "第一次打开时，root 工具会问要不要给「" + appName + "」授权，点「允许」。";
    const id = await exec("id -u").catch(() => ({ errno: 1, stdout: "" }));
    if (id.errno !== 0 || id.stdout.trim() !== "0") {
      showHero("heroRoot");
      return false;
    }
    const r = await exec(app.setup("install"));
    const out = r.stdout.trim();
    if (r.errno !== 0) {
      showHero("heroDown");
      $("downText").textContent = "没能装好远控服务：" + (out || "错误 " + r.errno);
      return false;
    }
    const last = out.split("\n").pop();
    BIN = last === "module" ? MOD_BIN : APP_BIN;
    $("modNote").hidden = last !== "module";
    $("stopBtn").hidden = last === "module";
    if (last === "app") {
      $("waitTitle").textContent = "正在启动";
      $("waitText").textContent = "远控服务正在启动，稍等几秒。";
      await waitRunning(12);
    }
    return true;
  }

  let ticking = false;
  async function start() {
    if (app && !(await appSetup())) return;
    refresh();
    if (ticking) return;
    ticking = true;
    setInterval(() => { if (!document.hidden && tab === "status") refresh(); }, 4000);
  }
  $("rootBtn").onclick = (e) => busy(e.currentTarget, start());

  // The app's back key: close the sheet if one is open.
  window.__agentBack = () => {
    if (!$("sheet").classList.contains("in")) return false;
    $("sheetCancel").click();
    return true;
  };

  if (app) app.theme(root.dataset.theme || "light");
  start();

  // ---------- preview outside the root manager (no ksu object) ----------
  function demoExec(cmd) {
    const now = Date.now();
    const out = (o) => Promise.resolve({ errno: 0, stdout: typeof o === "string" ? o : JSON.stringify(o), stderr: "" });
    if (cmd.includes("status --json")) {
      return out({
        running: true, version: "预览", uptime_sec: 273600, name: "家里的手机", url: "http://selfrc-redmi-k70/",
        tailscale: { state: "Running", hostname: "selfrc-redmi-k70", ips: ["100.88.12.34"], user: "you@github", key_expiry: new Date(now + 168 * 86400000).toISOString(), expiry_disabled: false },
        settings: { tier: 240, screen_off: true, keep_awake: true, idle_stop_sec: 60, name: "" },
        video: { viewers: 1, tier: 240 }, battery: { level: 86, charging: true }, passcode_set: true,
        last_access: { time: new Date(now - 3600000).toISOString(), node: "my-laptop" }
      });
    }
    if (cmd.includes("log daemon")) return out(["2026/12/11 14:02:11 selfrcd 0.1.0 starting", "2026/12/11 14:02:13 tailscale: connected"]);
    if (cmd.includes("log --json")) {
      return out([
        { time: new Date(now - 7200000).toISOString(), kind: "login", node: "my-phone", ok: false, detail: "口令不对，还能再试 4 次" },
        { time: new Date(now - 7100000).toISOString(), kind: "open", node: "my-phone", ok: true },
        { time: new Date(now - 3600000).toISOString(), kind: "login", node: "my-laptop", ok: true }
      ]);
    }
    return out("");
  }
})();
