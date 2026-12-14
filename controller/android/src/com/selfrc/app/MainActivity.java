package com.selfrc.app;

import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.ApplicationInfo;
import android.content.res.Configuration;
import android.graphics.Color;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.util.Log;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.webkit.ConsoleMessage;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;

import com.selfrc.core.Core;
import com.selfrc.core.InterfaceSource;

import org.json.JSONObject;

import java.io.File;
import java.net.InetAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.util.Collections;
import java.util.Enumeration;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * SelfRC controller. Two WebViews:
 * - {@code ui}: the app's own pages (login, device list) from assets; the only
 *   one that can reach the Go core through the "SelfRC" bridge;
 * - {@code console}: a phone's console, loaded through the core's loopback
 *   proxy; it gets no bridge at all.
 * The Go core (controller/core, built with gomobile) embeds Tailscale in
 * userspace, so there is no VPN permission or icon.
 */
public class MainActivity extends Activity {
    private static final String TAG = "SelfRC";
    private static final String UI_URL = "file:///android_asset/ui/index.html";
    private static final Object CORE_LOCK = new Object();
    private static boolean coreStarted; // per process

    private final ExecutorService work = Executors.newCachedThreadPool();
    private final Handler main = new Handler(Looper.getMainLooper());
    private WebView ui, console;
    private boolean inConsole;
    private String consoleUrl;
    private int consoleTries;    // failed loads in a row (retryConsole)
    private boolean consoleFailed; // this load hit an error
    private String theme = "light";
    private float insetTop, insetBottom; // CSS px
    private ConnectivityManager.NetworkCallback netCb;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        theme = getPreferences(MODE_PRIVATE).getString("theme", "light");
        if ((getApplicationInfo().flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0) {
            WebView.setWebContentsDebuggingEnabled(true);
        }

        FrameLayout root = new FrameLayout(this);
        console = new WebView(this);
        setupConsole(console);
        console.setVisibility(View.GONE);
        ui = new WebView(this);
        setupUi(ui);
        root.addView(console, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        root.addView(ui, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        setContentView(root);

        final float density = getResources().getDisplayMetrics().density;
        root.setOnApplyWindowInsetsListener(new View.OnApplyWindowInsetsListener() {
            @Override
            public WindowInsets onApplyWindowInsets(View v, WindowInsets in) {
                if (!inConsole) {
                    insetTop = in.getSystemWindowInsetTop() / density;
                    insetBottom = in.getSystemWindowInsetBottom() / density;
                    pushInsets();
                }
                return in.consumeSystemWindowInsets();
            }
        });
        Window w = getWindow();
        w.setStatusBarColor(Color.TRANSPARENT);
        w.setNavigationBarColor(Color.TRANSPARENT);
        if (Build.VERSION.SDK_INT >= 28) {
            // Draw under the camera hole too; otherwise the immersive console gets a black strip on top.
            WindowManager.LayoutParams lp = w.getAttributes();
            lp.layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES;
            w.setAttributes(lp);
        }
        if (Build.VERSION.SDK_INT >= 29) {
            w.setStatusBarContrastEnforced(false);
            w.setNavigationBarContrastEnforced(false);
        }
        applyTheme();

        Core.setInterfaceSource(new InterfaceSource() {
            @Override
            public String interfaces() {
                return listInterfaces();
            }
        });
        startCore();
        watchNetwork();
        ui.loadUrl(UI_URL);
    }

    // ---------------- Go core ----------------

    private void startCore() {
        work.execute(new Runnable() {
            @Override
            public void run() {
                try {
                    startCoreSync();
                } catch (Exception e) {
                    final String msg = message(e);
                    Log.e(TAG, "core start", e);
                    main.post(new Runnable() {
                        @Override
                        public void run() {
                            js("__selfrc.fail(" + JSONObject.quote(msg) + ")");
                        }
                    });
                }
            }
        });
    }

    private void startCoreSync() throws Exception {
        synchronized (CORE_LOCK) {
            if (coreStarted) return;
            File dir = new File(getFilesDir(), "core");
            Core.start(dir.getAbsolutePath(), hostname());
            coreStarted = true;
        }
        ConnectivityManager cm = getSystemService(ConnectivityManager.class);
        LinkProperties lp = cm.getLinkProperties(cm.getActiveNetwork());
        Core.networkChanged(lp != null && lp.getInterfaceName() != null ? lp.getInterfaceName() : "");
    }

    /** How this app shows up on the tailnet: "rc-" + the phone's name. Never "selfrc-" (that means a phone to control). */
    private String hostname() {
        String n = null;
        try {
            n = Settings.Global.getString(getContentResolver(), Settings.Global.DEVICE_NAME);
        } catch (Exception ignored) {
        }
        if (n == null || n.trim().isEmpty()) n = Build.MODEL;
        String slug = n.toLowerCase(Locale.ROOT).replaceAll("[^a-z0-9]+", "-").replaceAll("^-+|-+$", "");
        if (slug.isEmpty()) slug = "phone";
        if (slug.length() > 40) slug = slug.substring(0, 40);
        return "rc-" + slug;
    }

    /** Android forbids Go's netlink interface listing; hand Go the list from Java. Format: see core.InterfaceSource. */
    static String listInterfaces() {
        StringBuilder sb = new StringBuilder();
        Enumeration<NetworkInterface> all;
        try {
            all = NetworkInterface.getNetworkInterfaces();
        } catch (Exception e) {
            return "";
        }
        if (all == null) return "";
        for (NetworkInterface nif : Collections.list(all)) {
            try {
                StringBuilder line = new StringBuilder();
                line.append(nif.getName()).append(' ').append(nif.getIndex()).append(' ').append(nif.getMTU()).append(' ')
                        .append(nif.isUp()).append(' ').append(nif.supportsMulticast()).append(' ')
                        .append(nif.isLoopback()).append(' ').append(nif.isPointToPoint()).append(" |");
                for (InterfaceAddress ia : nif.getInterfaceAddresses()) {
                    InetAddress a = ia.getAddress();
                    if (a == null) continue;
                    String h = a.getHostAddress();
                    int pct = h.indexOf('%');
                    if (pct >= 0) h = h.substring(0, pct);
                    line.append(' ').append(h).append('/').append(ia.getNetworkPrefixLength());
                }
                sb.append(line).append('\n');
            } catch (Exception ignored) {
                // interface vanished while listing
            }
        }
        return sb.toString();
    }

    private void watchNetwork() {
        ConnectivityManager cm = getSystemService(ConnectivityManager.class);
        netCb = new ConnectivityManager.NetworkCallback() {
            @Override
            public void onLinkPropertiesChanged(Network n, LinkProperties lp) {
                Core.networkChanged(lp.getInterfaceName() != null ? lp.getInterfaceName() : "");
            }

            @Override
            public void onLost(Network n) {
                Core.networkChanged("");
            }
        };
        try {
            cm.registerDefaultNetworkCallback(netCb);
        } catch (Exception e) {
            Log.w(TAG, "network callback", e);
            netCb = null;
        }
    }

    // ---------------- app pages ----------------

    private void setupUi(WebView v) {
        WebSettings s = v.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(true); // file:///android_asset only, see shouldOverrideUrlLoading
        s.setAllowContentAccess(false);
        s.setTextZoom(100);
        v.setOverScrollMode(View.OVER_SCROLL_NEVER);
        v.setVerticalScrollBarEnabled(false);
        v.addJavascriptInterface(new Bridge(), "SelfRC");
        v.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest req) {
                return !req.getUrl().toString().startsWith("file:///android_asset/ui/");
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                pushInsets();
            }
        });
        v.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage m) {
                Log.i(TAG, "ui: " + m.message() + " (" + m.sourceId() + ":" + m.lineNumber() + ")");
                return true;
            }
        });
    }

    /** {"version":"0.1.3","build":"4"} for the list page. */
    String appInfo() throws Exception {
        android.content.pm.PackageInfo pi = getPackageManager().getPackageInfo(getPackageName(), 0);
        JSONObject o = new JSONObject();
        o.put("version", pi.versionName);
        o.put("build", String.valueOf(pi.versionCode));
        return o.toString();
    }

    /** What the app pages can ask for. Only the ui WebView has it. */
    final class Bridge {
        @JavascriptInterface
        public void call(final String id, final String method, final String arg) {
            work.execute(new Runnable() {
                @Override
                public void run() {
                    boolean ok = true;
                    String out = "";
                    try {
                        switch (method) {
                            case "state":
                                out = Core.state();
                                break;
                            case "devices":
                                out = Core.devices();
                                break;
                            case "open":
                                final String url = Core.open(arg);
                                main.post(new Runnable() {
                                    @Override
                                    public void run() {
                                        openConsole(url);
                                    }
                                });
                                break;
                            case "logout":
                                synchronized (CORE_LOCK) {
                                    Core.logout();
                                    coreStarted = false;
                                }
                                startCoreSync();
                                break;
                            case "restart":
                                startCoreSync();
                                break;
                            case "prefs": // one phone's note and connect settings
                                Core.savePrefs(arg);
                                break;
                            case "app":
                                out = appInfo();
                                break;
                            default:
                                ok = false;
                                out = "unknown call " + method;
                        }
                    } catch (Exception e) {
                        ok = false;
                        out = message(e);
                    }
                    final String js = "__selfrc.done(" + JSONObject.quote(id) + "," + ok + "," + JSONObject.quote(out) + ")";
                    main.post(new Runnable() {
                        @Override
                        public void run() {
                            js(js);
                        }
                    });
                }
            });
        }

        @JavascriptInterface
        public void openUrl(String url) {
            final Uri u = Uri.parse(url);
            String host = u.getHost();
            if (!"https".equals(u.getScheme()) || host == null || !(host.equals("tailscale.com") || host.endsWith(".tailscale.com"))) {
                return; // only the Tailscale login page
            }
            main.post(new Runnable() {
                @Override
                public void run() {
                    try {
                        startActivity(new Intent(Intent.ACTION_VIEW, u));
                    } catch (ActivityNotFoundException e) {
                        js("__selfrc.toast(" + JSONObject.quote("没找到浏览器，没法打开登录页") + ",'bad')");
                    }
                }
            });
        }

        @JavascriptInterface
        public void theme(final String t) {
            main.post(new Runnable() {
                @Override
                public void run() {
                    theme = "dark".equals(t) ? "dark" : "light";
                    getPreferences(MODE_PRIVATE).edit().putString("theme", theme).apply();
                    applyTheme();
                }
            });
        }
    }

    // ---------------- console ----------------

    private void setupConsole(WebView v) {
        WebSettings s = v.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setSupportZoom(false);
        s.setTextZoom(100);
        s.setUserAgentString(s.getUserAgentString() + " SelfRCApp/1"); // console then shows "back to list" (/__selfrc_leave)
        v.setBackgroundColor(Color.BLACK);
        v.setOverScrollMode(View.OVER_SCROLL_NEVER);
        v.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest req) {
                Uri u = req.getUrl();
                boolean local = "http".equals(u.getScheme()) && "127.0.0.1".equals(u.getHost());
                if (local && "/__selfrc_leave".equals(u.getPath())) {
                    leaveConsole(null);
                    return true;
                }
                return !local;
            }

            @Override
            public void onPageStarted(WebView view, String url, android.graphics.Bitmap icon) {
                consoleFailed = false;
                syncConsoleTheme();
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                if (!consoleFailed && url != null && url.startsWith("http")) consoleTries = 0;
                syncConsoleTheme();
            }

            @Override
            public void onReceivedHttpError(WebView view, WebResourceRequest req, WebResourceResponse resp) {
                if (inConsole && req.isForMainFrame()) {
                    int code = resp.getStatusCode();
                    if (code < 400) return;
                    consoleFailed = true;
                    retryConsole(code == 403 ? "家里的手机拒绝了连接（403）。它刚重启的话等几秒再点；一直这样就确认两边登录的是同一个 Tailscale 账号"
                            : code >= 500 ? "连不上这台手机，等它连上网再试"
                            : "打不开这台手机的控制页（HTTP " + code + "）");
                }
            }

            @Override
            public void onReceivedError(WebView view, WebResourceRequest req, WebResourceError err) {
                if (inConsole && req.isForMainFrame()) {
                    consoleFailed = true;
                    retryConsole("连不上这台手机：" + err.getDescription());
                }
            }
        });
        v.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage m) {
                Log.i(TAG, "console: " + m.message());
                return true;
            }
        });
    }

    private void openConsole(String url) {
        inConsole = true;
        consoleUrl = url;
        consoleTries = 0;
        console.loadUrl(url);
        console.setVisibility(View.VISIBLE);
        ui.setVisibility(View.INVISIBLE);
        js("__selfrc.pause(true)");
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        applyBars();
    }

    /**
     * The phone's service may be restarting (back in about 10 seconds) or the
     * network may be switching: try a few more times, 1 + 2 + 3 + 4 s apart,
     * before going back to the list. Same as the iOS app (2026-12-11).
     */
    private void retryConsole(String why) {
        if (!inConsole) return;
        if (++consoleTries > 4) {
            leaveConsole(why);
            return;
        }
        final String url = consoleUrl;
        main.postDelayed(() -> {
            if (inConsole && url != null && url.equals(consoleUrl)) console.loadUrl(url);
        }, 1000L * consoleTries);
    }

    private void leaveConsole(String why) {
        if (!inConsole) return;
        inConsole = false;
        consoleUrl = null;
        console.loadUrl("about:blank");
        console.clearHistory();
        console.setVisibility(View.GONE);
        ui.setVisibility(View.VISIBLE);
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        applyBars();
        getWindow().getDecorView().requestApplyInsets();
        js("__selfrc.pause(false)");
        if (why != null) js("__selfrc.toast(" + JSONObject.quote(why) + ",'bad')");
    }

    private void syncConsoleTheme() {
        console.evaluateJavascript("try{localStorage.setItem('theme','" + theme + "');document.documentElement.dataset.theme='" + theme + "'}catch(e){}", null);
    }

    // ---------------- window ----------------

    private void applyTheme() {
        boolean dark = "dark".equals(theme);
        int bg = dark ? 0xFF0A0A10 : 0xFFECEEF6;
        getWindow().getDecorView().setBackgroundColor(bg);
        ui.setBackgroundColor(bg);
        console.setBackgroundColor(bg); // while the page loads: its own colour, not black
        applyBars();
    }

    @SuppressWarnings("deprecation")
    private void applyBars() {
        int f = View.SYSTEM_UI_FLAG_LAYOUT_STABLE | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION;
        if (inConsole) {
            // The picture gets the whole screen; swipe from an edge to peek at the bars.
            f |= View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY;
        } else if (!"dark".equals(theme)) {
            f |= View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        }
        getWindow().getDecorView().setSystemUiVisibility(f);
    }

    private void pushInsets() {
        js("window.__selfrc&&__selfrc.insets(" + insetTop + "," + insetBottom + ")");
    }

    private void js(String code) {
        if (ui != null) ui.evaluateJavascript(code, null);
    }

    private static String message(Exception e) {
        return e.getMessage() != null ? e.getMessage() : e.toString();
    }

    @Override
    public void onBackPressed() {
        if (inConsole) {
            leaveConsole(null);
            return;
        }
        if (ui == null) {
            moveTaskToBack(true);
            return;
        }
        // The list page may have a settings sheet open; it says whether it closed one.
        ui.evaluateJavascript("!!(window.__selfrc&&__selfrc.back())", new android.webkit.ValueCallback<String>() {
            @Override
            public void onReceiveValue(String handled) {
                if (!"true".equals(handled)) moveTaskToBack(true); // keep Tailscale warm instead of tearing the app down
            }
        });
    }

    @Override
    public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus) applyBars();
    }

    @Override
    public void onConfigurationChanged(Configuration c) {
        super.onConfigurationChanged(c);
        applyBars();
    }

    @Override
    protected void onPause() {
        super.onPause();
        ui.onPause();
        console.onPause(); // the console page sees "hidden" and drops the stream to save data
    }

    @Override
    protected void onResume() {
        super.onResume();
        ui.onResume();
        console.onResume();
        applyBars();
    }

    @Override
    protected void onDestroy() {
        if (netCb != null) {
            try {
                getSystemService(ConnectivityManager.class).unregisterNetworkCallback(netCb);
            } catch (Exception ignored) {
            }
        }
        ui.destroy();
        console.destroy();
        super.onDestroy();
    }
}
