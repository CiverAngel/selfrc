package com.selfrc.agent;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.util.Log;

/**
 * After the app is updated, put its new program in place and restart the
 * service, without anyone opening the app. Only once the app has been set
 * up (root granted), so a fresh install never asks for root by itself.
 */
public class UpdateReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        if (!Intent.ACTION_MY_PACKAGE_REPLACED.equals(intent.getAction())) return;
        final Context c = context.getApplicationContext();
        if (!c.getSharedPreferences(MainActivity.PREFS, Context.MODE_PRIVATE).getBoolean(MainActivity.SET_UP, false)) return;
        final PendingResult done = goAsync();
        new Thread(() -> {
            RootShell sh = new RootShell();
            try {
                Payload.extract(c);
                RootShell.Result r = sh.run(Payload.command(c, "install"));
                Log.i(MainActivity.TAG, "update: " + r.code + " " + r.out.trim());
            } catch (Exception e) {
                Log.e(MainActivity.TAG, "update", e);
            } finally {
                sh.close();
                done.finish();
            }
        }).start();
    }
}
