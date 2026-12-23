// SPDX-License-Identifier: GPL-3.0-or-later
package dev.idroid.panel;

import android.app.Activity;
import android.app.AlertDialog;
import android.util.Log;

import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Apps installed in iOS from local IPA files, read from their bundle containers
 * (root/private/var/containers/Bundle/Application/UUID/NAME.app/Info.plist).
 * Written clean-room for the app-only branch: the list is what the installer
 * daemon put there, so it stays true while iOS is off.
 */
final class InstalledApps {
    private static final String TAG = "iDroid";

    private InstalledApps() { }

    static final class App implements Comparable<App> {
        final String name, bundleId, version;
        App(String name, String bundleId, String version) {
            this.name = name; this.bundleId = bundleId; this.version = version;
        }
        @Override public int compareTo(App other) {
            return name.compareToIgnoreCase(other.name);
        }
    }

    static void show(Activity activity) {
        Device device = Device.current(activity);
        File home = device.home(activity);
        new Thread(() -> {
            List<App> apps = scan(home);
            activity.runOnUiThread(() -> {
                if (activity.isFinishing() || activity.isDestroyed()) return;
                StringBuilder body = new StringBuilder();
                if (apps.isEmpty()) body.append(activity.getString(R.string.ipa_installed_empty));
                for (App app : apps) {
                    if (body.length() > 0) body.append("\n\n");
                    body.append(app.name);
                    if (!app.version.isEmpty()) body.append("  ").append(app.version);
                    if (!app.bundleId.isEmpty()) body.append("\n").append(app.bundleId);
                }
                new AlertDialog.Builder(activity)
                        .setTitle(R.string.ipa_installed)
                        .setMessage(body.toString())
                        .setPositiveButton(android.R.string.ok, null)
                        .show();
            });
        }, "installed-apps").start();
    }

    static List<App> scan(File home) {
        List<App> out = new ArrayList<>();
        File[] containers = new File(home,
                "root/private/var/containers/Bundle/Application").listFiles();
        if (containers == null) return out;
        for (File container : containers) {
            File[] bundles = container.listFiles((dir, name) -> name.endsWith(".app"));
            if (bundles == null) continue;
            for (File bundle : bundles) {
                File info = new File(bundle, "Info.plist");
                Map<String, String> values = readInfo(info);
                String fallback = bundle.getName().replaceFirst("\\.app$", "");
                String name = first(values, "CFBundleDisplayName", "CFBundleName");
                out.add(new App(name != null ? name : fallback,
                        orEmpty(values.get("CFBundleIdentifier")),
                        orEmpty(first(values, "CFBundleShortVersionString", "CFBundleVersion"))));
            }
        }
        Collections.sort(out);
        return out;
    }

    private static String orEmpty(String s) { return s == null ? "" : s; }

    private static String first(Map<String, String> values, String... keys) {
        for (String key : keys) {
            String value = values.get(key);
            if (value != null && !value.isEmpty()) return value;
        }
        return null;
    }

    /** Top-level string values of an Info.plist, XML or binary; empty on any failure. */
    static Map<String, String> readInfo(File info) {
        try {
            if (!info.isFile() || info.length() > 1 << 20) return Collections.emptyMap();
            byte[] bytes = Files.readAllBytes(info.toPath());
            if (bytes.length > 8 && new String(bytes, 0, 8, StandardCharsets.US_ASCII)
                    .startsWith("bplist")) return binaryPlist(bytes);
            return xmlPlist(new String(bytes, StandardCharsets.UTF_8));
        } catch (Exception e) {
            Log.w(TAG, "Cannot read " + info, e);
            return Collections.emptyMap();
        }
    }

    private static final Pattern XML_PAIR = Pattern.compile(
            "<key>([^<]+)</key>\\s*<string>([^<]*)</string>");

    private static Map<String, String> xmlPlist(String text) {
        Map<String, String> out = new LinkedHashMap<>();
        Matcher m = XML_PAIR.matcher(text);
        while (m.find()) out.putIfAbsent(m.group(1), unescape(m.group(2)));
        return out;
    }

    private static String unescape(String s) {
        return s.replace("&lt;", "<").replace("&gt;", ">")
                .replace("&quot;", "\"").replace("&apos;", "'")
                .replace("&amp;", "&");
    }

    // Minimal bplist00 reader: root dict, string keys and values only.
    private static Map<String, String> binaryPlist(byte[] b) {
        Map<String, String> out = new LinkedHashMap<>();
        int trailer = b.length - 32;
        if (trailer < 8) return out;
        int offsetSize = b[trailer + 6] & 0xff;
        int refSize = b[trailer + 7] & 0xff;
        long count = bigEndian(b, trailer + 8, 8);
        long top = bigEndian(b, trailer + 16, 8);
        long tableAt = bigEndian(b, trailer + 24, 8);
        if (count <= 0 || count > 1 << 20 || top >= count) return out;
        long[] offsets = new long[(int) count];
        for (int i = 0; i < count; i++)
            offsets[i] = bigEndian(b, (int) tableAt + i * offsetSize, offsetSize);
        int root = (int) offsets[(int) top];
        int marker = b[root] & 0xff;
        if ((marker & 0xf0) != 0xd0) return out;
        long[] size = sized(b, root, marker);
        int entries = (int) size[0];
        int keysAt = (int) size[1];
        for (int i = 0; i < entries; i++) {
            long keyRef = bigEndian(b, keysAt + i * refSize, refSize);
            long valueRef = bigEndian(b, keysAt + (entries + i) * refSize, refSize);
            if (keyRef >= count || valueRef >= count) continue;
            String key = plistString(b, (int) offsets[(int) keyRef]);
            String value = plistString(b, (int) offsets[(int) valueRef]);
            if (key != null && value != null) out.putIfAbsent(key, value);
        }
        return out;
    }

    /** {count, offset after the size} for a collection marker at `at`. */
    private static long[] sized(byte[] b, int at, int marker) {
        int low = marker & 0x0f;
        if (low != 0x0f) return new long[] {low, at + 1};
        int intMarker = b[at + 1] & 0xff;
        int bytes = 1 << (intMarker & 0x0f);
        return new long[] {bigEndian(b, at + 2, bytes), at + 2 + bytes};
    }

    private static String plistString(byte[] b, int at) {
        int marker = b[at] & 0xff;
        int type = marker & 0xf0;
        if (type != 0x50 && type != 0x60) return null;
        long[] size = sized(b, at, marker);
        int chars = (int) size[0];
        int start = (int) size[1];
        if (type == 0x50) return new String(b, start, chars, StandardCharsets.US_ASCII);
        return new String(b, start, chars * 2, StandardCharsets.UTF_16BE);
    }

    private static long bigEndian(byte[] b, int at, int bytes) {
        long value = 0;
        for (int i = 0; i < bytes; i++) value = value << 8 | (b[at + i] & 0xffL);
        return value;
    }
}
