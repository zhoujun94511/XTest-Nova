package com.openatx.xtest.nova.uiautomator.test;

import android.content.Context;
import android.content.res.AssetManager;
import android.graphics.Bitmap;
import android.util.Log;

import ai.onnxruntime.OnnxTensor;
import ai.onnxruntime.OrtEnvironment;
import ai.onnxruntime.OrtSession;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.FloatBuffer;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashSet;
import java.util.Iterator;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * On-device lightweight visual locator combining pure-Java CornerCV/CanvasCV
 * with lazy-loaded PP-OCRv3 ONNX (det + rec) running on ONNX Runtime Android.
 * Zero external tokens, 100% offline, 100% generic (no app-specific rules).
 */
final class OnDeviceVisionEngine {
    private static final String TAG = "NovaVision";
    private static final String LEXICON_SCHEMA_VERSION = "xtest-nova-lexicon/v1";
    private static final String LEXICON_ASSET = "exploration-lexicon.json";
    private static final String DEFAULT_LEXICON_OVERRIDE_PATH = "/data/local/tmp/xtest-nova-lexicon.json";
    private static final String[] FALLBACK_DISMISS = {
            "x", "×", "✕", "✖", "skip", "skip ad", "close", "dismiss", "no thanks", "later",
            "not now", "maybe later", "ignore", "cancel", "got it",
            "跳过", "跳过广告", "关闭", "取消", "暂不", "以后再说", "下次再说", "知道了", "我知道了",
            "暂不升级", "暂不更新", "暂不登录", "先逛逛", "游客体验"
    };
    private static final String[] FALLBACK_CTA = {
            "start", "play", "continue", "next", "ok", "enter", "begin", "go", "accept", "agree",
            "allow", "confirm", "retry", "try again", "open", "done", "finish", "explore",
            "get started", "let's go", "tap to start",
            "开始", "开始游戏", "进入", "进入应用", "继续", "下一步", "确定", "确认", "同意",
            "同意并继续", "允许", "重试", "立即体验", "开启体验", "立即开启", "完成", "好的"
    };
    private static final String[] FALLBACK_AVOID = {
            "ad", "ads", "install", "download", "get app", "play now", "more games", "sponsored",
            "广告", "立即下载", "立即安装", "了解详情", "立即玩"
    };
    private static final Pattern COUNTDOWN_STRIP_RE = Pattern.compile(
            "(?:^|\\s*[|·•/]\\s*)\\d{1,2}\\s*(?:s|sec|秒|초)?(?:\\s*[|·•/]\\s*|$)|\\(\\s*\\d{1,2}\\s*(?:s|秒|초)?\\s*\\)|（\\s*\\d{1,2}\\s*(?:s|秒|초)?\\s*）",
            Pattern.CASE_INSENSITIVE);
    private static final Pattern DECORATION_STRIP_RE = Pattern.compile("[\\[\\]()（）【】>›»→]+");

    private static final long LOAD_RETRY_COOLDOWN_MS = 30_000L;
    private static final int MAX_REC_BOXES = 28;
    private static final long OCR_TIME_BUDGET_MS = 1800L;

    private final Context context;
    private final String lexiconOverridePath;
    // All mutable state below is guarded by this; locate/release/close are
    // mutually exclusive so a session can never be closed while inference runs.
    private boolean loaded;
    private boolean baseLexiconLoaded;
    private final Set<String> baseDismiss = new LinkedHashSet<>();
    private final Set<String> baseCta = new LinkedHashSet<>();
    private final Set<String> baseAvoid = new LinkedHashSet<>();
    private boolean overrideChecked;
    private boolean overrideReadable;
    private long overrideLastModified = -1L;
    private long overrideLength = -1L;
    private final Set<String> dismissExact = new HashSet<>();
    private final Set<String> ctaExact = new HashSet<>();
    private final List<String> avoidSubstrings = new ArrayList<>();
    private Pattern avoidWordPattern;
    private long loadFailedAtMs;
    private long lastUsedMs;
    private OrtEnvironment env;
    private OrtSession detSession;
    private OrtSession recSession;
    private List<String> dict = Collections.emptyList();

    static final class OcrBox {
        final String text;
        final float conf;
        final int x, y, w, h, x0, y0, x1, y1;

        OcrBox(String text, float conf, int x0, int y0, int x1, int y1) {
            this.text = text;
            this.conf = conf;
            this.x0 = x0;
            this.y0 = y0;
            this.x1 = x1;
            this.y1 = y1;
            this.w = Math.max(1, x1 - x0);
            this.h = Math.max(1, y1 - y0);
            this.x = (x0 + x1) / 2;
            this.y = (y0 + y1) / 2;
        }
    }

    static final class Target {
        final int x, y, width, height;
        float confidence;
        final String label;
        final String kind;

        Target(int x, int y, int width, int height, float confidence, String label, String kind) {
            this.x = x;
            this.y = y;
            this.width = width;
            this.height = height;
            this.confidence = confidence;
            this.label = label;
            this.kind = kind;
        }

        JSONObject toJson() throws Exception {
            JSONObject obj = new JSONObject();
            obj.put("x", x);
            obj.put("y", y);
            obj.put("width", width);
            obj.put("height", height);
            obj.put("confidence", confidence);
            obj.put("label", label);
            obj.put("kind", kind);
            return obj;
        }
    }

    OnDeviceVisionEngine(Context context) {
        this(context, DEFAULT_LEXICON_OVERRIDE_PATH);
    }

