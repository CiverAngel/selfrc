"""Build internal/web/static/app.css from design/tokens.css + design/mockup.html.

The mockup is the approved look; this strips the preview-only parts (view
switcher, fake phone screen) so the product pages share exactly its styles.
Run from the repo root: python -I tools/make_app_css.py
"""
import re
import sys

tokens = open("design/tokens.css", encoding="utf-8").read()
html = open("design/mockup.html", encoding="utf-8").read()
css = html[html.index("<style>") + len("<style>"):html.index("</style>")]
css = css.replace("\r\n", "\n")


def cut(old, new=""):
    global css
    if old not in css:
        sys.exit("pattern not found: " + old[:70])
    css = css.replace(old, new)


cut('  html[data-view="console"] .amb-mesh { display: none; }\n')
cut("  .amb-video .fake { inset: -14%; filter: blur(64px) saturate(1.5); }\n",
    "  .amb-video canvas { position: absolute; left: -14%; top: -14%; width: 128%; height: 128%; filter: blur(64px) saturate(1.5); }\n")
cut("  .fake .app i, .fake .dock i { --r: 28%; }\n")
cut(", .screen, .fake .app i, .fake .dock i { border-radius: var(--r); }", ", .screen { border-radius: var(--r); }")
cut(", .screen, .fake .app i, .fake .dock i { corner-shape: squircle;", ", .screen { corner-shape: squircle;")
# preview switcher
css = re.sub(r"\n  /\* 预览切换条（不属于产品） \*/\n(  [^\n]*\n){2}", "\n", css)
cut(" padding: 0 6px; padding-right: 230px; }", " padding: 0 6px; }")
cut(" border-radius: 999px; margin-right: 290px; }", " border-radius: 999px; }")
# fake phone screen
css = re.sub(r"\n  /\* 假的手机画面[^\n]*\n(  \.fake[^\n]*\n)+", "\n", css)
cut("    .a-top { padding-right: 6px; margin-top: 52px; }\n", "")
cut(" padding: 0 16px; margin-top: 52px; }", " padding: 0 16px; }")
cut("    .demo-bar { left: 12px; right: 12px; justify-content: space-between; }\n")
cut("width: min(100%, calc((100dvh - 214px) * 9 / 20));", "width: min(100%, calc((100dvh - 214px) * var(--ar, .45)));")

for bad in ("demo-bar", ".fake", "data-view", "margin-right: 290px"):
    if bad in css:
        sys.exit("left over: " + bad)

