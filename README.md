# SelfRC

**在外面用手机或电脑，远程看到并操作放在家里的安卓手机和 Windows 电脑。**

SelfRC 是一个安卓 root 模块（也可以装成一个用 root 的 App），内置了 Tailscale 和 scrcpy。装好以后，只要外面的设备登录**同一个** Tailscale 账号，就能在浏览器或控制端 App 里看画面、点屏幕、打字。

- 不需要公网 IP、域名，也不需要自己的服务器；
- 家里的手机上不用装 Tailscale App，也不会出现 VPN 图标。

还有 **Windows 电脑版**：一个 `SelfRC.exe`，既能控制你的手机和别的电脑，也能让它们来控制这台电脑。

> 使用前请先阅读 [⚖️ 免责声明](#️-免责声明-disclaimer)：只控制你自己的设备，违规使用的后果自负。

<p>
  <img src="docs/images/app-list.jpg" width="260" alt="控制端 App 的设备列表">
  <img src="docs/images/console-phone.jpg" width="260" alt="在 iPhone 上控制家里的手机">
  <img src="docs/images/console-more.jpg" width="260" alt="画质和更多操作">
</p>

## 能做什么

- **看和操作**：实时画面，点按、滑动、多指、返回 / 主页 / 多任务、中英文输入、电源、音量、旋转、通知栏。
- **五档画质**：120p 到 720p，360p 以上 60 帧，随时切换。画面不动时几乎不耗流量。
- **熄屏控制**：远程操作时家里手机的屏幕保持黑屏，画面照样传过来。
- **装完不用重启**：在 root 工具里装好就启动，升级也是直接装新版。
- **开机自启、断线重连**：手机重启或断网恢复后自己上线，网页自己重连。
- **控制端 App**（安卓 / iPhone）：
  - App 里登录 Tailscale 后，自动列出你的所有手机和电脑；
  - 每台可以设备注、默认画质、连上时是否熄屏；
  - App 自带 Tailscale，不占用系统 VPN。
- **Windows 电脑版**（v0.2.0 起）：
  - 带窗口，一键装成系统服务，开机自启，关掉窗口也能被控制；
  - 用手机控制电脑：两种鼠标方式（直接点 / 虚拟鼠标），画面外的空白处当触控板，两指放大，键盘上方一排电脑按键；
  - 画质 360p 到原画，每秒最多 60 帧。
  - 说明见 [docs/Windows电脑版.md](docs/Windows电脑版.md)。
- **浏览器也能用**：电脑或手机装好 Tailscale，直接打开 `http://selfrc-手机型号/`。
- **界面**：苹果风格，毛玻璃、连续圆角，有深色模式；适配刘海屏、折叠屏和 iPad。

## 怎么做到的

```
外面的设备 ──(Tailscale 加密隧道)──▶ 家里手机上的 selfrcd（Go，root 运行）
 浏览器 / 控制端 App                   ├─ 内嵌 Tailscale（tsnet，用户态网络）
                                       ├─ 网页服务 + WebSocket
                                       └─ scrcpy-server：H.264 硬件编码 + 注入触摸和按键
```

- **视频**：手机硬件编码一次，打包成 fMP4，经 WebSocket 送到浏览器，用 MediaSource 或 WebCodecs 播放。全程不转码。
- **流控**：按确认帧做流控，网络一慢就少发几帧，再从关键帧接上，画面不会越拖越久。

细节见 [docs/开发说明.md](docs/开发说明.md)。

## 需要什么

| | 要求 |
|---|---|
| 家里的手机 | 安卓 8.0 以上，arm64，已 root：Magisk、Kitsune Mask、KernelSU、APatch 都可以 |
| Tailscale 账号 | 免费的个人版就够 |
| 控制端 App | 安卓 8.0 以上（arm64）；iPhone / iPad 要 iOS 16.4 以上 |
| Windows 电脑版 | Windows 10 / 11，64 位（x64），系统自带的 WebView2 |
| 浏览器 | 新版 Chrome、Edge、Safari；外面那台设备要装 Tailscale 并登录同一个账号 |

## 快速开始

1. 在 [Releases](../../releases) 下载被控端，二选一：
   - 模块 `SelfRC-v*.zip`：在 root 工具里“从本地安装模块”，装完马上启动，不用重启手机；
   - App「小豆爱控」`SelfRC-Agent-v*.apk`：像普通 App 一样安装，给它 root 权限后打开，它会自己装好并启动服务，不用刷模块。
2. 登录你的 Tailscale 账号：装模块时会顺手打开登录页；以后也可以在模块页面（KernelSU / APatch）、「操作」按钮（Magisk）或「小豆爱控」App 里登录。设备多、或者账号登录麻烦，也可以用 Tailscale 的认证密钥登录（见使用说明）。
3. 到 Tailscale 管理后台，给这台手机关掉 **Key expiry**，免得半年后掉线。
4. 外面的手机装控制端 App，登录同一个 Tailscale 账号，点设备。
5. 第一次打开时设一个访问口令（至少 6 位），之后就能控制了。

完整步骤和常见问题见 [使用说明.md](使用说明.md)。

### Windows 电脑

下载 `SelfRC-Windows-v*.zip`，解压后双击 `SelfRC.exe`，点「安装」，再登录同一个 Tailscale 账号。详见 [docs/Windows电脑版.md](docs/Windows电脑版.md)。

### 控制端 App 的安装

- **安卓**：下载 `SelfRC-Controller-v*.apk` 直接安装。
  - 签名证书的 SHA-256 是：
    ```
    c152725236be04d2fca2838e31135a493b039bdbd3d33e9187feebaed34f4637
    ```
  - 可以用 `apksigner verify --print-certs` 核对。以后的版本都用同一个证书签名，可以直接覆盖安装。
- **iPhone / iPad**：`SelfRC-Controller-iOS-v*.ipa` **没有签名**，用你自己的签名工具（Sideloadly、AltStore、爱思助手等）签好再装。

## 外面网络慢？自己搭中继

家里手机用流量时，经常打不通直连，Tailscale 会绕到国外的中转服务器，往返 400–1000 ms。

在离你近的云服务器上搭一个 Tailscale Peer Relay，可以降到几十毫秒，手机和 App 都不用改设置。步骤见 [docs/中继搭建.md](docs/中继搭建.md)。

## 安全

- **只认你自己**：每个连接都会向 Tailscale 确认对方是谁。只有和这台手机登录**同一个 Tailscale 账号**的设备才能打开页面；别人分享过来的设备、带标签的设备一律拒绝。
- **第二道锁**：访问口令。
  - 用 argon2id 存在手机上；
  - 输错多次会逐步加长锁定时间；
  - 登录状态和设备绑定，30 天有效。
- **不对外开端口**：服务只监听在 Tailscale 内部，局域网和公网都看不到。
- **访问记录**：每次登录（包括失败的）和控制都会记下来。

**请注意**：
- 能登录你 Tailscale 账号、又知道访问口令的人，可以**完全控制**这台手机。请保管好账号（建议开两步验证）和口令。
- 想更严格，可以在 Tailscale 后台开启 Tailnet Lock。

发现安全问题请先私下报告（仓库的 Security → Report a vulnerability），不要直接公开。

## 自己编译

需要 Go 1.27 和 Python 3：

```sh
python -I tools/build.py      # 跑测试，打出 dist/SelfRC-v<版本>.zip
```

Windows 电脑版（在 Windows 上编）：

```sh
go build -trimpath -ldflags "-s -w -H windowsgui -X main.Version=0.2.0" -o SelfRC.exe ./cmd/selfrc-win
```

控制端 APK、IPA 的编译环境和测试方法见 [docs/开发说明.md](docs/开发说明.md)。

## ⚖️ 免责声明 (Disclaimer)

1. **仅限个人合法用途**：本项目仅供学习远程控制、音视频传输和网络技术，以及控制**你自己的**设备，或者得到设备主人明确同意的设备。
2. **严禁违法与侵犯隐私**：严禁用于未经允许控制、监视他人的手机或电脑，偷看、收集他人的聊天记录、照片、账号密码等个人信息，或任何违反《网络安全法》《个人信息保护法》及刑法中关于计算机信息系统规定的用途。因不当使用产生的任何纠纷和法律责任，均由使用者本人全权承担，开发者概不负责。
3. **不提供任何担保**：本项目免费开源，按“原样”提供，不保证没有缺陷、一直可用或适合某个用途。因使用或无法使用本项目造成的设备损坏、数据丢失、账号被封、流量费等任何损失，开发者不承担责任（见 GPL-3.0 第 15、16 条）。
4. **root 与系统改动风险**：手机被控端需要 root，root 可能导致失去保修、无法开机、数据丢失，或者银行、支付类 App 无法使用。Windows 电脑版会安装一个以最高权限运行的系统服务，并添加防火墙规则、修改一项系统策略。使用前请备份重要数据，风险自行判断。
5. **账号与隐私安全**：能登录你的 Tailscale 账号、又知道访问口令的人，可以完全控制你的设备，请妥善保管。本项目没有统计、广告或任何上报功能，开发者收不到你的数据；设备之间的连接经过 Tailscale 公司的服务器，受 Tailscale 的服务条款约束。
6. **商标与调整**：文中涉及的 Tailscale、scrcpy、Apple、Google、Microsoft 等商标和名称归各自所有者所有，本项目与它们没有任何关系。如相关方认为存在不当内容，请提交 Issue 联系开发者调整。

完整条款见 [免责声明.md](免责声明.md)。本声明不是额外的许可条件，软件的使用、修改和再发布以 [GPL-3.0](LICENSE) 为准。

## 致谢

- [scrcpy](https://github.com/Genymobile/scrcpy)（Apache-2.0）：屏幕采集、编码和输入注入用的是原版 scrcpy-server。
- [Tailscale](https://github.com/tailscale/tailscale)（BSD-3-Clause）：内嵌的网络层。
- 其余依赖和它们的许可证见 [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt)。

## 许可证

Copyright (C) 2026 SelfRC 的作者们

SelfRC 以 [GNU 通用公共许可证第 3 版（GPL-3.0）](LICENSE) 开源。简单说：
- 可以自由使用、修改、再发布，包括商用；
- 但再发布时（不管改没改），必须同样以 GPL-3.0 公开完整源码，并保留原来的版权和许可声明。

内置的 scrcpy-server（Apache-2.0）和其他依赖保留各自原来的许可证，见 [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt)。