    OnDeviceVisionEngine(Context context, String lexiconOverridePath) {
        this.context = context;
        String trimmed = lexiconOverridePath == null ? "" : lexiconOverridePath.trim();
        this.lexiconOverridePath = trimmed.isEmpty() ? DEFAULT_LEXICON_OVERRIDE_PATH : trimmed;
        ensureLexiconLoaded();
    }

    // Must be called with this locked.
    private void ensureBaseLexiconLoaded() {
        if (baseLexiconLoaded) return;
        baseLexiconLoaded = true;
        baseDismiss.clear();
        baseCta.clear();
        baseAvoid.clear();
        boolean loadedFromAsset = false;
        if (context != null) {
            try {
                byte[] raw = readAsset(context.getAssets(), LEXICON_ASSET);
                applyVisionLexiconJson(new String(raw, StandardCharsets.UTF_8), baseDismiss, baseCta, baseAvoid, false);
                loadedFromAsset = true;
            } catch (Throwable err) {
                Log.w(TAG, "Failed to load vision lexicon asset; using fallback defaults: " + err);
            }
        }
        if (!loadedFromAsset || baseDismiss.isEmpty() || baseCta.isEmpty() || baseAvoid.isEmpty()) {
            addNormalizedTerms(baseDismiss, Arrays.asList(FALLBACK_DISMISS));
            addNormalizedTerms(baseCta, Arrays.asList(FALLBACK_CTA));
            addNormalizedTerms(baseAvoid, Arrays.asList(FALLBACK_AVOID));
        }
        // Always guarantee standard close-glyph symbols for OCR dismiss matching.
        addNormalizedTerms(baseDismiss, Arrays.asList("x", "×", "✕", "✖"));
    }

    // Synchronized so constructor publication establishes a happens-before edge
    // with synchronized locate() calls, and automatically reloads whenever the
    // on-device override file is created, modified, or removed.
    synchronized void ensureLexiconLoaded() {
        ensureBaseLexiconLoaded();
        File overrideFile = new File(lexiconOverridePath);
        boolean readable = false;
        long mtime = -1L;
        long len = -1L;
        try {
            if (overrideFile.isFile() && overrideFile.canRead()) {
                readable = true;
                mtime = overrideFile.lastModified();
                len = overrideFile.length();
            }
        } catch (SecurityException ignored) {
            readable = false;
        }
        if (overrideChecked
                && readable == overrideReadable
                && mtime == overrideLastModified
                && len == overrideLength) {
            return;
        }

        Set<String> dismiss = new LinkedHashSet<>(baseDismiss);
        Set<String> cta = new LinkedHashSet<>(baseCta);
        Set<String> avoid = new LinkedHashSet<>(baseAvoid);
        boolean overrideApplied = false;
        // Optional runtime override on device (ignored silently if unreadable under SELinux).
        if (readable) {
            try {
                Set<String> candDismiss = new LinkedHashSet<>(dismiss);
                Set<String> candCta = new LinkedHashSet<>(cta);
                Set<String> candAvoid = new LinkedHashSet<>(avoid);
                byte[] overrideRaw = readFile(overrideFile);
                applyVisionLexiconJson(new String(overrideRaw, StandardCharsets.UTF_8), candDismiss, candCta, candAvoid, true);
                if (!candDismiss.isEmpty()) {
                    dismiss = candDismiss;
                }
                if (!candCta.isEmpty()) {
                    cta = candCta;
                }
                avoid = candAvoid;
                addNormalizedTerms(dismiss, Arrays.asList("x", "×", "✕", "✖"));
                overrideApplied = true;
                Log.i(TAG, "Applied vision lexicon override from " + lexiconOverridePath);
            } catch (Throwable err) {
                Log.w(TAG, "Ignoring vision lexicon override " + lexiconOverridePath + ": " + err.getMessage());
            }
        } else if (overrideChecked && overrideReadable) {
            Log.i(TAG, "Vision lexicon override removed; reverted to built-in lexicon (" + lexiconOverridePath + ")");
        }

        dismissExact.clear();
        dismissExact.addAll(dismiss);
        ctaExact.clear();
        ctaExact.addAll(cta);
        buildAvoidMatchers(avoid);

        overrideChecked = true;
        overrideReadable = readable;
        overrideLastModified = mtime;
        overrideLength = len;

        Log.i(TAG, "Vision lexicon ready: dismiss=" + dismissExact.size()
                + " cta=" + ctaExact.size() + " avoid=" + avoid.size()
                + (overrideApplied ? " (override active)" : ""));
    }

    private static void applyVisionLexiconJson(
            String jsonText,
            Set<String> dismiss,
            Set<String> cta,
            Set<String> avoid,
            boolean isOverride) throws Exception {
        if (jsonText != null && !jsonText.isEmpty() && jsonText.charAt(0) == '\uFEFF') {
            jsonText = jsonText.substring(1);
        }
        JSONObject root = new JSONObject(jsonText);
        String version = root.optString("schemaVersion", "");
        if (!version.isEmpty() && !LEXICON_SCHEMA_VERSION.equals(version)) {
            throw new IllegalArgumentException("Unsupported lexicon schemaVersion: " + version);
        }
        if (isOverride && root.optBoolean("replaceLocales", false)) {
            dismiss.clear();
            cta.clear();
            // visionAvoid stays merge-append to prevent wiping ad/install avoidance safety.
        }
        JSONObject locales = root.optJSONObject("locales");
        if (locales == null) return;
        Iterator<String> keys = locales.keys();
        while (keys.hasNext()) {
            String loc = keys.next();
            JSONObject bundle = locales.optJSONObject(loc);
            if (bundle == null) continue;
            addJsonArray(dismiss, bundle.optJSONArray("visionDismiss"));
            addJsonArray(cta, bundle.optJSONArray("visionCta"));
            addJsonArray(avoid, bundle.optJSONArray("visionAvoid"));
        }
    }

