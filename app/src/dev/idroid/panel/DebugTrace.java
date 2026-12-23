// SPDX-License-Identifier: GPL-3.0-or-later
package dev.idroid.panel;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;

import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;

/**
 * Debug trace export (docs/TRACE-FORMAT.md, ina-trace/1): fwprep writes
 * trace.json while preparing app-only mode (segments fetched, rootfs
 * files, daemons kept, frameworks, API/protection/attestation/keychain/
 * private-service surface). This shows a summary and shares the JSON so
 * it can drive the ios-native-android API work queue.
 */
final class DebugTrace {
    private DebugTrace() { }

    static void show(Activity activity) {
        Device device = Device.current(activity);
        File home = device.home(activity);
        new Thread(() -> {
            String json = read(home);
            activity.runOnUiThread(() -> {
                if (activity.isFinishing() || activity.isDestroyed()) return;
                if (json == null) {
                    new AlertDialog.Builder(activity)
                            .setTitle(R.string.trace_title)
                            .setMessage(R.string.trace_empty)
                            .setPositiveButton(android.R.string.ok, null)
                            .show();
                    return;
                }
                new AlertDialog.Builder(activity)
                        .setTitle(R.string.trace_title)
                        .setMessage(summary(json))
                        .setPositiveButton(R.string.trace_share, (d, w) -> share(activity, json))
                        .setNegativeButton(android.R.string.cancel, null)
                        .show();
            });
        }, "debug-trace").start();
    }

    private static String read(File home) {
        String[] candidates = {
                "trace.json",
                "root/private/var/mobile/Media/iDroidTrace/trace.json",
                "firmware/trace.json",
        };
        for (String rel : candidates) {
            File f = new File(home, rel);
            try {
                if (f.isFile() && f.length() > 0 && f.length() < 64L << 20)
                    return new String(Files.readAllBytes(f.toPath()), StandardCharsets.UTF_8);
            } catch (Exception ignored) { }
        }
        return null;
    }

    /** Counts pulled from the report totals, without a JSON dependency. */
    static String summary(String json) {
        StringBuilder out = new StringBuilder();
        String[] keys = {"fetched_bytes", "segments", "files", "daemons",
                "frameworks", "symbols", "missing"};
        for (String key : keys) {
            long value = numberAfter(json, "\"" + key + "\"");
            if (value >= 0) out.append(key).append(": ").append(value).append('\n');
        }
        if (json.contains("\"fairplay\": true")) out.append("FairPlay: yes\n");
        if (json.contains("\"app_attest\": true")) out.append("App Attest: yes\n");
        if (json.contains("\"used\": true")) out.append("Keychain: yes\n");
        return out.length() == 0 ? json.substring(0, Math.min(500, json.length()))
                : out.toString().trim();
    }

    private static long numberAfter(String json, String key) {
        int at = json.indexOf(key);
        if (at < 0) return -1;
        int colon = json.indexOf(':', at + key.length());
        if (colon < 0) return -1;
        int i = colon + 1;
        while (i < json.length() && Character.isWhitespace(json.charAt(i))) i++;
        int start = i;
        while (i < json.length() && Character.isDigit(json.charAt(i))) i++;
        if (start == i) return -1;
        try { return Long.parseLong(json.substring(start, i)); }
        catch (NumberFormatException e) { return -1; }
    }

    private static void share(Activity activity, String json) {
        Intent intent = new Intent(Intent.ACTION_SEND)
                .setType("application/json")
                .putExtra(Intent.EXTRA_SUBJECT, "ina-trace.json")
                .putExtra(Intent.EXTRA_TEXT, json);
        activity.startActivity(Intent.createChooser(intent,
                activity.getString(R.string.trace_share)));
    }
}
