# SelfRC 控制端 · iOS（IPA）

用 iPhone / iPad 控制家里的手机。和安卓 APK 是同一套东西：
- 内置 Tailscale（不开 VPN，不需要 Network Extension）。
- 登录和家里手机**同一个** Tailscale 账号，设备列表会自动出现，点一台就能看画面、操作。

## 现在的状态（2026-12-12）

- 最新 0.1.7（build 8，2026-12-14）：设备列表每行右边的 ⓘ 打开这台手机的设置（备注、连上时熄屏 / 显示点击位置、默认画质、模块版本），存在 Go 核心的 `prefs.json`；「关于」里显示 App 版本。壳只多了 `prefs` 和 `app` 两个桥接方法。要配被控端 v0.1.13 才有模块版本和“进去就用这个画质”（旧模块照样能连，只是这几项不生效）。
- 0.1.6（build 7）：和 0.1.5 一样用 Xcode 27.2 编，登录页 / 设备列表让开 iPhone Duo 右边 84pt 的摄像头 + 状态栏列（`ui.css` 用 `env(safe-area-inset-left/right)`）。2026-12-12 云端审核 run 48936848801 通过（IPA run 48936836166）。
- 0.1.5（build 6）：**用 Xcode 27.2（iOS 27.2 SDK）编译**，最低支持 iOS 16.4。2026-12-12 云端审核（run 48927970021）全部通过：iPhone Duo 合上时 App 窗口 466×678 = 整块外屏；iOS 16.4 的 iPhone SE 第三代走 WebCodecs 出画面；iOS 18.6、iPad mini 正常。打开后的内屏模拟器没法切过去，只在 Chrome 里按尺寸查过。
- **iPhone Duo（苹果第一款折叠屏，2026 年 10 月上市）的适配要点**（2026-12-12 查的资料）：
  - 屏幕：合上 466×678，打开竖拿 669×951、横拿 951×669（App 全屏时的点数）；Safari 里分别约 382×580、669×825、951×543；分屏时每个窗口约 385 宽。
  - **只有用 iOS 27.1 SDK 以上编出来的 App 才能用满屏幕**，旧 SDK 编的会被缩进一个兼容窗口（合上时 375×667，打开时两边黑边）。0.1.4 以前都是 GitHub `macos-15`（Xcode 16，iOS 18 SDK）编的，所以在 Duo 上看到的是 375×667 和右边一条黑。
  - 锁定方向也会让系统进兼容模式：`Info.plist` 要保留竖屏 + 两个横屏。
  - 来源是第三方（模拟器项目、其它 App 的 issue、WebKit 博客），苹果官网没写明这条规则。
- 0.1.4（build 5）：iOS 18 SDK 编译，在 iOS 18.6 模拟器（iPhone 16 Pro、iPad mini）上过了审核。
- 真机（iPhone Duo，iOS 27.2）：登录、设备列表、口令、看画面、切画质都用过了。遇到过的问题和修法：
  - 看不到画质按钮 → 被控端 v0.1.6 / v0.1.8（按钮看不清；`html.sq` 下弹层内容被毛玻璃层盖住，只在真机上出现）。
  - 进设备黑屏 → 被控端 v0.1.8（重启后头几秒 403）+ App 0.1.3（转圈、重试、返回按钮）。
  - App 窗口只有 375×667、右边黑一条 → 0.1.4 改用 `LaunchScreen.storyboard`（没解决）；真正原因是 SDK 太旧，0.1.5 改用 Xcode 27 编。看手机日志 `viewer env:` 里 `win` 是否等于真实屏幕（合上 466×678）。
- 控制页 UA 里有 `SelfRCApp/1 (机型代号 phone|pad 宽x高@倍数 native 像素)`，console.js 把它写进手机日志。UA 里的 iOS 版本不可信（Safari 26 起固定写 18_7 / 18_6）。
- 编译产物是**未签名**的，要自己用证书签名后安装（Sideloadly、AltStore、爱思助手等都可以）。

## 怎么出 IPA

| 有没有 Mac | 命令 | 输出 |
|---|---|---|
| 没有（现在就是这种情况） | `sh tools/ios_cloud_build.sh` | `dist/SelfRC-Controller-iOS-v<版本>.ipa` |
| 有 | `sh controller/ios/build.sh`（要先装 **Xcode 27.1+**、Go、`brew install xcodegen`；SDK 低于 iOS 27.1 会直接报错，`SELFRC_ALLOW_OLD_SDK=1` 可以强行编，但不能发给用户） | 同上 |