    private static void addJsonArray(Set<String> dst, JSONArray arr) {
        if (arr == null) return;
        for (int i = 0; i < arr.length(); i++) {
            String raw = arr.optString(i, "");
            if (raw != null) {
                String norm = raw.trim().toLowerCase(Locale.ROOT);
                if (!norm.isEmpty()) dst.add(norm);
            }
        }
    }

    private static void addNormalizedTerms(Set<String> dst, List<String> terms) {
        for (String raw : terms) {
            if (raw == null) continue;
            String norm = raw.trim().toLowerCase(Locale.ROOT);
            if (!norm.isEmpty()) dst.add(norm);
        }
    }

    private void buildAvoidMatchers(Set<String> avoidTerms) {
        avoidSubstrings.clear();
        List<String> wordTerms = new ArrayList<>();
        for (String term : avoidTerms) {
            if (term.isEmpty()) continue;
            if (isLatinLike(term)) {
                wordTerms.add(term);
            } else {
                avoidSubstrings.add(term);
            }
        }
        if (wordTerms.isEmpty()) {
            avoidWordPattern = null;
            return;
        }
        Collections.sort(wordTerms, new Comparator<String>() {
            @Override
            public int compare(String a, String b) {
                return Integer.compare(b.length(), a.length());
            }
        });
        StringBuilder sb = new StringBuilder("(?<![\\p{L}\\p{N}])(?:");
        for (int i = 0; i < wordTerms.size(); i++) {
            if (i > 0) sb.append('|');
            sb.append(Pattern.quote(wordTerms.get(i)));
        }
        sb.append(")(?![\\p{L}\\p{N}])");
        avoidWordPattern = Pattern.compile(sb.toString(), Pattern.CASE_INSENSITIVE | Pattern.UNICODE_CASE);
    }

    private static boolean isLatinLike(String term) {
        boolean hasLetter = false;
        for (int i = 0; i < term.length(); i++) {
            char c = term.charAt(i);
            if (c <= 0x024F || (c >= 0x1E00 && c <= 0x1EFF)) {
                if (Character.isLetter(c)) hasLetter = true;
            } else {
                return false;
            }
        }
        return hasLetter;
    }

    private boolean isDismissLabel(String norm) {
        return !norm.isEmpty() && dismissExact.contains(norm.toLowerCase(Locale.ROOT));
    }

    private boolean isCtaLabel(String norm) {
        return !norm.isEmpty() && ctaExact.contains(norm.toLowerCase(Locale.ROOT));
    }

    private boolean isAvoidText(String raw) {
        if (raw == null || raw.isEmpty()) return false;
        if (avoidWordPattern != null && avoidWordPattern.matcher(raw).find()) {
            return true;
        }
        if (avoidSubstrings.isEmpty()) return false;
        String lower = raw.toLowerCase(Locale.ROOT);
        for (String sub : avoidSubstrings) {
            if (lower.contains(sub)) return true;
        }
        return false;
    }

    // Must be called with this locked.
    private void ensureLoaded() {
        if (loaded) return;
        long now = android.os.SystemClock.elapsedRealtime();
        if (loadFailedAtMs != 0 && now - loadFailedAtMs < LOAD_RETRY_COOLDOWN_MS) return;
        if (context == null) return;
        OrtSession.SessionOptions opts = null;
        try {
            AssetManager assets = context.getAssets();
            env = OrtEnvironment.getEnvironment();
            opts = new OrtSession.SessionOptions();
            opts.setIntraOpNumThreads(2);
            // Load det and rec sequentially and release each byte[] before reading the
            // next model so peak Java heap does not hold both ONNX binaries at once.
            byte[] detBytes = readAsset(assets, "vision/ch_PP-OCRv3_det_infer.onnx");
            detSession = env.createSession(detBytes, opts);
            detBytes = null;
            byte[] recBytes = readAsset(assets, "vision/ch_PP-OCRv3_rec_infer.onnx");
            recSession = env.createSession(recBytes, opts);
            recBytes = null;
            dict = readDict(assets, "vision/ppocr_keys_v1.txt");
            loaded = true;
            loadFailedAtMs = 0;
            Log.i(TAG, "Loaded on-device PP-OCRv3 ONNX models (" + dict.size() + " chars) in "
                    + (android.os.SystemClock.elapsedRealtime() - now) + " ms");
        } catch (Throwable err) {
            Log.w(TAG, "ONNX OCR unavailable; falling back to CornerCV/CanvasCV (retry in 30s): " + err);
            closeSessions();
            loaded = false;
            loadFailedAtMs = now;
        } finally {
            // Sessions keep their own copy of the options; release the native handle.
            if (opts != null) {
                try { opts.close(); } catch (Throwable ignored) {}
            }
        }
    }

    synchronized boolean isLoaded() {
        return loaded;
    }

    /** Unloads the ONNX sessions and dictionary. Safe to call repeatedly. */
    synchronized void release() {
        if (!loaded && detSession == null && recSession == null) return;
        closeSessions();
        dict = Collections.emptyList();
        loaded = false;
        Log.i(TAG, "Released on-device PP-OCRv3 ONNX models");
    }

