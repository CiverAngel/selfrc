package com.selfrc.agent;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;

/**
 * One long-lived root shell. The page polls the service every few seconds;
 * starting su for each command would make Magisk show a toast every time.
 * Commands run one at a time (callers serialize).
 */
final class RootShell {
    static final int NO_SU = 127;
    static final int DENIED = 13;

    static final class Result {
        final int code;
        final String out; // stdout and stderr together

        Result(int code, String out) {
            this.code = code;
            this.out = out;
        }
    }

    private Process proc;
    private OutputStream in;
    private BufferedReader out;

    synchronized Result run(String cmd) {
        for (int attempt = 0; ; attempt++) {
            try {
                if (proc == null) open();
            } catch (IOException e) {
                close();
                // KernelSU / APatch hide su from apps they have not granted.
                return new Result(NO_SU, "没拿到 root 权限（找不到 su）");
            }
            String mark = "__selfrc_" + Long.toHexString(System.nanoTime()) + "__";
            StringBuilder sb = new StringBuilder();
            try {
                // </dev/null: a command must never read the next commands.
                String line = "( " + cmd + "\n) </dev/null 2>&1; s=$?; echo; echo " + mark + " $s\n";
                in.write(line.getBytes(StandardCharsets.UTF_8));
                in.flush();
                String l;
                while ((l = out.readLine()) != null) {
                    if (l.startsWith(mark)) {
                        int code = parse(l.substring(mark.length()).trim());
                        String s = sb.toString();
                        if (s.endsWith("\n\n")) s = s.substring(0, s.length() - 1); // our echo
                        return new Result(code, s);
                    }
                    sb.append(l).append('\n');
                }
            } catch (IOException ignored) {
                // the shell is gone: below
            }
            close();
            // A shell that died since the last command gets one more try;
            // su that ends right away means root was refused.
            if (attempt == 0 && sb.length() == 0) continue;
            String s = sb.toString().trim();
            return new Result(DENIED, s.isEmpty() ? "没拿到 root 权限" : "没拿到 root 权限：" + s);
        }
    }

    private void open() throws IOException {
        proc = new ProcessBuilder("su").redirectErrorStream(true).start();
        in = proc.getOutputStream();
        out = new BufferedReader(new InputStreamReader(proc.getInputStream(), StandardCharsets.UTF_8));
    }

    synchronized void close() {
        if (proc != null) proc.destroy();
        proc = null;
        in = null;
        out = null;
    }

    private static int parse(String s) {
        try {
            return Integer.parseInt(s);
        } catch (NumberFormatException e) {
            return 1;
        }
    }
}