云端编译（`tools/ios_cloud_build.sh [ipa|check|both]`，默认 `ipa`）：
- 直接在本项目自己的 GitHub 仓库里跑（仓库取自 `git remote get-url origin`，也可以设 `SELFRC_GH_REPO=账号/仓库名`）。公开仓库用 GitHub 的 Mac 机器不收费。
- 云端编的是 **GitHub 上**的代码：先提交并推送。有没提交的改动、或者本地提交还没推上去，脚本会直接报错停下。
- 不用脚本也行：在 GitHub 网页的 Actions 里选「iOS IPA」或「iOS check」→ Run workflow，跑完在页面底部下载产物。
- `ipa`：触发 `.github/workflows/ios.yml`（GitHub 的 `xcode-27` 机器，`select_xcode.sh` 选 27.1 以上），大约 5–15 分钟后把 IPA 下载回 `dist/`。`xcode-27` 还是预览版镜像，有时要排队。
- `check`：触发 `.github/workflows/ioscheck.yml`（两个任务跑 `check.sh`，见下一节），结果下载到 `dist/ioscheck-ci-<编号>/ioscheck-duo/` 和 `.../ioscheck-old/`。
- `both`：两个一起跑。
- `tools/ioscheck/fixture.json` 是手机画面的录像，在公开仓库里谁都能看到。换样本前先用 `node tools/webkit/harness_chrome.mjs <目录> --frames` 逐帧看一遍有没有个人信息。
- 要准备：
  - GitHub CLI：`gh` 在 PATH 里，或者放在 `%USERPROFILE%\.selfrc\gh\bin\gh.exe`；要登录，权限 repo + workflow。
  - 代理：需要时设 `HTTPS_PROXY`，或者写在 `~/.selfrc/proxy` 里（一行，比如 `http://127.0.0.1:7890`）。
- 如果 GitHub 登录失效，运行 `gh auth login --web --scopes workflow`，在浏览器里输验证码批准。
- 改版本号：改 `project.yml` 里的 `MARKETING_VERSION` 和 `CURRENT_PROJECT_VERSION`。

## 审核：发版之前必须跑

只“能编译”不算审核（第一版就是这样漏掉了“看不到画质按钮”）。`check.sh` 在 iOS 模拟器里做用户会做的事：
1. 编一个模拟器版 App（Debug，ad-hoc 签名）。
2. 起 `tools/ioscheck/server.py`：给出真正的 `console.html`，但在 `console.js` 前插入 `harness.js`。它把 WebSocket 换成录好的真实视频流（240p 起步，切 480p、720p 时换成对应的那一段，分辨率真的会变），并每 500 ms 把播放器状态报回来。
3. 先在 Safari 里打开，再用 `SELFRC_TEST_URL` 在 App 自己的 WKWebView 里打开（只有模拟器版认这个变量）。脚本像用户一样点：右下角按钮 → “画质” → 480p → 720p → 关面板。
4. 每一步截图，`summary.py` 写出 `summary.txt`：最后一行 `RESULT: OK` 才算过；否则列出问题（没画面、没切到 720×1600、“正在打开画面”一直不消失、暂停了、手机布局里按钮不见了、画面或页面超出屏幕底部）。

两套机型（`PROFILE`，云端两个任务各跑一套）：
- `duo`（`xcode-27` 机器）：iPhone Duo 模拟器（iOS 27.2）上跑 Safari、App、App + `sq=force`、App + `player=wc`；再加 iPad mini。`simctl` 没法把 Duo 打开 / 合上，所以另一块屏幕的尺寸在本机 Chrome 里查：`RUN=duo-open VP=669x951 node tools/webkit/harness_chrome.mjs <目录>`（配合 `tools/ioscheck/server.py`），App 自己的登录页、设备列表用 `node tools/webkit/ui_shots.mjs <目录> 466x678 669x951 951x669`。安全区也能假装：`SA=0,84,34,0`（harness_chrome）/ `466x678@0,84,34,0`（ui_shots），这是 Duo 合上时 App 里的值。
- `old`（`macos-15` 机器）：先下载 iOS 16.4 模拟器（不行就 17.0），在 iPhone SE 第三代（和 iPhone 8 一样的 375×667、带 Home 键）上跑 App、Safari、App + `sq=force`，这几个版本没有 MediaSource，走 WebCodecs 播放器；再加 App + `wcdraw=bitmap`（另一种画法，对照用）和 `probe.html`（14 种解码方式，只报告不判对错）；再在 iOS 18 的 iPhone 上跑一次 App。下载完本机还会跑 `tools/ioscheck/shots.py`，看截图里屏幕中间是不是黑的（页面里读像素看不出 iOS 16.4 那种黑屏）。

`devices.txt` 记着每套实际用了哪台模拟器、哪个 Xcode、App 是用哪个 SDK 编的。

另外两套机型上都用 `SELFRC_UI_DEMO=list|sheet`（也只有模拟器版认）在 App 里打开设备列表和某台手机的设置弹层（页面自带的演示数据，不连网），截成 `ui-duo-list.png`、`ui-duo-sheet.png`、`ui-old-*.png`。这几张没有自动判断，要自己打开看。

模拟器的局限：没有触摸以外的真实手势、不走 Tailscale、不测 Go 核心和登录。这些还是要靠真机。

## 文件

