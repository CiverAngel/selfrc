import SafariServices
import UIKit
import WebKit

/// The whole app is two web views, the same split as Android's MainActivity:
///  - ui: the bundled pages (controller/ui: login, device list). Only this one
///    gets the SelfRC bridge, and it may only show files from the bundle.
///  - console: the phone's own console through the Go core's loopback proxy.
///    It gets no bridge. Its "back to list" button navigates to
///    /__selfrc_leave, which is caught here.
final class ShellViewController: UIViewController {
    private var ui: WKWebView!
    private var console: WKWebView!
    private var inConsole = false
    private var consoleDNS = ""
    private var consoleURL: URL?
    private var consoleTries = 0 // failed loads in a row (retryConsole)
    private let loading = UIActivityIndicatorView(style: .large)
    private let loadingBack = UIButton(type: .system)
    private var uiReady = false
    private var pendingFail: String?
    private var backgroundSince: Date?
    private var loginPoll: Timer?
    private var theme = UserDefaults.standard.string(forKey: "theme") == "dark" ? "dark" : "light"
    private let core = CoreHost.shared
    private lazy var uiRoot = Bundle.main.resourceURL!.appendingPathComponent("ui", isDirectory: true)

    private var dark: Bool { theme == "dark" }
    private var pageBackground: UIColor {
        dark ? UIColor(red: 10 / 255, green: 10 / 255, blue: 16 / 255, alpha: 1)
            : UIColor(red: 236 / 255, green: 238 / 255, blue: 246 / 255, alpha: 1)
    }

    // MARK: lifecycle