extra = """
  /* ========== 产品页面补充（样稿里没有的状态） ========== */
  .screen > :is(video, canvas) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: contain; background: #000; }
  .screen > [hidden] { display: none; }
  .screen:focus-visible { outline: 2px solid var(--ink); outline-offset: 3px; }
  .veil { position: absolute; inset: 0; display: grid; place-items: center; padding: 20px; pointer-events: none; }
  .veil span { display: inline-flex; align-items: center; gap: 8px; max-width: 100%; padding: 9px 16px; border-radius: 999px; font-size: 13px; font-weight: 600; color: #fff; background: rgba(30, 30, 36, .56); -webkit-backdrop-filter: blur(20px) saturate(160%); backdrop-filter: blur(20px) saturate(160%); text-align: center; }
  .veil.err span { background: rgba(197, 34, 26, .78); }
  .spin { width: 14px; height: 14px; border-radius: 50%; border: 2px solid rgba(255, 255, 255, .35); border-top-color: #fff; animation: spin .8s linear infinite; flex: none; }
  @keyframes spin { to { transform: rotate(360deg); } }
  .ml-auto { margin-left: auto; }
  .stack { display: grid; gap: 12px; }
  .stack-14 { display: grid; gap: 14px; }
  .group.inset { background: var(--fill); box-shadow: none; }
  .c-head .theme-btn { margin-left: 2px; }
  .app-back { margin: 0 -6px 0 -10px; color: var(--ink); } /* 控制端 App 里才显示的「返回设备列表」 */
  .l-back { position: fixed; z-index: 5; top: calc(env(safe-area-inset-top) + 10px); left: 12px; margin: 0; background: var(--frost-bar); box-shadow: var(--frost-shadow); -webkit-backdrop-filter: var(--frost-blur); backdrop-filter: var(--frost-blur); }
  .chip.dim { opacity: .6; }
  .key[disabled], .btn[disabled] { opacity: .45; pointer-events: none; }
  .center-note { text-align: center; font-size: 13px; color: var(--mute); }
  .sprite { position: absolute; width: 0; height: 0; overflow: hidden; }
  /* 左右安全区：iPhone Duo 合上时右边 84pt 是状态栏 + 摄像头一整列（隐藏状态栏也还在），打开时右边是状态栏角；
     横拿的 iPhone 是灵动岛那边。贴边的东西都要躲开（2026-12-12 模拟器截图：右上角标签压在 Duo 的摄像头下面） */
  .toast { top: calc(20px + env(safe-area-inset-top)); left: calc(50% + (env(safe-area-inset-left) - env(safe-area-inset-right)) / 2); max-width: min(calc(100vw - 32px - env(safe-area-inset-left) - env(safe-area-inset-right)), 420px); }
  .tabbar { left: calc(12px + env(safe-area-inset-left)); right: calc(12px + env(safe-area-inset-right)); }
  .sheet { left: calc(10px + env(safe-area-inset-left)); right: calc(10px + env(safe-area-inset-right)); }
  .l-back { left: calc(12px + env(safe-area-inset-left)); }
  /* 手机：底部常驻返回 / 主页 / 多任务三个键（用户 2026-12-11 要求，像安卓导航键）；
     右下角深色圆按钮和底栏同一行、不重叠，点它再出顶栏和底栏里的「画质」「更多」 */
  .ctl-btn, .ctl-tip { display: none; } /* 只在手机布局里出现，宽屏布局所有控件都摆在外面 */
  @media (max-width: 760px) {
    body:not(.ctl) .c-head, body:not(.ctl) .c-mtop, body:not(.ctl) #tierBtn, body:not(.ctl) #moreBtn { display: none; }
    .tabbar { right: calc(72px + env(safe-area-inset-right)); will-change: transform; } /* 右边留给圆按钮：14 边距 + 46 按钮 + 12 间隔 */
    body:not(.ctl) .con { padding: env(safe-area-inset-top) env(safe-area-inset-right) calc(86px + env(safe-area-inset-bottom)) env(safe-area-inset-left); }
    /* App 里隐藏了状态栏，顶栏要躲开灵动岛 / 刘海；Safari 里这个值是 0。左右同理（Duo 的摄像头列） */
    body.ctl .con { padding-top: env(safe-area-inset-top); padding-left: env(safe-area-inset-left); padding-right: env(safe-area-inset-right); }
    .c-mtop b { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; } /* 窄窗口里设备名不折成两行 */
    body:not(.ctl) .stage { padding: 8px; }
    body:not(.ctl) .screen { width: min(100%, calc((100dvh - 102px - env(safe-area-inset-top) - env(safe-area-inset-bottom)) * var(--ar, .45))); }
    /* 顶栏打开时画面的高 = 屏幕高 − 上安全区 − 顶栏 56 − 2 − 底部留白 92（底栏 10 + 66 + 16 间隔）− 下安全区 = 100dvh − 150px − 两个安全区。
       样稿里是 214：多扣了样稿顶上 52px 的预览切换条（正式页面没有），小屏 iPhone 上画面下面空出一大截（用户 2026-12-12 截图指出）。 */
    body.ctl .screen { width: min(100%, calc((100dvh - 150px - env(safe-area-inset-top) - env(safe-area-inset-bottom)) * var(--ar, .45))); }
    /* 压在手机画面上，画面可能是白的也可能是黑的：用 iOS 播放器那种深色玻璃 + 白图标，任何底色上都看得清。
       will-change 让它自成一层，iOS 上不会被视频层盖住。竖直方向和底栏中线对齐（10 + 66/2 − 46/2 = 20）。 */
    .ctl-btn { display: grid; place-items: center; position: fixed; right: calc(14px + env(safe-area-inset-right)); bottom: calc(20px + env(safe-area-inset-bottom)); z-index: 21; width: 46px; height: 46px; padding: 0; border: 0; border-radius: 50%;
      color: #fff; background: rgba(24, 24, 30, .56); -webkit-backdrop-filter: blur(18px) saturate(180%); backdrop-filter: blur(18px) saturate(180%);
      box-shadow: inset 0 0 0 .5px rgba(255, 255, 255, .32), 0 6px 18px -4px rgba(0, 0, 0, .5); will-change: transform; transition: transform .2s var(--ease, ease); }
    .ctl-btn:active { transform: scale(.92); }
    .ctl-btn .i { width: 22px; height: 22px; stroke-width: 2; }
    body.sheet-open .ctl-btn, body.sheet-open .ctl-tip { opacity: 0; pointer-events: none; }
    .ctl-tip { display: block; position: fixed; right: calc(10px + env(safe-area-inset-right)); bottom: calc(80px + env(safe-area-inset-bottom)); z-index: 21; max-width: 220px; padding: 8px 14px; border-radius: 999px; font-size: 13px; font-weight: 600;
      color: #fff; background: rgba(24, 24, 30, .72); -webkit-backdrop-filter: blur(18px); backdrop-filter: blur(18px); box-shadow: 0 6px 18px -6px rgba(0, 0, 0, .5);
      pointer-events: none; opacity: 0; transform: translateY(8px); transition: opacity .3s, transform .3s; will-change: transform; }
    .ctl-tip.in { opacity: 1; transform: none; }
    /* 按键竖排在右边（body.keys-right）：用户 2026-12-12 在 iPhone Duo 上说「下面这个你不能放到右边吗，这样画面更大」。
       console.js 的 pickSide() 两种摆法都算一遍，竖排的画面宽出 5% 以上才用（Duo 合上 / 打开、iPhone SE、Safari 里的 iPhone）；
       又细又长的 iPhone App 里两种差不多大，留在下面。
       右边一列：12 间隔 + 66 按键列 + 10 边距 = 88；按键列下面是圆按钮（同一条中线：10 + 66/2 − 46/2 = 20），中间隔 10。 */
    body.keys-right .con { padding-bottom: env(safe-area-inset-bottom); }
    body.keys-right .stage { padding-right: 88px; padding-bottom: 8px; }
    body.keys-right:not(.ctl) .screen { width: min(100%, calc((100dvh - 16px - env(safe-area-inset-top) - env(safe-area-inset-bottom)) * var(--ar, .45))); }
    body.keys-right.ctl .screen { width: min(100%, calc((100dvh - 66px - env(safe-area-inset-top) - env(safe-area-inset-bottom)) * var(--ar, .45))); } /* 顶栏 56 + 2 + 8 */
    body.keys-right .tabbar { left: auto; right: calc(10px + env(safe-area-inset-right)); bottom: calc(76px + env(safe-area-inset-bottom)); width: 66px; height: auto; max-width: none; margin: 0; flex-direction: column; }
    body.keys-right .tabbar button { flex: none; height: 58px; }
    body.keys-right .ctl-btn { right: calc(20px + env(safe-area-inset-right)); }
    body.keys-right .ctl-tip { right: calc(78px + env(safe-area-inset-right)); bottom: calc(26px + env(safe-area-inset-bottom)); } /* 在圆按钮左边 */
  }
  /* 宽屏控制台：右栏不比画面高，放不下时右栏自己滚，页面不动 */
  @media (min-width: 761px) {
    /* iPhone 横屏（App 里）：灵动岛在左边或右边，底下有横条 */
    .con { padding: max(14px, env(safe-area-inset-top)) max(16px, env(safe-area-inset-right)) max(6px, env(safe-area-inset-bottom)) max(16px, env(safe-area-inset-left)); }
    /* 画面区和右栏的高度 = 屏幕高 − 顶栏 60 − 间距 14 − 上下留白（让开刘海 / 横条）− 8 */
    .stage { height: calc(100dvh - 82px - max(14px, env(safe-area-inset-top)) - max(6px, env(safe-area-inset-bottom))); }
    .side { max-height: calc(100dvh - 82px - max(14px, env(safe-area-inset-top)) - max(6px, env(safe-area-inset-bottom))); overflow-y: auto; overscroll-behavior: contain; scrollbar-width: none; padding: 4px 16px 16px; margin: -4px -16px 0; }
    .side::-webkit-scrollbar { display: none; }
  }
  /* 矮屏（常见笔记本 768 高）：右栏收紧一点，正好放下 */
  @media (min-width: 761px) and (max-height: 820px) {
    .side { gap: 10px; }
    .key { height: 52px; }
    .srow { min-height: 40px; }
    .panel h3 { margin-bottom: 10px; }
  }
  /* 矮的宽屏：iPhone Duo 打开横着拿（Safari 951×543，App 951×669）、iPhone 横屏（约 850×400）。
     画面区不再保底 520 高（会撑出屏幕、画面底部被切掉），间距收紧一点 */
  @media (min-width: 761px) and (max-height: 700px) {
    .stage { min-height: 0; gap: 8px; padding-top: 0; }
  }

  /* ========== 连续圆角的退路（没有 corner-shape 的浏览器：旧安卓 WebView、iPhone Safari） ==========
     squircle.js 按 --r 算出苹果连续圆角的路径（--sq）和 1px 的环（--sq-ring），给 <html> 加 .sq。
     毛玻璃卡片：材质挪进 ::after 按 --sq 裁；外投影留在卡片本体（虚影，角形差别看不出）；
     高光边 ::before 改用 --sq-ring 裁。实心小块直接裁。输入框不裁（会裁掉聚焦光圈）。
     底部弹层 .sheet 和宽屏右栏的 .panel 不走这条路，只用普通圆角：弹层自己会滚动、面板在会滚动的右栏里，iPhone 真机上 z-index 为负的毛玻璃层
     会盖住里面没有单独成层的东西（标题、画质分段、输入框都看不见，只剩按键格和开关组），
     模拟器里却显示正常（2026-12-11 用户实机发现）。 */
  :root { --sq-drop: 0 12px 32px -16px rgba(40, 40, 90, .32); --sq-hi: rgba(255, 255, 255, .85); --sq-line: rgba(40, 40, 80, .07); }
  html[data-theme="dark"] { --sq-drop: 0 14px 34px -14px rgba(0, 0, 0, .72); --sq-hi: rgba(255, 255, 255, .10); --sq-line: rgba(255, 255, 255, .07); }
  html.sq :is(.hero, .group, .m-kpis, .guide, .note, .panel, .key, .sheet, .l-card, .who, .ri, .logo, .screen) { corner-shape: round; border-radius: var(--r); }
  html.sq .frost:is(.hero, .group, .m-kpis, .guide, .note, .l-card) {
    --sq-bg: var(--frost);
    background: none; -webkit-backdrop-filter: none; backdrop-filter: none; box-shadow: var(--sq-drop);
  }
  html.sq .frost.bar:is(.hero, .group, .m-kpis, .guide, .note, .l-card) { --sq-bg: var(--frost-bar); }
  html.sq .note.warn.frost { --sq-bg: linear-gradient(var(--warn-bg), var(--warn-bg)), var(--frost); }
  html.sq .frost:is(.hero, .group, .m-kpis, .guide, .note, .l-card)::after {
    content: ""; position: absolute; inset: 0; z-index: -2; pointer-events: none; clip-path: var(--sq);
    background: var(--sq-bg); -webkit-backdrop-filter: var(--frost-blur); backdrop-filter: var(--frost-blur);
    box-shadow: inset 0 1px 0 var(--sq-hi);
  }
  html.sq .frost:is(.hero, .group, .m-kpis, .guide, .note, .l-card)::before {
    padding: 0; -webkit-mask: none; mask: none; clip-path: var(--sq-ring);
    background: var(--rim), linear-gradient(var(--sq-line), var(--sq-line));
  }
  html.sq :is(.ri, .logo, .who, .key, .group.inset, .note:not(.frost)) { clip-path: var(--sq); }
  html.sq .screen { background: transparent; box-shadow: 0 34px 70px -26px rgba(0, 0, 0, .6), 0 8px 20px -10px rgba(0, 0, 0, .35); }
  html.sq .screen > :is(video, canvas, .veil) { clip-path: var(--sq); }
  html.sq .screen::after { content: ""; position: absolute; inset: 0; z-index: 3; pointer-events: none; clip-path: var(--sq-ring); background: rgba(255, 255, 255, .16); }
  @supports not ((backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px))) {
    html.sq .frost:is(.hero, .group, .m-kpis, .guide, .note, .l-card) { --sq-bg: var(--card); }
  }
  @media (prefers-reduced-transparency: reduce) {
    html.sq .frost:is(.hero, .group, .m-kpis, .guide, .note, .l-card)::after { background: var(--card); -webkit-backdrop-filter: none; backdrop-filter: none; }
  }
"""
out = "/* 由 tools/make_app_css.py 从 design/tokens.css + design/mockup.html 生成，不要手改 */\n\n" + tokens.replace("\r\n", "\n") + "\n" + css.rstrip() + "\n" + extra
open("internal/web/static/app.css", "w", encoding="utf-8", newline="\n").write(out)
print("app.css", len(out), "bytes")
