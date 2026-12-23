// SPDX-License-Identifier: GPL-3.0-or-later

package dev.idroid.panel;

import android.content.Context;

import java.io.File;
import java.io.IOException;

/**
 * App-only mode, chosen on the welcome step: instead of downloading the
 * whole firmware, fwprep reads the IPSW on Apple's CDN through HTTP Range
 * requests and extracts only the subtrees one app needs (docs/APP-ONLY.md),
 * presenting as iPhone 18 Pro Max (iPhone19,7). The choice is a marker file
 * beside the root, so it survives the guide being reopened.
 */
final class AppOnly {
    private AppOnly() {}

    private static File marker(Context c) {
        return new File(Kernel.home(c), "app-only-mode");
    }

    static boolean enabled(Context c) {
        return marker(c).exists();
    }

    static void set(Context c, boolean on) {
        File f = marker(c);
        try {
            if (on) {
                f.getParentFile().mkdirs();
                if (!f.exists()) f.createNewFile();
            } else {
                f.delete();
            }
        } catch (IOException ignored) {
            // The welcome row simply will not stick; the next render shows it.
        }
    }
}
