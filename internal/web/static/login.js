(function () {
  "use strict";
  var $ = function (id) { return document.getElementById(id); };
  var setupMode = false;

  // Inside the SelfRC controller app: a way back to the device list (iPhone
  // has no back key). The app catches the /__selfrc_leave navigation itself.
  if (/\bSelfRCApp\//.test(navigator.userAgent)) $("appBack").hidden = false;

  var toastTimer;
  function toast(text, kind) {
    var t = $("toast");
    t.className = "toast frost bar " + (kind || "");
    t.querySelector(".ic").innerHTML = kind === "bad"
      ? '<svg viewBox="0 0 24 24"><path d="M7 7l10 10M17 7 7 17"/></svg>'
      : '<svg viewBox="0 0 24 24"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>';
    t.querySelector(".tx").textContent = text;
    requestAnimationFrame(function () { t.classList.add("in"); });
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { t.classList.remove("in"); }, 2600);
  }

  function post(path, body) {
    return fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      body: JSON.stringify(body || {})
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        if (!r.ok) throw new Error(j.error || "出错了（" + r.status + "）");
        return j;
      });
    });
  }

  // Going on to "/" keeps the query: the controller app puts its per-phone
  // settings there (?tier=…&off=…&taps=…).
  fetch("/api/me", { credentials: "same-origin" }).then(function (r) { return r.json(); }).then(function (me) {
    if (me.authed) { location.replace("/" + location.search); return; }
    if (me.device) { $("dev").textContent = me.device; document.title = me.device + " · SelfRC"; }
    $("who").textContent = me.node ? "已确认是你的设备：" + me.node : "已确认是你的设备";
    if (me.kind === "desktop") {
      // A Windows computer: its own icon and words.
      $("logoUse").setAttribute("href", "#i-pc");
      $("hint").textContent = "口令只保存在这台电脑上，忘了可以在电脑上的 SelfRC 里重置。";
    }
    setupMode = !!me.setup;
    if (setupMode) {
      $("sub").textContent = "第一次使用，先设置一个访问口令";
      $("passLabel").textContent = "新口令（至少 6 位）";
      $("pass").autocomplete = "new-password";
      $("againField").hidden = false;
      $("hint").hidden = false;
      $("go").textContent = "设置并进入";
    }
    $("pass").focus();
  }).catch(function () { $("who").textContent = "连不上这台设备"; });

  $("form").addEventListener("submit", function (e) {
    e.preventDefault();
    var pass = $("pass").value;
    if (pass.length < 6) { toast("口令至少 6 位", "bad"); return; }
    if (setupMode && pass !== $("pass2").value) { toast("两次输入的不一样", "bad"); return; }
    var go = $("go");
    go.disabled = true;
    post(setupMode ? "/api/setup" : "/api/login", { pass: pass }).then(function () {
      location.replace("/" + location.search);
    }).catch(function (err) {
      toast(err.message, "bad");
      $("pass").select();
    }).then(function () { go.disabled = false; });
  });
})();