    /** Releases the models when they have not been used for idleMs. */
    synchronized boolean releaseIfIdle(long idleMs) {
        if (!loaded) return false;
        if (android.os.SystemClock.elapsedRealtime() - lastUsedMs < idleMs) return false;
        release();
        return true;
    }

    synchronized void close() {
        release();
    }

    private void closeSessions() {
        if (detSession != null) {
            try { detSession.close(); } catch (Throwable ignored) {}
            detSession = null;
        }
        if (recSession != null) {
            try { recSession.close(); } catch (Throwable ignored) {}
            recSession = null;
        }
    }

    synchronized JSONObject locate(Bitmap bitmap, String intent) throws Exception {
        long t0 = System.nanoTime();
        List<Target> targets = new ArrayList<>();
        if (bitmap != null && bitmap.getWidth() >= 300 && bitmap.getHeight() >= 500) {
            int w = bitmap.getWidth();
            int h = bitmap.getHeight();
            // Corner icons are pure pixel geometry. A hit is enough for both
            // dismiss and primary-CTA fallback, so the ONNX models stay unloaded.
            List<Target> corners = detectCornerIcons(bitmap);
            boolean recognizeText = needsTextRecognition(intent, corners.size());
            List<OcrBox> ocrItems = Collections.emptyList();
            if (recognizeText) {
                ensureLexiconLoaded();
                ensureLoaded();
                ocrItems = runOcr(bitmap);
            }

            List<OcrBox> avoidBoxes = new ArrayList<>();
            int bottomBannerY = h;
            for (OcrBox it : ocrItems) {
                String norm = normalizeOcrText(it.text);
                if (isDismissLabel(norm)) {
                    continue;
                }
                if (isAvoidText(it.text)) {
                    avoidBoxes.add(it);
                    if (it.y > (h * 86) / 100) {
                        bottomBannerY = Math.min(bottomBannerY, it.y0 - 10);
                    }
                }
            }

            if ("dismiss_ad".equals(intent)) {
                for (OcrBox it : ocrItems) {
                    String norm = normalizeOcrText(it.text);
                    if (isDismissLabel(norm)) {
                        targets.add(new Target(it.x, it.y, it.w, it.h, Math.min(0.95f, it.conf + 0.10f), it.text, "ocr_dismiss"));
                    }
                }
                for (Target c : corners) {
                    if (!overlapsAvoid(c.x, c.y, avoidBoxes)) {
                        targets.add(c);
                    }
                }
            } else {
                boolean promoWall = avoidBoxes.size() >= 3;
                if (promoWall) {
                    for (Target c : corners) {
                        if ("top_right_corner_icon".equals(c.label) && !overlapsAvoid(c.x, c.y, avoidBoxes)) {
                            targets.add(new Target(c.x, c.y, c.width, c.height, 0.94f, c.label, c.kind));
                        }
                    }
                }
                for (OcrBox it : ocrItems) {
                    String norm = normalizeOcrText(it.text);
                    if (norm.isEmpty() || it.y >= (h * 96) / 100) {
                        continue;
                    }
                    if (isDismissLabel(norm)) {
                        targets.add(new Target(it.x, it.y, it.w, it.h, Math.min(0.88f, it.conf + 0.05f), it.text, "ocr_dismiss"));
                    } else if (isCtaLabel(norm) && !isAvoidText(it.text)) {
                        targets.add(new Target(it.x, it.y, it.w, it.h, Math.min(0.92f, it.conf + 0.08f), it.text, "ocr_cta"));
                    }
                }
                if (!promoWall) {
                    for (Target c : corners) {
                        if (!overlapsAvoid(c.x, c.y, avoidBoxes)) {
                            targets.add(c);
                        }
                    }
                }
                if (targets.isEmpty() && !"canvas_play".equals(intent)) {
                    for (OcrBox it : ocrItems) {
                        String norm = normalizeOcrText(it.text);
                        if (norm.length() >= 2 && norm.length() <= 12 && it.conf >= 0.70f &&
                                it.y >= (h * 15) / 100 && it.y <= (h * 90) / 100 &&
                                !isAvoidText(it.text) && !overlapsAvoid(it.x, it.y, avoidBoxes)) {
                            targets.add(new Target(it.x, it.y, it.w, it.h, Math.min(0.68f, it.conf * 0.75f), it.text, "ocr_text_fallback"));
                        }
                    }
                }
                if (targets.isEmpty() || "canvas_play".equals(intent)) {
                    targets.addAll(detectCanvasObjects(bitmap, bottomBannerY));
                }
            }

            Collections.sort(targets, new Comparator<Target>() {
                @Override
                public int compare(Target a, Target b) {
                    return Float.compare(b.confidence, a.confidence);
                }
            });
            int limit = "dismiss_ad".equals(intent) ? 4 : 6;
            if (targets.size() > limit) {
                targets = targets.subList(0, limit);
            }
            if (recognizeText && loaded) {
                lastUsedMs = android.os.SystemClock.elapsedRealtime();
            }
        }
        JSONArray arr = new JSONArray();
        for (Target t : targets) {
            arr.put(t.toJson());
        }
        JSONObject out = new JSONObject();
        out.put("targets", arr);
        long elapsedMs = (System.nanoTime() - t0) / 1_000_000L;
        out.put("elapsedMs", elapsedMs);
        out.put("ocrReady", detSession != null && recSession != null);
        Log.i(TAG, "locate intent=" + intent + " targets=" + targets.size() + " elapsedMs=" + elapsedMs);
        return out;
    }

