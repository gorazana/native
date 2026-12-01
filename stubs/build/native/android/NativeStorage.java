package com.wails.app;

import android.content.Context;
import android.system.Os;
import java.io.File;

/** Native's process roots must exist before WailsBridge loads the Go library. */
final class NativeStorage {
    private NativeStorage() {}

    static void prepare(Context context) {
        try {
            File files = context.getFilesDir().getCanonicalFile();
            File cache = context.getCacheDir().getCanonicalFile();
            Os.setenv("HOME", files.getPath(), true);
            Os.setenv("XDG_CONFIG_HOME", new File(files, "config").getPath(), true);
            Os.setenv("XDG_DATA_HOME", new File(files, "data").getPath(), true);
            Os.setenv("XDG_CACHE_HOME", cache.getPath(), true);
        } catch (Exception error) {
            throw new IllegalStateException("Cannot prepare the Native application sandbox", error);
        }
    }
}