| 文件 | 作用 |
|---|---|
| `SelfRC/AppDelegate.swift` | 入口。用 Scene 生命周期：新的 iOS SDK 不支持没有 Scene 的 App |
| `SelfRC/ShellViewController.swift` | 两个 WKWebView，桥接，控制页的进入和退出，前后台切换 |
| `SelfRC/CoreHost.swift` | 包一层 Go 核心（`import SelfrcCore`）。所有调用都在后台队列；用 NWPathMonitor 把当前网卡告诉 Tailscale |
| `SelfRC/Info.plist` | 允许访问 127.0.0.1（`NSAllowsLocalNetworking`）、本地网络权限说明、Scene 配置、启动屏（`UILaunchStoryboardName`） |
| `SelfRC/Assets.xcassets` | 图标由 `python -I tools/make_ios_icon.py` 生成，和安卓图标、网页 Logo 是同一个图形；`LaunchBg` 是启动底色 |
| `project.yml` | XcodeGen 工程描述。`SelfRC.xcodeproj` 由它生成，不要手改，也不要提交 |
| `build.sh` | Mac 上一键编译：gomobile 生成 xcframework → 打包页面 → xcodegen → xcodebuild → 打成 IPA |
| `../../.github/workflows/ios.yml` | 云端编译用的 workflow |
| `check.sh` | 模拟器审核（上一节），`PROFILE=duo` / `old` |
| `select_xcode.sh` | 选机器上最新的 Xcode，低于 27.1 就报错停下（iPhone Duo 全屏要 iOS 27.1 SDK） |
| `SelfRC/LaunchScreen.storyboard` | 启动屏（只有底色）。光有它不够：SDK 旧了 iPhone Duo 照样缩成 375×667（见上面“现在的状态”） |
| `../../.github/workflows/ioscheck.yml` | 云端审核用的 workflow |

## 和安卓版的对应关系

| | 安卓 `controller/android` | iOS `controller/ios` |
|---|---|---|
| Go 核心 | `selfrc-core.aar` | `SelfrcCore.xcframework`（静态库），函数名是 `CoreStart`、`CoreState` 等 |
| 网卡列表 | Java 提供（安卓不给 App 用 netlink） | 不需要，Go 自己能读 |
| 网络切换 | `ConnectivityManager` 回调 → `Core.networkChanged` | `NWPathMonitor` → `CoreNetworkChanged`（会跳过 VPN 的 utun） |
| 页面桥接 | `@JavascriptInterface` | `WKScriptMessageHandler`，在页面加载前注入 `window.SelfRC`，只接收 App 内置页面主框架发来的消息 |
| Tailscale 登录 | 跳系统浏览器 | App 内 Safari 页面，登录成功后自动关闭 |
| 离开控制页 | 系统返回键，或者网页左上角的返回按钮 | 只能用网页左上角的返回按钮（需要被控端 v0.1.5+）。原理见下 |
| 屏幕常亮、隐藏状态栏 | `FLAG_KEEP_SCREEN_ON`，沉浸模式 | `isIdleTimerDisabled`，隐藏状态栏和 Home 条，屏幕边缘的系统手势延后响应 |
| 回到前台 | 网页自己重连 | 重新绑定 Tailscale 的 socket；如果在后台超过 2 秒，就重开本地代理并重新加载控制页。iOS 挂起 App 时可能回收它的监听端口 |

**返回按钮的原理**：
- App 的控制页 WebView 会在 UA 里加 `SelfRCApp/1`。
- 被控端的 `console.js` 和 `login.js` 看到这个标记，就显示左上角的 `‹` 按钮，按钮指向 `/__selfrc_leave`。
- 两个 App 壳都会拦下这个地址，回到设备列表。
- 控制页本身没有任何原生接口，安全边界和安卓一样。

## 已知限制

- 最低 iOS 16.4（iPhone 8 / X 以后的机型都能升到 16.7）。iOS 17.1 以上用 `ManagedMediaSource` 播放；16.4–17.0 没有它，`console.js` 改用 WebCodecs 自己解码、画到 canvas 上（`?player=wc` 可以强制走这条路测试）。iOS 16.4 画进 canvas 后不刷新屏幕，每帧后面补一层透明 `fillRect`（`?wcdraw=`，见 `docs/开发说明.md` 第 6 节）。只能装 iOS 15 的老机型（iPhone 6s / 7 / SE 第一代）不支持：Xcode 27 最低只能编 iOS 15，而 iOS 15 的浏览器两种播放方式都没有。
- 第一次打开会弹“本地网络”权限，要点“允许”。同一个 Wi‑Fi 下，Tailscale 会尝试和家里手机直连。
- App 在后台待久了，iOS 会断开连接。回到前台后控制页会重新加载，大约需要 1–2 秒。
- 设备名在 tailnet 里显示为 `rc-iphone` 或 `rc-ipad`：iOS 16 以后，App 拿不到用户自己起的设备名。

## 真机验收

1. 第一次打开 → 点“登录” → 在 App 内 Safari 页面里用同一个 Tailscale 账号登录 → 页面自动关闭 → 10 秒内看到家里手机的型号和“在线”。
2. 点设备 → 口令页左上角有 `‹` → 输入口令 → 3 秒内出画面，触摸、返回、主页、输入文字都能用。
3. 点 `‹` 回到列表；切到别的 App 再回来，画面能自动恢复。
4. 在被控端手机上运行 `selfrcd status`，或者看 `access.log`，来源应该是 `rc-iphone`。