    /**
     * OCR runs whenever:
     * - no corner icon was found (cornerCount <= 0),
     * - canvas_play or primary_cta needs text CTA / bottom-banner avoidance, or
     * - dismiss_ad found multiple ambiguous corners (>= 2) and needs avoidBoxes
     *   disambiguation so Install badges are not tapped as close icons.
     * Only a single unambiguous corner icon on dismiss_ad skips OCR.
     */
    static boolean needsTextRecognition(String intent, int cornerCount) {
        if ("dismiss_ad".equals(intent)) {
            return cornerCount != 1;
        }
        return true;
    }

    static String normalizeOcrText(String raw) {
        if (raw == null) {
            return "";
        }
        String s = raw.trim();
        if (s.isEmpty()) {
            return "";
        }
        s = COUNTDOWN_STRIP_RE.matcher(s).replaceAll(" ");
        s = DECORATION_STRIP_RE.matcher(s).replaceAll(" ");
        return s.replaceAll("\\s+", " ").trim();
    }

    private static boolean overlapsAvoid(int x, int y, List<OcrBox> avoidBoxes) {
        for (OcrBox ab : avoidBoxes) {
            if (Math.abs(x - ab.x) < Math.max(80, ab.w) && Math.abs(y - ab.y) < Math.max(60, ab.h)) {
                return true;
            }
        }
        return false;
    }

    private List<OcrBox> runOcr(Bitmap bitmap) {
        if (detSession == null || recSession == null || env == null || dict.isEmpty()) {
            return Collections.emptyList();
        }
        List<OcrBox> results = new ArrayList<>();
        Bitmap scaled = null;
        try {
            int origW = bitmap.getWidth();
            int origH = bitmap.getHeight();
            float scale = Math.min(1.0f, 640.0f / Math.max(origW, origH));
            int detW = Math.max(32, ((int) (origW * scale) / 32) * 32);
            int detH = Math.max(32, ((int) (origH * scale) / 32) * 32);
            scaled = Bitmap.createScaledBitmap(bitmap, detW, detH, true);
            int[] pixels = new int[detW * detH];
            scaled.getPixels(pixels, 0, detW, 0, 0, detW, detH);

            float[] input = new float[3 * detH * detW];
            int plane = detH * detW;
            final float[] mean = {0.485f, 0.456f, 0.406f};
            final float[] std = {0.229f, 0.224f, 0.225f};
            for (int i = 0; i < plane; i++) {
                int p = pixels[i];
                float r = ((p >> 16) & 0xFF) / 255.0f;
                float g = ((p >> 8) & 0xFF) / 255.0f;
                float b = (p & 0xFF) / 255.0f;
                input[i] = (r - mean[0]) / std[0];
                input[plane + i] = (g - mean[1]) / std[1];
                input[2 * plane + i] = (b - mean[2]) / std[2];
            }

            List<int[]> boxes;
            try (OnnxTensor tensor = OnnxTensor.createTensor(env, FloatBuffer.wrap(input), new long[]{1, 3, detH, detW});
                 OrtSession.Result detRes = detSession.run(Collections.singletonMap(detSession.getInputNames().iterator().next(), tensor))) {
                float[][][][] prob = (float[][][][]) detRes.get(0).getValue();
                boxes = extractTextBoxes(prob[0][0], detW, detH, origW, origH);
            }

            long ocrDeadlineMs = android.os.SystemClock.elapsedRealtime() + OCR_TIME_BUDGET_MS;
            int maxBoxes = Math.min(MAX_REC_BOXES, boxes.size());
            for (int i = 0; i < maxBoxes; i++) {
                if (i > 0 && android.os.SystemClock.elapsedRealtime() >= ocrDeadlineMs) {
                    Log.i(TAG, "PP-OCR time budget reached after " + i + "/" + boxes.size() + " boxes");
                    break;
                }
                int[] b = boxes.get(i);
                OcrBox rec = recognizeCrop(bitmap, b[0], b[1], b[2], b[3]);
                if (rec != null && !rec.text.isEmpty() && rec.conf >= 0.45f) {
                    results.add(rec);
                }
            }
        } catch (Throwable err) {
            Log.w(TAG, "PP-OCR inference error: " + err);
        } finally {
            if (scaled != null && scaled != bitmap) {
                scaled.recycle();
            }
        }
        return results;
    }

    private static final class IntQueue {
        private int[] data;
        private int head;
        private int tail;

        IntQueue(int initialCapacity) {
            this.data = new int[Math.max(64, initialCapacity)];
        }

        void reset() {
            head = 0;
            tail = 0;
        }

        boolean isEmpty() {
            return head >= tail;
        }

        void add(int value) {
            if (tail >= data.length) {
                if (head > 0) {
                    int remaining = tail - head;
                    System.arraycopy(data, head, data, 0, remaining);
                    head = 0;
                    tail = remaining;
                }
                if (tail >= data.length) {
                    data = Arrays.copyOf(data, data.length * 2);
                }
            }
            data[tail++] = value;
        }

        int poll() {
            return data[head++];
        }
    }