    override func viewDidLoad() {
        super.viewDidLoad()
        overrideUserInterfaceStyle = dark ? .dark : .light
        view.backgroundColor = pageBackground
        ui = makeUI()
        console = makeConsole()
        for v in [ui!, console!] {
            v.translatesAutoresizingMaskIntoConstraints = false
            view.addSubview(v)
            NSLayoutConstraint.activate([
                v.leadingAnchor.constraint(equalTo: view.leadingAnchor),
                v.trailingAnchor.constraint(equalTo: view.trailingAnchor),
                v.topAnchor.constraint(equalTo: view.topAnchor),
                v.bottomAnchor.constraint(equalTo: view.bottomAnchor),
            ])
        }
        console.isHidden = true
        // Shown over the console until its page arrives (it used to be a bare
        // black view), with a way back: the page's own back button isn't there yet.
        loading.hidesWhenStopped = true
        var back = UIButton.Configuration.gray()
        back.title = "返回设备列表"
        back.cornerStyle = .capsule
        back.baseForegroundColor = .label
        loadingBack.configuration = back
        loadingBack.isHidden = true
        loadingBack.addAction(UIAction { [weak self] _ in self?.leaveConsole(nil) }, for: .touchUpInside)
        for v in [loading, loadingBack] as [UIView] {
            v.translatesAutoresizingMaskIntoConstraints = false
            view.addSubview(v)
        }
        NSLayoutConstraint.activate([
            loading.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            loading.centerYAnchor.constraint(equalTo: view.centerYAnchor),
            loadingBack.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            loadingBack.topAnchor.constraint(equalTo: loading.bottomAnchor, constant: 28),
        ])
        ui.loadFileURL(uiRoot.appendingPathComponent("index.html"), allowingReadAccessTo: uiRoot)

        let nc = NotificationCenter.default
        nc.addObserver(self, selector: #selector(didEnterBackground), name: UIScene.didEnterBackgroundNotification, object: nil)
        nc.addObserver(self, selector: #selector(willEnterForeground), name: UIScene.willEnterForegroundNotification, object: nil)

        #if targetEnvironment(simulator)
        // CI check (controller/ios/check.sh): open a replayed console straight
        // away, without Tailscale. Not compiled into device builds.
        if let test = ProcessInfo.processInfo.environment["SELFRC_TEST_URL"], test.hasPrefix("http://127.0.0.1:") {
            DispatchQueue.main.async { self.openConsole(test, dns: "test") }
            return
        }
        // CI check: the device list ("list") or a phone's settings sheet
        // ("sheet") on the page's own demo data, for screenshots.
        if let demo = ProcessInfo.processInfo.environment["SELFRC_UI_DEMO"], demo == "list" || demo == "sheet",
           var c = URLComponents(url: uiRoot.appendingPathComponent("index.html"), resolvingAgainstBaseURL: false) {
            c.queryItems = [URLQueryItem(name: "demo", value: "list"), URLQueryItem(name: "shot", value: demo)]
            if let u = c.url { ui.loadFileURL(u, allowingReadAccessTo: uiRoot) }
            return
        }
        #endif

        core.setDeviceName(UIDevice.current.name) // iOS 16+ says just "iPhone" / "iPad"
        core.watchNetwork()
        core.queue.async { [weak self] in
            do {
                try self?.core.start()
            } catch {
                let msg = error.localizedDescription
                DispatchQueue.main.async { self?.fail(msg) }
            }
        }
    }

    override var prefersStatusBarHidden: Bool { inConsole }
    override var preferredStatusBarStyle: UIStatusBarStyle { dark ? .lightContent : .darkContent }
    override var prefersHomeIndicatorAutoHidden: Bool { inConsole }
    // In the console, the first swipe from a screen edge goes to the phone's picture.
    override var preferredScreenEdgesDeferringSystemGestures: UIRectEdge { inConsole ? .all : [] }
    override var supportedInterfaceOrientations: UIInterfaceOrientationMask {
        UIDevice.current.userInterfaceIdiom == .pad ? .all : .allButUpsideDown
    }

    override func viewSafeAreaInsetsDidChange() {
        super.viewSafeAreaInsetsDidChange()
        pushInsets()
    }

    @objc private func didEnterBackground() {
        backgroundSince = Date()
    }

    @objc private func willEnterForeground() {
        let away = backgroundSince.map { Date().timeIntervalSince($0) } ?? 0
        backgroundSince = nil
        core.queue.async { [weak self] in self?.core.wake() }
        // A suspended app can lose its listening sockets: give the console a fresh proxy.
        if away > 2 { reopenConsole() }
    }

    // MARK: web views

    private static let bridgeJS = """
    window.SelfRC = Object.freeze({
      call: function (id, method, arg) { webkit.messageHandlers.selfrc.postMessage({ k: "call", id: String(id), method: String(method), arg: String(arg) }); },
      openUrl: function (url) { webkit.messageHandlers.selfrc.postMessage({ k: "openUrl", url: String(url) }); },
      theme: function (t) { webkit.messageHandlers.selfrc.postMessage({ k: "theme", theme: String(t) }); }
    });
    """

    /// theme.js on both pages reads localStorage "theme"; set it before it runs.
    private func themeScript() -> WKUserScript {
        WKUserScript(source: "try{localStorage.setItem('theme','\(theme)');document.documentElement.dataset.theme='\(theme)'}catch(e){}",
                     injectionTime: .atDocumentStart, forMainFrameOnly: true)
    }

    private func makeUI() -> WKWebView {
        let cfg = WKWebViewConfiguration()
        cfg.userContentController.add(WeakMessageHandler(self), name: "selfrc")
        cfg.userContentController.addUserScript(WKUserScript(source: Self.bridgeJS, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        cfg.userContentController.addUserScript(themeScript())
        let v = WKWebView(frame: .zero, configuration: cfg)
        v.navigationDelegate = self
        v.isOpaque = false
        v.backgroundColor = pageBackground
        v.scrollView.backgroundColor = pageBackground
        v.scrollView.contentInsetAdjustmentBehavior = .never // the page pads itself with --sat / --sab
        v.allowsLinkPreview = false
        #if DEBUG
        v.isInspectable = true
        #endif
        return v
    }

    private func makeConsole() -> WKWebView {
        let cfg = WKWebViewConfiguration()
        cfg.allowsInlineMediaPlayback = true
        cfg.mediaTypesRequiringUserActionForPlayback = []
        cfg.allowsAirPlayForMediaPlayback = false // ManagedMediaSource then needs no AirPlay fallback
        cfg.allowsPictureInPictureMediaPlayback = false
        cfg.applicationNameForUserAgent = "Mobile/15E148 SelfRCApp/1 (\(Self.deviceTag()))" // the console shows its back button
        cfg.userContentController.addUserScript(themeScript())
        let v = WKWebView(frame: .zero, configuration: cfg)
        v.navigationDelegate = self
        v.isOpaque = false
        v.backgroundColor = pageBackground // the page's own colour while it loads, not black
        v.scrollView.backgroundColor = pageBackground
        v.scrollView.isScrollEnabled = false
        v.scrollView.bounces = false
        v.scrollView.contentInsetAdjustmentBehavior = .never
        v.allowsLinkPreview = false
        v.allowsBackForwardNavigationGestures = false
        #if DEBUG
        v.isInspectable = true
        #endif
        return v
    }

    private func resetUserScripts() {
        let u = ui.configuration.userContentController
        u.removeAllUserScripts()
        u.addUserScript(WKUserScript(source: Self.bridgeJS, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        u.addUserScript(themeScript())
        let c = console.configuration.userContentController
        c.removeAllUserScripts()
        c.addUserScript(themeScript())
    }

    // MARK: bridge calls (ui only)

    private func handleCall(id: String, method: String, arg: String) {
        core.queue.async { [weak self] in
            guard let self else { return }
            var ok = true
            var out = ""
            do {
                switch method {
                case "state":
                    out = self.core.state()
                case "devices":
                    out = try self.core.devices()
                case "open":
                    let url = try self.core.open(arg)
                    DispatchQueue.main.async { self.openConsole(url, dns: arg) }
                case "logout":
                    try self.core.logout()
                case "restart":
                    try self.core.start()
                case "prefs": // one phone's note and connect settings
                    try self.core.savePrefs(arg)
                case "app":
                    out = appInfo()
                default:
                    ok = false
                    out = "unknown call \(method)"
                }
            } catch {
                ok = false
                out = error.localizedDescription
            }
            DispatchQueue.main.async {
                self.js("__selfrc.done(\(jsString(id)),\(ok),\(jsString(out)))")
            }
        }
    }

    /// {"version":"0.1.7","build":"8"} for the list page.
    private func appInfo() -> String {
        let info = Bundle.main.infoDictionary ?? [:]
        let o = ["version": info["CFBundleShortVersionString"] as? String ?? "",
                 "build": info["CFBundleVersion"] as? String ?? ""]
        guard let b = try? JSONSerialization.data(withJSONObject: o) else { return "{}" }
        return String(decoding: b, as: UTF8.self)
    }

    /// The Tailscale login page, in an in-app Safari sheet that closes itself
    /// once the login lands.
    private func openLogin(_ s: String) {
        guard let u = URL(string: s), u.scheme == "https", let host = u.host,
              host == "tailscale.com" || host.hasSuffix(".tailscale.com") else { return }
        guard presentedViewController == nil else { return }
        let safari = SFSafariViewController(url: u)
        safari.dismissButtonStyle = .close
        safari.preferredControlTintColor = dark ? .white : .black
        present(safari, animated: true)
        loginPoll?.invalidate()
        loginPoll = Timer.scheduledTimer(withTimeInterval: 1.5, repeats: true) { [weak self, weak safari] t in
            guard let self, let safari, safari.presentingViewController != nil else { t.invalidate(); return }
            self.core.queue.async {
                let st = (try? JSONSerialization.jsonObject(with: Data(self.core.state().utf8))) as? [String: Any]
                guard st?["state"] as? String == "Running" else { return }
                DispatchQueue.main.async {
                    t.invalidate()
                    safari.dismiss(animated: true)
                }
            }
        }
    }

    private func setTheme(_ t: String) {
        theme = t == "dark" ? "dark" : "light"
        UserDefaults.standard.set(theme, forKey: "theme")
        overrideUserInterfaceStyle = dark ? .dark : .light
        view.backgroundColor = pageBackground
        ui.backgroundColor = pageBackground
        ui.scrollView.backgroundColor = pageBackground
        console.backgroundColor = pageBackground
        console.scrollView.backgroundColor = pageBackground
        resetUserScripts()
        updateChrome()
    }

    // MARK: console

    private func openConsole(_ url: String, dns: String) {
        guard let u = URL(string: url) else { return }
        inConsole = true
        consoleDNS = dns
        consoleURL = u
        consoleTries = 0
        console.load(URLRequest(url: u))
        console.isHidden = false
        ui.isHidden = true
        setLoading(true)
        js("__selfrc.pause(true)")
        UIApplication.shared.isIdleTimerDisabled = true // keep the screen on while controlling
        updateChrome()
    }

    private func leaveConsole(_ why: String?) {
        guard inConsole else { return }
        inConsole = false
        consoleDNS = ""
        consoleURL = nil
        setLoading(false)
        console.stopLoading()
        console.load(URLRequest(url: URL(string: "about:blank")!))
        console.isHidden = true
        ui.isHidden = false
        UIApplication.shared.isIdleTimerDisabled = false
        updateChrome()
        js("__selfrc.pause(false)")
        if let why { js("__selfrc.toast(\(jsString(why)),'bad')") }
    }

    private func reopenConsole() {
        guard inConsole, !consoleDNS.isEmpty else { return }
        let dns = consoleDNS
        core.queue.async { [weak self] in
            guard let self else { return }
            self.core.closeProxies()
            do {
                let url = try self.core.open(dns)
                DispatchQueue.main.async {
                    if self.inConsole, self.consoleDNS == dns, let u = URL(string: url) {
                        self.consoleURL = u
                        self.setLoading(true)
                        self.console.load(URLRequest(url: u))
                    }
                }
            } catch {
                let msg = error.localizedDescription
                DispatchQueue.main.async { self.leaveConsole("连不上这台手机：" + msg) }
            }
        }
    }

    /// The phone's service may be restarting (it is back in about 10 seconds:
    /// a page asked for meanwhile came back as an error and the app showed a
    /// bare black view, 2026-12-11), or the network may be switching. Try a
    /// few more times, 1 + 2 + 3 + 4 s apart, before going back to the list.
    private func retryConsole(_ why: String, fresh: Bool) {
        guard inConsole else { return }
        consoleTries += 1
        guard consoleTries <= 4 else { leaveConsole(why); return }
        setLoading(true)
        let dns = consoleDNS
        DispatchQueue.main.asyncAfter(deadline: .now() + Double(consoleTries)) { [weak self] in
            guard let self, self.inConsole, self.consoleDNS == dns else { return }
            if fresh {
                self.reopenConsole() // the loopback proxy may be gone: get a new one
            } else if let u = self.consoleURL {
                self.console.load(URLRequest(url: u))
            }
        }
    }

    // MARK: helpers

    /// e.g. "iPhone11,2 phone 375x812@3 native 1125x2436". It rides in the
    /// console's user agent and console.js puts it in the phone's log
    /// ("viewer env"), so a screen that looks wrong can be identified
    /// without asking the user (2026-12-11: a window of 375x667; the OS version in the UA is frozen at 18_7).
    private static func deviceTag() -> String {
        var u = utsname()
        uname(&u)
        let machine = withUnsafeBytes(of: &u.machine) { raw in
            String(decoding: raw.prefix { $0 != 0 }, as: UTF8.self)
        }
        let s = UIScreen.main
        let idiom = UIDevice.current.userInterfaceIdiom == .pad ? "pad" : "phone"
        return "\(machine) \(idiom) \(Int(s.bounds.width))x\(Int(s.bounds.height))@\(Int(s.scale))"
            + " native \(Int(s.nativeBounds.width))x\(Int(s.nativeBounds.height))"
    }

    private func setLoading(_ on: Bool) {
        if on {
            view.bringSubviewToFront(loading)
            view.bringSubviewToFront(loadingBack)
            loading.startAnimating()
        } else {
            loading.stopAnimating()
        }
        loadingBack.isHidden = !on
    }

    private func updateChrome() {
        setNeedsStatusBarAppearanceUpdate()
        setNeedsUpdateOfHomeIndicatorAutoHidden()
        setNeedsUpdateOfScreenEdgesDeferringSystemGestures()
    }

    /// Web pixels are points on iOS, so the safe area goes over as is.
    private func pushInsets() {
        let i = view.safeAreaInsets
        js("window.__selfrc&&__selfrc.insets(\(Int(i.top.rounded())),\(Int(i.bottom.rounded())))")
    }

    private func fail(_ msg: String) {
        if uiReady { js("__selfrc.fail(\(jsString(msg)))") } else { pendingFail = msg }
    }

    private func js(_ code: String) {
        ui?.evaluateJavaScript(code, completionHandler: nil)
    }
}

// MARK: - WKScriptMessageHandler

extension ShellViewController: WKScriptMessageHandler {
    func userContentController(_ uc: WKUserContentController, didReceive message: WKScriptMessage) {
        // Only the bundled pages, main frame.
        guard message.webView === ui, message.frameInfo.isMainFrame,
              message.frameInfo.securityOrigin.protocol == "file",
              let body = message.body as? [String: Any], let kind = body["k"] as? String else { return }
        switch kind {
        case "call":
            handleCall(id: body["id"] as? String ?? "", method: body["method"] as? String ?? "", arg: body["arg"] as? String ?? "")
        case "openUrl":
            openLogin(body["url"] as? String ?? "")
        case "theme":
            setTheme(body["theme"] as? String ?? "light")
        default:
            break
        }
    }
}

// MARK: - WKNavigationDelegate

extension ShellViewController: WKNavigationDelegate {
    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard let url = action.request.url else { return decisionHandler(.cancel) }
        if url.absoluteString == "about:blank" { return decisionHandler(.allow) }
        if webView === ui {
            let inside = url.isFileURL && url.standardizedFileURL.path.hasPrefix(uiRoot.standardizedFileURL.path + "/")
            return decisionHandler(inside ? .allow : .cancel)
        }
        let local = url.scheme == "http" && url.host == "127.0.0.1"
        if local && url.path == "/__selfrc_leave" {
            decisionHandler(.cancel)
            leaveConsole(nil)
            return
        }
        decisionHandler(local ? .allow : .cancel)
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        if webView === console, inConsole, response.isForMainFrame,
           let http = response.response as? HTTPURLResponse, http.statusCode >= 400 {
            decisionHandler(.cancel)
            let code = http.statusCode
            retryConsole(code == 403 ? "家里的手机拒绝了连接（403）。它刚重启的话等几秒再点；一直这样就确认两边登录的是同一个 Tailscale 账号"
                         : code >= 500 ? "连不上这台手机，等它连上网再试"
                         : "打不开这台手机的控制页（HTTP \(code)）", fresh: false)
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        guard webView === console, inConsole else { return }
        setLoading(false) // the page is arriving; it shows its own "connecting" state
        consoleTries = 0
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        consoleFailed(webView, error)
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        consoleFailed(webView, error)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard webView === ui else { return }
        uiReady = true
        pushInsets()
        if inConsole { js("__selfrc.pause(true)") }
        if let msg = pendingFail {
            pendingFail = nil
            js("__selfrc.fail(\(jsString(msg)))")
        }
    }

    /// iOS killed the page's process (memory pressure): bring it back.
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        if webView === ui {
            uiReady = false
            ui.loadFileURL(uiRoot.appendingPathComponent("index.html"), allowingReadAccessTo: uiRoot)
        } else if inConsole {
            reopenConsole()
        }
    }

    private func consoleFailed(_ webView: WKWebView, _ error: Error) {
        guard webView === console, inConsole else { return }
        let e = error as NSError
        if e.domain == NSURLErrorDomain && e.code == NSURLErrorCancelled { return } // our own reload
        if e.domain == "WebKitErrorDomain" && e.code == 102 { return } // cancelled by a policy decision
        retryConsole("连不上这台手机：" + e.localizedDescription, fresh: true)
    }
}

/// WKUserContentController keeps its handlers alive; don't let it keep the controller alive.
private final class WeakMessageHandler: NSObject, WKScriptMessageHandler {
    weak var target: WKScriptMessageHandler?
    init(_ target: WKScriptMessageHandler) { self.target = target }
    func userContentController(_ uc: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(uc, didReceive: message)
    }
}

/// A JS string literal (JSON is valid JS).
private func jsString(_ s: String) -> String {
    let data = (try? JSONSerialization.data(withJSONObject: [s])) ?? Data("[\"\"]".utf8)
    return String(decoding: data.dropFirst().dropLast(), as: UTF8.self)
}
