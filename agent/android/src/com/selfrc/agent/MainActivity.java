package com.selfrc.agent;

import android.app.Activity;
import android.content.SharedPreferences;
import android.content.pm.ApplicationInfo;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import android.view.View;
import android.view.Window;
import android.webkit.ConsoleMessage;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;

import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 小豆爱控 (the controlled-side app): the module's own management page (module/webroot) in a
 * WebView, with the root manager's ksu.exec replaced by the app's root
 * shell. The page does the rest: get root, put the service in place
 * (setup.sh), then show and change its state like in the root manager.
 */
public class MainActivity extends Activity {
    static final String TAG = "SelfRCAgent";
    static final String PREFS = "agent";
    static final String SET_UP = "set_up";
    private static final String PAGE = "file:///android_asset/agent/";
    private static final RootShell SHELL = new RootShell(); // one per process

    // Root commands run one after another, in the order the page sends them.
    private final ExecutorService rootQ = Executors.newSingleThreadExecutor();
    private final Handler main = new Handler(Looper.getMainLooper());
    private WebView web;
    private String theme = "light";
    private SharedPreferences prefs;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        prefs = getSharedPreferences(PREFS, MODE_PRIVATE);
        theme = prefs.getString("theme", "light");
        if ((getApplicationInfo().flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0) {
            WebView.setWebContentsDebuggingEnabled(true);
        }
        // The files for the root side: before the page's first command.
        rootQ.execute(() -> {
            try {
                Payload.extract(this);
            } catch (Exception e) {
                Log.e(TAG, "payload", e);
            }
        });

        web = new WebView(this);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false); // android_asset still loads
        s.setAllowContentAccess(false);
        s.setTextZoom(100);
        s.setUseWideViewPort(true); // honour the page's viewport tag, like a browser
        s.setLoadWithOverviewMode(true);
        web.setOverScrollMode(View.OVER_SCROLL_NEVER);
        web.setVerticalScrollBarEnabled(false);
        web.addJavascriptInterface(new Ksu(), "ksu");
        web.addJavascriptInterface(new App(), "selfrcApp");
        web.setWebViewClient(new WebViewClient() {
            // The page can run root commands: it must never leave the app's own files.
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest req) {
                return !req.getUrl().toString().startsWith(PAGE);
            }

            @Override
            public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest req) {
                if (req.getUrl().toString().startsWith(PAGE)) return null;
                return new WebResourceResponse("text/plain", "utf-8", 403, "Forbidden", null, new ByteArrayInputStream(new byte[0]));
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage m) {
                Log.i(TAG, "page: " + m.message() + " (" + m.sourceId() + ":" + m.lineNumber() + ")");
                return true;
            }
        });
        setContentView(web);
        applyTheme();
        web.loadUrl(PAGE + "index.html");
    }

    /** What KernelSU / APatch give a module page: run a command as root. */
    final class Ksu {
        @JavascriptInterface
        public void exec(final String cmd, String options, final String callback) {
            if (cmd == null || callback == null || !callback.matches("[A-Za-z0-9_]+")) return;
            rootQ.execute(() -> {
                RootShell.Result r = SHELL.run(cmd);
                final String js = "window." + callback + "&&" + callback + "(" + r.code + "," + JSONObject.quote(r.out) + ",\"\")";
                main.post(() -> {
                    if (web != null) web.evaluateJavascript(js, null);
                });
            });
        }
    }

    /** The app's own steps, for the page. */
    final class App {
        /** The root command for setup.sh install|start|stop|state. */
        @JavascriptInterface
        public String setup(String sub) {
            if (!"install".equals(sub) && !"start".equals(sub) && !"stop".equals(sub) && !"state".equals(sub)) return "false";
            // From now on an app update also updates the service (UpdateReceiver).
            if ("install".equals(sub)) prefs.edit().putBoolean(SET_UP, true).apply();
            return Payload.command(MainActivity.this, sub);
        }

        @JavascriptInterface
        public String name() {
            return getString(R.string.app_name);
        }

        @JavascriptInterface
        public String version() {
            try {
                return getPackageManager().getPackageInfo(getPackageName(), 0).versionName;
            } catch (Exception e) {
                return "?";
            }
        }

        @JavascriptInterface
        public void theme(final String t) {
            main.post(() -> {
                theme = "dark".equals(t) ? "dark" : "light";
                prefs.edit().putString("theme", theme).apply();
                applyTheme();
            });
        }
    }

    @SuppressWarnings("deprecation")
    private void applyTheme() {
        boolean dark = "dark".equals(theme);
        int bg = dark ? 0xFF0A0A10 : 0xFFECEEF6;
        Window w = getWindow();
        w.setStatusBarColor(bg);
        w.setNavigationBarColor(bg);
        w.getDecorView().setBackgroundColor(bg);
        web.setBackgroundColor(bg);
        int f = 0;
        if (!dark) f |= View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
        w.getDecorView().setSystemUiVisibility(f);
        if (Build.VERSION.SDK_INT >= 29) w.setNavigationBarContrastEnforced(false);
    }

    @Override
    @SuppressWarnings("deprecation")
    public void onBackPressed() {
        // The page may have a sheet open; it says whether it closed one.
        web.evaluateJavascript("!!(window.__agentBack&&__agentBack())", handled -> {
            if (!"true".equals(handled)) finish();
        });
    }

    @Override
    protected void onPause() {
        super.onPause();
        web.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        web.onResume();
    }

    @Override
    protected void onDestroy() {
        web.destroy();
        web = null;
        // The shell stays for the next time the page opens in this process;
        // the service itself never depended on it.
        rootQ.shutdown();
        super.onDestroy();
    }
}