    private static List<int[]> extractTextBoxes(float[][] prob, int detW, int detH, int origW, int origH) {
        byte[] mask = new byte[detW * detH];
        boolean anyPositive = false;
        for (int y = 0; y < detH; y++) {
            float[] row = prob[y];
            int off = y * detW;
            for (int x = 0; x < detW; x++) {
                if (row[x] > 0.30f) {
                    mask[off + x] = 1;
                    anyPositive = true;
                }
            }
        }
        if (!anyPositive) {
            return Collections.emptyList();
        }
        boolean[] visited = new boolean[detW * detH];
        IntQueue queue = new IntQueue(1024);
        List<int[]> out = new ArrayList<>();
        float sx = (float) origW / detW;
        float sy = (float) origH / detH;
        for (int y = 0; y < detH; y++) {
            for (int x = 0; x < detW; x++) {
                int idx = y * detW + x;
                if (mask[idx] == 0 || visited[idx]) continue;
                visited[idx] = true;
                queue.reset();
                queue.add(idx);
                int minX = x, maxX = x, minY = y, maxY = y, count = 0;
                while (!queue.isEmpty()) {
                    int cur = queue.poll();
                    count++;
                    int cx = cur % detW, cy = cur / detW;
                    if (cx < minX) minX = cx;
                    if (cx > maxX) maxX = cx;
                    if (cy < minY) minY = cy;
                    if (cy > maxY) maxY = cy;
                    if (cx > 0 && mask[cur - 1] != 0 && !visited[cur - 1]) { visited[cur - 1] = true; queue.add(cur - 1); }
                    if (cx + 1 < detW && mask[cur + 1] != 0 && !visited[cur + 1]) { visited[cur + 1] = true; queue.add(cur + 1); }
                    if (cy > 0 && mask[cur - detW] != 0 && !visited[cur - detW]) { visited[cur - detW] = true; queue.add(cur - detW); }
                    if (cy + 1 < detH && mask[cur + detW] != 0 && !visited[cur + detW]) { visited[cur + detW] = true; queue.add(cur + detW); }
                }
                int bw = maxX - minX + 1, bh = maxY - minY + 1;
                if (bw < 4 || bh < 3 || count < 10) continue;
                int padX = Math.max(2, (int) (bh * 0.45f));
                int padY = Math.max(2, (int) (bh * 0.35f));
                int x0 = Math.max(0, (int) ((minX - padX) * sx));
                int y0 = Math.max(0, (int) ((minY - padY) * sy));
                int x1 = Math.min(origW, (int) ((maxX + padX + 1) * sx));
                int y1 = Math.min(origH, (int) ((maxY + padY + 1) * sy));
                if (x1 - x0 >= 12 && y1 - y0 >= 10) {
                    out.add(new int[]{x0, y0, x1, y1});
                }
            }
        }
        // Prioritize top dismiss band (y < 20%) and bottom CTA band (y > 80%)
        // ahead of middle-screen copy so MAX_REC_BOXES / OCR_TIME_BUDGET_MS
        // never truncates bottom START/PLAY buttons on dense promo walls.
        final int topCutoff = (origH * 20) / 100;
        final int bottomCutoff = (origH * 80) / 100;
        Collections.sort(out, new Comparator<int[]>() {
            @Override
            public int compare(int[] a, int[] b) {
                int cyA = (a[1] + a[3]) / 2;
                int cyB = (b[1] + b[3]) / 2;
                int bandA = (cyA < topCutoff) ? 0 : (cyA > bottomCutoff ? 1 : 2);
                int bandB = (cyB < topCutoff) ? 0 : (cyB > bottomCutoff ? 1 : 2);
                if (bandA != bandB) {
                    return Integer.compare(bandA, bandB);
                }
                return Integer.compare(a[1], b[1]);
            }
        });
        return out;
    }

    private OcrBox recognizeCrop(Bitmap src, int x0, int y0, int x1, int y1) {
        Bitmap crop = null;
        Bitmap resized = null;
        try {
            int cw = x1 - x0, ch = y1 - y0;
            crop = Bitmap.createBitmap(src, x0, y0, cw, ch);
            int recH = 48;
            int recW = Math.min(320, Math.max(48, Math.round(recH * ((float) cw / Math.max(1, ch)))));
            resized = Bitmap.createScaledBitmap(crop, recW, recH, true);
            int[] pixels = new int[recW * recH];
            resized.getPixels(pixels, 0, recW, 0, 0, recW, recH);
            float[] input = new float[3 * recH * recW];
            int plane = recH * recW;
            for (int i = 0; i < plane; i++) {
                int p = pixels[i];
                input[i] = (((p >> 16) & 0xFF) / 255.0f - 0.5f) / 0.5f;
                input[plane + i] = (((p >> 8) & 0xFF) / 255.0f - 0.5f) / 0.5f;
                input[2 * plane + i] = ((p & 0xFF) / 255.0f - 0.5f) / 0.5f;
            }
            try (OnnxTensor tensor = OnnxTensor.createTensor(env, FloatBuffer.wrap(input), new long[]{1, 3, recH, recW});
                 OrtSession.Result res = recSession.run(Collections.singletonMap(recSession.getInputNames().iterator().next(), tensor))) {
                float[][][] logits = (float[][][]) res.get(0).getValue();
                float[][] seq = logits[0];
                StringBuilder sb = new StringBuilder();
                int prevIdx = -1;
                float probSum = 0f;
                int probCount = 0;
                for (float[] step : seq) {
                    int bestIdx = 0;
                    float bestVal = step[0];
                    for (int c = 1; c < step.length; c++) {
                        if (step[c] > bestVal) {
                            bestVal = step[c];
                            bestIdx = c;
                        }
                    }
                    if (bestIdx > 0 && bestIdx != prevIdx) {
                        int dictIdx = bestIdx - 1;
                        if (dictIdx < dict.size()) {
                            sb.append(dict.get(dictIdx));
                        } else if (dictIdx == dict.size()) {
                            sb.append(' ');
                        }
                        probSum += Math.max(0f, Math.min(1f, bestVal));
                        probCount++;
                    }
                    prevIdx = bestIdx;
                }
                String text = sb.toString().trim();
                float conf = probCount > 0 ? (probSum / probCount) : 0f;
                return new OcrBox(text, conf, x0, y0, x1, y1);
            }
        } catch (Throwable ignored) {
            return null;
        } finally {
            if (resized != null && resized != crop) resized.recycle();
            if (crop != null) crop.recycle();
        }
    }

