package com.selfrc.agent;

import android.content.Context;
import android.content.res.AssetManager;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;

/**
 * The files the root side needs, copied out of the APK into the app's own
 * folder where su can read them; the program itself is the native library
 * the installer already extracted (lib/arm64-v8a/libselfrcd.so).
 */
final class Payload {
    private static final String[] FILES = {"setup.sh", "boot.sh", "supervisor.sh", "service.sh", "scrcpy-server.jar"};

    static File dir(Context c) {
        return new File(c.getFilesDir(), "payload");
    }

    static synchronized void extract(Context c) throws IOException {
        File dir = dir(c);
        if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException("can't create " + dir);
        AssetManager am = c.getAssets();
        byte[] buf = new byte[64 * 1024];
        for (String f : FILES) {
            File tmp = new File(dir, f + ".tmp");
            try (InputStream is = am.open("payload/" + f); OutputStream os = new FileOutputStream(tmp)) {
                int n;
                while ((n = is.read(buf)) > 0) os.write(buf, 0, n);
            }
            if (!tmp.renameTo(new File(dir, f))) throw new IOException("can't write " + f);
        }
    }

    /** The su command for setup.sh install|start|stop|state. */
    static String command(Context c, String sub) {
        return "/system/bin/sh " + q(new File(dir(c), "setup.sh").getAbsolutePath()) + " " + sub + " "
                + q(dir(c).getAbsolutePath()) + " " + q(c.getApplicationInfo().nativeLibraryDir) + " " + q(c.getPackageName());
    }

    private static String q(String s) {
        return "'" + s.replace("'", "'\\''") + "'";
    }
}