    private static List<Target> detectCornerIcons(Bitmap bitmap) {
        int w = bitmap.getWidth(), h = bitmap.getHeight();
        int ds = Math.max(1, w / 540);
        int sw = w / ds;
        int sh = Math.max(16, ((h * 16) / 100) / ds);
        int maxRows = Math.min(sh, (h + ds - 1) / ds);
        int[] rowPixels = new int[w];
        byte[] gray = new byte[sw * maxRows];
        for (int y = 0; y < maxRows; y++) {
            int sy = y * ds;
            if (sy >= h) break;
            bitmap.getPixels(rowPixels, 0, w, 0, sy, w, 1);
            int dstOff = y * sw;
            for (int x = 0; x < sw; x++) {
                int p = rowPixels[x * ds];
                int lum = (299 * ((p >> 16) & 0xFF) + 587 * ((p >> 8) & 0xFF) + 114 * (p & 0xFF)) / 1000;
                gray[dstOff + x] = (byte) lum;
            }
        }
        sh = maxRows;

        int minIcon = Math.max(10, (sw * 25) / 1000);
        int maxIcon = Math.max(24, (sw * 14) / 100);
        List<Target> out = new ArrayList<>();
        IntQueue queue = new IntQueue(512);
        int[][] rois = {
                {(sw * 78) / 100, sw, 1},
                {0, (sw * 22) / 100, 0}
        };
        for (int[] roi : rois) {
            int x0 = roi[0], x1 = roi[1], isRight = roi[2];
            int rw = x1 - x0;
            if (rw < 16) continue;
            byte[] edge = new byte[rw * sh];
            boolean anyEdge = false;
            for (int y = 1; y < sh - 1; y++) {
                for (int x = 1; x < rw - 1; x++) {
                    int gx = Math.abs((gray[y * sw + x0 + x + 1] & 0xFF) - (gray[y * sw + x0 + x - 1] & 0xFF));
                    int gy = Math.abs((gray[(y + 1) * sw + x0 + x] & 0xFF) - (gray[(y - 1) * sw + x0 + x] & 0xFF));
                    if (gx + gy >= 55) {
                        edge[y * rw + x] = 1;
                        anyEdge = true;
                    }
                }
            }
            if (!anyEdge) continue;
            edge = dilate(edge, rw, sh, 2);
            boolean[] visited = new boolean[rw * sh];
            int bestScore = -1;
            Target best = null;
            for (int y = 0; y < sh; y++) {
                for (int x = 0; x < rw; x++) {
                    int idx = y * rw + x;
                    if (edge[idx] == 0 || visited[idx]) continue;
                    visited[idx] = true;
                    queue.reset();
                    queue.add(idx);
                    int minX = x, maxX = x, minY = y, maxY = y, cnt = 0;
                    while (!queue.isEmpty()) {
                        int cur = queue.poll();
                        cnt++;
                        int cx = cur % rw, cy = cur / rw;
                        if (cx < minX) minX = cx;
                        if (cx > maxX) maxX = cx;
                        if (cy < minY) minY = cy;
                        if (cy > maxY) maxY = cy;
                        if (cx > 0 && edge[cur - 1] != 0 && !visited[cur - 1]) { visited[cur - 1] = true; queue.add(cur - 1); }
                        if (cx + 1 < rw && edge[cur + 1] != 0 && !visited[cur + 1]) { visited[cur + 1] = true; queue.add(cur + 1); }
                        if (cy > 0 && edge[cur - rw] != 0 && !visited[cur - rw]) { visited[cur - rw] = true; queue.add(cur - rw); }
                        if (cy + 1 < sh && edge[cur + rw] != 0 && !visited[cur + rw]) { visited[cur + rw] = true; queue.add(cur + rw); }
                    }
                    int bw = maxX - minX + 1, bh = maxY - minY + 1;
                    if (bw < minIcon || bh < minIcon || bw > maxIcon || bh > maxIcon) continue;
                    if (bw * 100 < bh * 55 || bw * 100 > bh * 185 || cnt < (bw * bh) / 8) continue;
                    int fullX = (x0 + (minX + maxX) / 2) * ds;
                    int fullY = ((minY + maxY) / 2) * ds;
                    int edgeDist = fullY + (isRight == 1 ? (w - fullX) : fullX);
                    int score = 10000 - edgeDist;
                    if (score > bestScore) {
                        bestScore = score;
                        best = new Target(fullX, fullY, bw * ds, bh * ds, 0.78f,
                                isRight == 1 ? "top_right_corner_icon" : "top_left_corner_icon", "corner_icon");
                    }
                }
            }
            if (best != null) out.add(best);
        }
        return out;
    }

    private static List<Target> detectCanvasObjects(Bitmap bitmap, int avoidYMin) {
        int w = bitmap.getWidth(), h = bitmap.getHeight();
        int yTop = (h * 14) / 100;
        int yBot = Math.min((h * 86) / 100, avoidYMin);
        if (yBot - yTop < 80) return Collections.emptyList();
        int ds = Math.max(2, w / 360);
        int xStart = (w * 6) / 100, xEnd = (w * 94) / 100;
        int sw = (xEnd - xStart) / ds;
        int sh = (yBot - yTop) / ds;
        if (sw < 32 || sh < 32) return Collections.emptyList();

        int rowW = xEnd - xStart;
        int[] rowPixels = new int[rowW];
        byte[] gray = new byte[sw * sh];
        for (int y = 0; y < sh; y++) {
            int sy = yTop + y * ds;
            if (sy >= yBot) break;
            bitmap.getPixels(rowPixels, 0, rowW, xStart, sy, rowW, 1);
            int dstOff = y * sw;
            for (int x = 0; x < sw; x++) {
                int p = rowPixels[x * ds];
                gray[dstOff + x] = (byte) ((299 * ((p >> 16) & 0xFF) + 587 * ((p >> 8) & 0xFF) + 114 * (p & 0xFF)) / 1000);
            }
        }
        byte[] edge = new byte[sw * sh];
        boolean anyEdge = false;
        for (int y = 1; y < sh - 1; y++) {
            for (int x = 1; x < sw - 1; x++) {
                int gx = Math.abs((gray[y * sw + x + 1] & 0xFF) - (gray[y * sw + x - 1] & 0xFF));
                int gy = Math.abs((gray[(y + 1) * sw + x] & 0xFF) - (gray[(y - 1) * sw + x] & 0xFF));
                if (gx + gy >= 50) {
                    edge[y * sw + x] = 1;
                    anyEdge = true;
                }
            }
        }
        if (!anyEdge) return Collections.emptyList();
        edge = dilate(edge, sw, sh, 2);
        boolean[] visited = new boolean[sw * sh];
        IntQueue queue = new IntQueue(1024);
        List<int[]> blobs = new ArrayList<>();
        int totalArea = sw * sh;
        for (int y = 0; y < sh; y++) {
            for (int x = 0; x < sw; x++) {
                int idx = y * sw + x;
                if (edge[idx] == 0 || visited[idx]) continue;
                visited[idx] = true;
                queue.reset();
                queue.add(idx);
                int minX = x, maxX = x, minY = y, maxY = y;
                while (!queue.isEmpty()) {
                    int cur = queue.poll();
                    int cx = cur % sw, cy = cur / sw;
                    if (cx < minX) minX = cx;
                    if (cx > maxX) maxX = cx;
                    if (cy < minY) minY = cy;
                    if (cy > maxY) maxY = cy;
                    if (cx > 0 && edge[cur - 1] != 0 && !visited[cur - 1]) { visited[cur - 1] = true; queue.add(cur - 1); }
                    if (cx + 1 < sw && edge[cur + 1] != 0 && !visited[cur + 1]) { visited[cur + 1] = true; queue.add(cur + 1); }
                    if (cy > 0 && edge[cur - sw] != 0 && !visited[cur - sw]) { visited[cur - sw] = true; queue.add(cur - sw); }
                    if (cy + 1 < sh && edge[cur + sw] != 0 && !visited[cur + sw]) { visited[cur + sw] = true; queue.add(cur + sw); }
                }
                int bw = maxX - minX + 1, bh = maxY - minY + 1;
                int area = bw * bh;
                if (area < (totalArea * 8) / 1000 || area > (totalArea * 35) / 100) continue;
                int fullX = xStart + ((minX + maxX) / 2) * ds;
                int fullY = yTop + ((minY + maxY) / 2) * ds;
                blobs.add(new int[]{area, fullX, fullY, bw * ds, bh * ds});
            }
        }
        Collections.sort(blobs, new Comparator<int[]>() {
            @Override
            public int compare(int[] a, int[] b) {
                return Integer.compare(b[0], a[0]);
            }
        });
        List<Target> out = new ArrayList<>();
        int lim = Math.min(6, blobs.size());
        for (int i = 0; i < lim; i++) {
            int[] b = blobs.get(i);
            out.add(new Target(b[1], b[2], b[3], b[4], 0.62f, "canvas_object", "canvas_object"));
        }
        return out;
    }

    private static byte[] dilate(byte[] src, int w, int h, int passes) {
        byte[] cur = src;
        for (int p = 0; p < passes; p++) {
            byte[] next = new byte[cur.length];
            for (int y = 0; y < h; y++) {
                for (int x = 0; x < w; x++) {
                    if (cur[y * w + x] != 0) {
                        for (int dy = -1; dy <= 1; dy++) {
                            int ny = y + dy;
                            if (ny < 0 || ny >= h) continue;
                            for (int dx = -1; dx <= 1; dx++) {
                                int nx = x + dx;
                                if (nx >= 0 && nx < w) next[ny * w + nx] = 1;
                            }
                        }
                    }
                }
            }
            cur = next;
        }
        return cur;
    }

    private static byte[] readAsset(AssetManager assets, String path) throws IOException {
        try (InputStream in = assets.open(path); ByteArrayOutputStream out = new ByteArrayOutputStream()) {
            byte[] buf = new byte[16384];
            int n;
            while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
            return out.toByteArray();
        }
    }

    private static byte[] readFile(File file) throws IOException {
        try (InputStream in = new FileInputStream(file); ByteArrayOutputStream out = new ByteArrayOutputStream()) {
            byte[] buf = new byte[16384];
            int n;
            while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
            return out.toByteArray();
        }
    }

    private static List<String> readDict(AssetManager assets, String path) throws IOException {
        List<String> lines = new ArrayList<>(6650);
        try (BufferedReader br = new BufferedReader(new InputStreamReader(assets.open(path), StandardCharsets.UTF_8))) {
            String line;
            while ((line = br.readLine()) != null) {
                lines.add(line);
            }
        }
        return lines;
    }
}
