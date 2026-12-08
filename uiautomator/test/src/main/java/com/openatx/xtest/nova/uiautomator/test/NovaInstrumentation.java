package com.openatx.xtest.nova.uiautomator.test;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.Activity;
import android.app.Instrumentation;
import android.app.UiAutomation;
import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.Rect;
import android.graphics.Region;
import android.graphics.RegionIterator;
import android.hardware.display.DisplayManager;
import android.os.Build;
import android.os.Bundle;
import android.os.SystemClock;
import android.util.Log;
import android.util.Xml;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import android.view.Display;
import android.view.InputDevice;
import android.view.KeyEvent;
import android.view.MotionEvent;

import org.xmlpull.v1.XmlSerializer;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.io.OutputStreamWriter;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Locale;
import java.security.SecureRandom;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

public final class NovaInstrumentation extends Instrumentation {
    private static final String TAG = "NovaUiAutomator";
    private static final int MAX_HIERARCHY_BYTES = 16 * 1024 * 1024;
    private static final int MAX_HIERARCHY_NODES = 32768;
    private static final int MAX_HIERARCHY_DEPTH = 128;
    private static final int MAX_HEADER_LINES = 100;
    private volatile boolean running = true;
    private String token;
    private int port;
    private long idleTimeoutMillis;
    private long startedAtMillis;
    private long lastRequestMillis;
    private long requests;
    private long failures;
    private String lastFailure = "";
    private UiAutomation automation;
    private BridgeUnavailable bridgeFailure;
    private long lastGetWindowsMicros;
    private long lastGetRootsMicros;
    private long lastWriteNodesMicros;
    private long lastReadAttributesMicros;
    private long lastGetChildrenMicros;
    private long lastFinalizeMicros;
    private long lastHierarchyMicros;
    private int lastHierarchyNodes;
    private Mac rangeToken;
    private String lexiconPath;
    private volatile OnDeviceVisionEngine visionEngine;
    private static final long VISION_IDLE_RELEASE_MS = 20_000L;

    private synchronized OnDeviceVisionEngine visionEngine() {
        if (visionEngine == null) {
            visionEngine = new OnDeviceVisionEngine(getContext(), lexiconPath);
        }
        return visionEngine;
    }

    private void releaseVisionIfIdle() {
        OnDeviceVisionEngine engine = visionEngine;
        if (engine != null) {
            engine.releaseIfIdle(VISION_IDLE_RELEASE_MS);
        }
    }

    @Override
    public void onCreate(Bundle arguments) {
        super.onCreate(arguments);
        token = arguments == null ? null : arguments.getString("token");
        if (token == null || token.length() < 32) {
            throw new IllegalArgumentException("a random token of at least 32 characters is required");
        }
        port = parseInt(arguments.getString("port", "9009"), 9009, 1024, 65535);
        idleTimeoutMillis = parseLong(arguments.getString("idleTimeoutMillis", "10800000"), 10800000L, 1000L, 86400000L);
        lexiconPath = arguments.getString("lexiconPath");
        startedAtMillis = System.currentTimeMillis();
        lastRequestMillis = SystemClock.elapsedRealtime();
        start();
    }

    @Override
    public void onStart() {
        try {
            // Connect before accepting requests so health polling cannot interrupt the handshake.
            try {
                automation = getUiAutomation();
                requireBridge();
                AccessibilityServiceInfo info = automation.getServiceInfo();
                int windowFlags = AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS;
                if ((info.flags & windowFlags) != windowFlags) {
                    info.flags |= windowFlags;
                    automation.setServiceInfo(info);
                }
            } catch (RuntimeException error) {
                bridgeFailure = error instanceof BridgeUnavailable ? (BridgeUnavailable) error : new BridgeUnavailable(error);
                Log.w(TAG, "Accessibility bridge unavailable at startup", error);
            }
            serve();
        } catch (Throwable error) {
            Log.e(TAG, "nova server stopped", error);
        } finally {
            closeVisionEngine();
            finish(Activity.RESULT_OK, new Bundle());
        }
    }

    private static final class BridgeUnavailable extends IllegalStateException {
        BridgeUnavailable(Throwable cause) {
            super("UiAutomation accessibility bridge unavailable: " + cause, cause);
        }
    }

    private UiAutomation requireBridge() {
        if (bridgeFailure != null) throw bridgeFailure;
        try {
            if (automation == null || automation.getServiceInfo() == null) {
                throw new IllegalStateException("UiAutomation has no accessibility service connection");
            }
        } catch (RuntimeException error) {
            throw new BridgeUnavailable(error);
        }
        return automation;
    }

    private void closeVisionEngine() {
        OnDeviceVisionEngine engine;
        synchronized (this) {
            engine = visionEngine;
            visionEngine = null;
        }
        if (engine != null) {
            engine.close();
        }
    }

    @Override
    public void onDestroy() {
        running = false;
        closeVisionEngine();
        super.onDestroy();
    }

    private void serve() throws IOException {
        try (ServerSocket server = new ServerSocket()) {
            server.setReuseAddress(true);
            // Agent currently uses an explicit IPv4 loopback endpoint. Binding
            // getLoopbackAddress() may select ::1 on Android and make 127.0.0.1
            // connections fail even though adb forwarding can still reach it.
            server.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), port), 16);
            server.setSoTimeout(1000);
            while (running) {
                // Idle models are unloaded even if the Agent never sends an
                // explicit release (crash, adb kill, long-lived instrumentation).
                releaseVisionIfIdle();
                if (SystemClock.elapsedRealtime() - lastRequestMillis >= idleTimeoutMillis) {
                    return;
                }
                try (Socket socket = server.accept()) {
                    socket.setSoTimeout(15000);
                    handle(socket);
                } catch (SocketTimeoutException ignored) {
                    // Periodically check the owner-controlled idle deadline.
                } catch (Throwable requestError) {
                    failures++;
                    lastFailure = requestError.toString();
                    Log.e(TAG, "request failed", requestError);
                }
            }
        }
    }

    private void handle(Socket socket) throws Exception {
        BufferedReader reader = new BufferedReader(new InputStreamReader(socket.getInputStream(), StandardCharsets.US_ASCII));
        String requestLine = reader.readLine();
        if (requestLine == null || requestLine.length() > 4096) {
            respond(socket.getOutputStream(), 400, "application/json", "{\"error\":\"invalid request\"}");
            return;
        }
        String authorization = "";
        int contentLength = 0;
		boolean headersComplete = false;
        for (int i = 0; i < MAX_HEADER_LINES; i++) {
            String line = reader.readLine();
            if (line == null || line.isEmpty()) {
				headersComplete = true;
                break;
            }
            if (line.length() > 8192) {
                respond(socket.getOutputStream(), 431, "application/json", "{\"error\":\"headers too large\"}");
                return;
            }
            int colon = line.indexOf(':');
            if (colon > 0) {
                String headerName = line.substring(0, colon).trim().toLowerCase(Locale.ROOT);
                String headerVal = line.substring(colon + 1).trim();
                if ("authorization".equals(headerName)) {
                    authorization = headerVal;
                } else if ("content-length".equals(headerName)) {
                    contentLength = parseInt(headerVal, 0, 0, 8192);
                }
            }
        }
		if (!headersComplete) {
			respond(socket.getOutputStream(), 431, "application/json", "{\"error\":\"too many headers\"}");
			return;
		}
        if (!("Bearer " + token).equals(authorization)) {
            respond(socket.getOutputStream(), 401, "application/json", "{\"error\":\"unauthorized\"}");
            return;
        }
        String[] requestParts = requestLine.split(" ");
        if (requestParts.length != 3) {
            respond(socket.getOutputStream(), 400, "application/json", "{\"error\":\"invalid request\"}");
            return;
        }
        String method = requestParts[0];
        String[] pathAndQuery = requestParts[1].split("\\?", 2);
        String path = pathAndQuery[0];
        String query = pathAndQuery.length > 1 ? pathAndQuery[1] : "";
        if ("POST".equals(method) && "/v1/vision/release".equals(path)) {
            lastRequestMillis = SystemClock.elapsedRealtime();
            requests++;
            OnDeviceVisionEngine engine = visionEngine;
            if (engine != null) {
                engine.release();
            }
            respond(socket.getOutputStream(), 200, "application/json", "{\"released\":true}");
            return;
        }
        if ("POST".equals(method) && "/v1/action".equals(path)) {
            lastRequestMillis = SystemClock.elapsedRealtime();
            requests++;
            if (contentLength <= 0 || contentLength > 8192) {
                respond(socket.getOutputStream(), 400, "application/json", "{\"error\":\"invalid action payload\"}");
                return;
            }
            char[] bodyChars = new char[contentLength];
            int readTotal = 0;
            while (readTotal < contentLength) {
                int n = reader.read(bodyChars, readTotal, contentLength - readTotal);
                if (n < 0) break;
                readTotal += n;
            }
            try {
                boolean ok = handleAction(new JSONObject(new String(bodyChars, 0, readTotal)));
                if (ok) {
                    respond(socket.getOutputStream(), 200, "application/json", "{\"ok\":true}");
                } else {
                    respond(socket.getOutputStream(), 422, "application/json", "{\"ok\":false,\"error\":\"action not performed\"}");
                }
            } catch (Exception error) {
                respondUnavailable(socket.getOutputStream(), error);
            }
            return;
        }
        if (!"GET".equals(method)) {
            respond(socket.getOutputStream(), 405, "application/json", "{\"error\":\"method not allowed\"}");
            return;
        }
        lastRequestMillis = SystemClock.elapsedRealtime();
        requests++;
        if ("/health".equals(path)) {
            try {
                requireBridge();
                respond(socket.getOutputStream(), 200, "application/json", "{\"status\":\"ok\",\"service\":\"xtest-nova-uiautomator\"}");
            } catch (BridgeUnavailable error) {
                respondUnavailable(socket.getOutputStream(), error);
            }
        } else if ("/v1/hierarchy".equals(path)) {
            try {
                respondHierarchy(socket.getOutputStream(), hierarchy());
            } catch (Exception error) {
                respondUnavailable(socket.getOutputStream(), error);
            }
        } else if ("/v1/windows".equals(path)) {
            try {
                respond(socket.getOutputStream(), 200, "application/json", windows());
            } catch (Exception error) {
                respondUnavailable(socket.getOutputStream(), error);
            }
        } else if ("/v1/wait-stable".equals(path)) {
            try {
                requireBridge().waitForIdle(500, 5000);
                respond(socket.getOutputStream(), 200, "application/json", "{\"stable\":true}");
            } catch (Exception error) {
                respondUnavailable(socket.getOutputStream(), error);
            }
        } else if ("/v1/vision/locate".equals(path)) {
            Bitmap shot = null;
            try {
                String intent = "primary_cta";
                for (String pair : query.split("&")) {
                    if (pair.startsWith("intent=")) {
                        intent = pair.substring("intent=".length()).trim();
                    }
                }
                shot = requireBridge().takeScreenshot();
                if (shot == null) {
                    respond(socket.getOutputStream(), 503, "application/json", "{\"error\":\"screenshot unavailable\"}");
                    return;
                }
                respond(socket.getOutputStream(), 200, "application/json", visionEngine().locate(shot, intent).toString());
            } catch (Exception error) {
                respondUnavailable(socket.getOutputStream(), error);
            } catch (Throwable fatal) {
                // OOM / UnsatisfiedLinkError in the optional vision path must not
                // kill the accessibility bridge that exploration depends on.
                failures++;
                lastFailure = fatal.toString();
                Log.e(TAG, "vision locate failed", fatal);
                respond(socket.getOutputStream(), 503, "application/json", "{\"error\":\"vision unavailable\"}");
            } finally {
                if (shot != null) {
                    shot.recycle();
                }
            }
        } else if ("/v1/diagnostics".equals(path)) {
            long uptime = System.currentTimeMillis() - startedAtMillis;
            respond(socket.getOutputStream(), 200, "application/json", "{\"requests\":" + requests
                    + ",\"failures\":" + failures + ",\"uptimeMillis\":" + uptime
                    + ",\"lastHierarchyNodes\":" + lastHierarchyNodes
                    + ",\"lastHierarchyMicros\":" + lastHierarchyMicros
                    + ",\"lastGetWindowsMicros\":" + lastGetWindowsMicros
                    + ",\"lastGetRootsMicros\":" + lastGetRootsMicros
                    + ",\"lastWriteNodesMicros\":" + lastWriteNodesMicros
                    + ",\"lastReadAttributesMicros\":" + lastReadAttributesMicros
                    + ",\"lastGetChildrenMicros\":" + lastGetChildrenMicros
                    + ",\"lastFinalizeMicros\":" + lastFinalizeMicros
                    + ",\"visionLoaded\":" + (visionEngine != null && visionEngine.isLoaded())
                    + ",\"lastFailure\":" + JSONObject.quote(lastFailure) + "}");
        } else {
            respond(socket.getOutputStream(), 404, "application/json", "{\"error\":\"not found\"}");
        }
    }

    private boolean handleAction(JSONObject body) throws Exception {
        UiAutomation ui = requireBridge();
        String type = body.optString("type", "");
        if ("tap".equals(type)) {
            float x = (float) body.optDouble("x", -1);
            float y = (float) body.optDouble("y", -1);
            if (!Float.isFinite(x) || !Float.isFinite(y) || x < 0 || y < 0) return false;
            long down = SystemClock.uptimeMillis();
            MotionEvent downEvent = MotionEvent.obtain(down, down, MotionEvent.ACTION_DOWN, x, y, 0);
            downEvent.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            MotionEvent upEvent = MotionEvent.obtain(down, down + 25, MotionEvent.ACTION_UP, x, y, 0);
            upEvent.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            try {
                return ui.injectInputEvent(downEvent, true) && ui.injectInputEvent(upEvent, true);
            } finally {
                downEvent.recycle();
                upEvent.recycle();
            }
        }
        if ("swipe".equals(type)) {
            float x1 = (float) body.optDouble("x", -1);
            float y1 = (float) body.optDouble("y", -1);
            float x2 = (float) body.optDouble("endX", -1);
            float y2 = (float) body.optDouble("endY", -1);
            int durationMs = Math.max(50, Math.min(2000, body.optInt("durationMs", 350)));
            if (!Float.isFinite(x1) || !Float.isFinite(y1) || !Float.isFinite(x2) || !Float.isFinite(y2) ||
                    x1 < 0 || y1 < 0 || x2 < 0 || y2 < 0) return false;
            int steps = Math.max(4, Math.min(20, durationMs / 25));
            long down = SystemClock.uptimeMillis();
            boolean ok;
            MotionEvent ev = MotionEvent.obtain(down, down, MotionEvent.ACTION_DOWN, x1, y1, 0);
            ev.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            try {
                ok = ui.injectInputEvent(ev, true);
            } finally {
                ev.recycle();
            }
            if (!ok) return false;
            long stepSleep = Math.max(5L, durationMs / steps);
            for (int i = 1; i <= steps; i++) {
                SystemClock.sleep(stepSleep);
                float t = (float) i / (float) steps;
                float cx = x1 + (x2 - x1) * t;
                float cy = y1 + (y2 - y1) * t;
                MotionEvent move = MotionEvent.obtain(down, SystemClock.uptimeMillis(), MotionEvent.ACTION_MOVE, cx, cy, 0);
                move.setSource(InputDevice.SOURCE_TOUCHSCREEN);
                try {
                    ok = ui.injectInputEvent(move, true);
                } finally {
                    move.recycle();
                }
                if (!ok) break;
            }
            MotionEvent up = MotionEvent.obtain(down, SystemClock.uptimeMillis(), MotionEvent.ACTION_UP, x2, y2, 0);
            up.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            boolean upOk;
            try {
                upOk = ui.injectInputEvent(up, true);
            } finally {
                up.recycle();
            }
            return ok && upOk;
        }
        if ("key".equals(type)) {
            int keyCode = body.optInt("keyCode", -1);
            if (keyCode <= 0) return false;
            long now = SystemClock.uptimeMillis();
            KeyEvent down = new KeyEvent(now, now, KeyEvent.ACTION_DOWN, keyCode, 0);
            KeyEvent up = new KeyEvent(now, now + 20, KeyEvent.ACTION_UP, keyCode, 0);
            return ui.injectInputEvent(down, true) && ui.injectInputEvent(up, true);
        }
        if ("click_node".equals(type)) {
            int x = body.optInt("x", -1);
            int y = body.optInt("y", -1);
            if (x < 0 || y < 0) return false;
            return clickAccessibleNode(ui, x, y);
        }
        if ("set_text".equals(type)) {
            int x = body.optInt("x", -1);
            int y = body.optInt("y", -1);
            String text = body.optString("text", "");
            if (x < 0 || y < 0) return false;
            return setAccessibleNodeText(ui, x, y, text);
        }
        return false;
    }

    private boolean setAccessibleNodeText(UiAutomation ui, int x, int y, String text) {
        AccessibilityNodeInfo root = ui.getRootInActiveWindow();
        if (root == null) return false;
        AccessibilityNodeInfo[] best = new AccessibilityNodeInfo[1];
        long[] bestArea = new long[]{Long.MAX_VALUE};
        try {
            findEditableAt(root, root, x, y, 0, best, bestArea);
            if (best[0] == null) {
                return false;
            }
            best[0].performAction(AccessibilityNodeInfo.ACTION_FOCUS);
            Bundle args = new Bundle();
            args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
            return best[0].performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args);
        } finally {
            if (best[0] != null && best[0] != root) {
                recycleNodeSafe(best[0]);
            }
            recycleNodeSafe(root);
        }
    }

    private void findEditableAt(AccessibilityNodeInfo root, AccessibilityNodeInfo node, int x, int y, int depth, AccessibilityNodeInfo[] best, long[] bestArea) {
        if (node == null || depth > MAX_HIERARCHY_DEPTH || !node.isVisibleToUser()) return;
        Rect rect = new Rect();
        node.getBoundsInScreen(rect);
        if (!rect.contains(x, y)) return;
        if (node.isEnabled() && isEditableNode(node)) {
            long area = (long) Math.max(1, rect.width()) * (long) Math.max(1, rect.height());
            if (area <= bestArea[0]) {
                AccessibilityNodeInfo prev = best[0];
                bestArea[0] = area;
                best[0] = node;
                if (prev != null && prev != node && prev != root) {
                    recycleNodeSafe(prev);
                }
            }
        }
        int count = node.getChildCount();
        for (int i = 0; i < count; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                try {
                    findEditableAt(root, child, x, y, depth + 1, best, bestArea);
                } finally {
                    if (child != best[0]) {
                        recycleNodeSafe(child);
                    }
                }
            }
        }
    }

    private static boolean isEditableNode(AccessibilityNodeInfo node) {
        if (node.isEditable()) {
            return true;
        }
        CharSequence cls = node.getClassName();
        if (cls != null) {
            String lower = cls.toString().toLowerCase(Locale.ROOT);
            if (lower.contains("edittext") || lower.contains("textinput") || lower.contains("autocompletetextview")) {
                return true;
            }
        }
        for (AccessibilityNodeInfo.AccessibilityAction action : node.getActionList()) {
            if (action != null && action.getId() == AccessibilityNodeInfo.ACTION_SET_TEXT) {
                return true;
            }
        }
        return false;
    }

    private boolean clickAccessibleNode(UiAutomation ui, int x, int y) {
        AccessibilityNodeInfo root = ui.getRootInActiveWindow();
        if (root == null) return false;
        AccessibilityNodeInfo[] best = new AccessibilityNodeInfo[1];
        long[] bestArea = new long[]{Long.MAX_VALUE};
        try {
            findClickableAt(root, root, x, y, 0, best, bestArea);
            if (best[0] != null) {
                return best[0].performAction(AccessibilityNodeInfo.ACTION_CLICK);
            }
            return false;
        } finally {
            if (best[0] != null && best[0] != root) {
                recycleNodeSafe(best[0]);
            }
            recycleNodeSafe(root);
        }
    }

    @SuppressWarnings("deprecation")
    private static void recycleNodeSafe(AccessibilityNodeInfo node) {
        if (node != null && Build.VERSION.SDK_INT < 34) {
            try {
                node.recycle();
            } catch (IllegalStateException ignored) {
            }
        }
    }

    private void findClickableAt(AccessibilityNodeInfo root, AccessibilityNodeInfo node, int x, int y, int depth, AccessibilityNodeInfo[] best, long[] bestArea) {
        if (node == null || depth > MAX_HIERARCHY_DEPTH || !node.isVisibleToUser()) return;
        Rect rect = new Rect();
        node.getBoundsInScreen(rect);
        if (!rect.contains(x, y)) return;
        if (node.isClickable() && node.isEnabled()) {
            long area = (long) Math.max(1, rect.width()) * (long) Math.max(1, rect.height());
            if (area <= bestArea[0]) {
                AccessibilityNodeInfo prev = best[0];
                bestArea[0] = area;
                best[0] = node;
                if (prev != null && prev != node && prev != root) {
                    recycleNodeSafe(prev);
                }
            }
        }
        int count = node.getChildCount();
        for (int i = 0; i < count; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                try {
                    findClickableAt(root, child, x, y, depth + 1, best, bestArea);
                } finally {
                    if (child != best[0]) {
                        recycleNodeSafe(child);
                    }
                }
            }
        }
    }

    private static final class HierarchyBuffer extends OutputStream {
        final ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        int nodes;

        @Override
        public void write(int value) throws IOException {
            checkCapacity(1);
            bytes.write(value);
        }

        @Override
        public void write(byte[] data, int offset, int length) throws IOException {
            checkCapacity(length);
            bytes.write(data, offset, length);
        }

        private void checkCapacity(int length) throws IOException {
            if (length > MAX_HIERARCHY_BYTES - bytes.size()) {
                throw new IOException("hierarchy exceeds response limit");
            }
        }

        void visit(int depth) throws IOException {
            if (depth > MAX_HIERARCHY_DEPTH || nodes >= MAX_HIERARCHY_NODES) {
                throw new IOException("hierarchy exceeds traversal limit");
            }
            nodes++;
        }
    }

    private ByteArrayOutputStream hierarchy() throws Exception {
        long hierarchyStarted = SystemClock.elapsedRealtimeNanos();
        UiAutomation automation = requireBridge();
        // Do not put waitForIdle on the mandatory capture path. On continuously
        // animated system UI it may not honor its global timeout. Callers that
        // require a stability barrier can use /v1/wait-stable explicitly.
        HierarchyBuffer output = new HierarchyBuffer();
        XmlSerializer xml = Xml.newSerializer();
        xml.setOutput(new OutputStreamWriter(output, StandardCharsets.UTF_8));
        xml.startDocument("UTF-8", true);
        xml.startTag(null, "hierarchy");
        xml.attribute(null, "rotation", Integer.toString(displayRotation()));
        long windowsStarted = SystemClock.elapsedRealtimeNanos();
        List<AccessibilityWindowInfo> windows = automation.getWindows();
        lastGetWindowsMicros = elapsedMicros(windowsStarted);
        AccessibilityNodeInfo activeRoot = null;
        android.graphics.Point size = new android.graphics.Point();
        DisplayManager displays = (DisplayManager) getContext().getSystemService(Context.DISPLAY_SERVICE);
        Display display = displays == null ? null : displays.getDisplay(Display.DEFAULT_DISPLAY);
        if (display != null) display.getRealSize(size);
        attribute(xml, "screen-width", Integer.toString(size.x));
        attribute(xml, "screen-height", Integer.toString(size.y));
        Rect screen = size.x > 0 && size.y > 0 ? new Rect(0, 0, size.x, size.y) : null;
        long getRootsNanos = 0;
        long writeNodesNanos = 0;
        lastReadAttributesMicros = 0;
        lastGetChildrenMicros = 0;
        int index = 0;
        try {
            activeRoot = automation.getRootInActiveWindow();
            for (AccessibilityWindowInfo window : windows) {
                long rootStarted = SystemClock.elapsedRealtimeNanos();
                AccessibilityNodeInfo root;
                if (activeRoot != null && window.getId() == activeRoot.getWindowId()) {
                    root = activeRoot;
                    activeRoot = null;
                } else {
                    root = window.getRoot();
                }
                getRootsNanos += SystemClock.elapsedRealtimeNanos() - rootStarted;
                if (root != null) {
                    long writeStarted = SystemClock.elapsedRealtimeNanos();
                    Rect viewport = new Rect();
                    window.getBoundsInScreen(viewport);
                    if (screen != null && !viewport.intersect(screen)) viewport.setEmpty();
                    writeTree(xml, root, index++, output, viewport, window, applicationOcclusion(windows, window, viewport));
                    writeNodesNanos += SystemClock.elapsedRealtimeNanos() - writeStarted;
                } else {
                    xml.startTag(null, "window");
                    writeWindowMetadata(xml, window.getId(), window, false);
                    xml.endTag(null, "window");
                }
            }
            // The active root may be absent from getWindows even when other apps have nodes.
            if (activeRoot != null) {
                AccessibilityNodeInfo root = activeRoot;
                activeRoot = null;
                long writeStarted = SystemClock.elapsedRealtimeNanos();
                writeTree(xml, root, index, output, screen, null, null);
                writeNodesNanos += SystemClock.elapsedRealtimeNanos() - writeStarted;
            }
        } finally {
            if (activeRoot != null) recycleNodeSafe(activeRoot);
            for (AccessibilityWindowInfo window : windows) recycleWindowIfRequired(window);
        }
        long finalizeStarted = SystemClock.elapsedRealtimeNanos();
        xml.endTag(null, "hierarchy");
        xml.endDocument();
        xml.flush();
        lastGetRootsMicros = getRootsNanos / 1000L;
        lastWriteNodesMicros = writeNodesNanos / 1000L;
        lastFinalizeMicros = elapsedMicros(finalizeStarted);
        lastHierarchyNodes = output.nodes;
        lastHierarchyMicros = elapsedMicros(hierarchyStarted);
        return output.bytes;
    }

    private static Region applicationOcclusion(List<AccessibilityWindowInfo> windows, AccessibilityWindowInfo window, Rect viewport) {
        if (window.getType() != AccessibilityWindowInfo.TYPE_APPLICATION || viewport.isEmpty()) return null;
        Region covered = null;
        for (AccessibilityWindowInfo other : windows) {
            if (other.getType() != AccessibilityWindowInfo.TYPE_APPLICATION || other.getLayer() <= window.getLayer()) continue;
            Region touchable = new Region();
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                other.getRegionInScreen(touchable);
            } else {
                Rect bounds = new Rect();
                other.getBoundsInScreen(bounds);
                touchable.set(bounds);
            }
            if (!touchable.op(viewport, Region.Op.INTERSECT)) continue;
            if (covered == null) covered = touchable;
            else covered.op(touchable, Region.Op.UNION);
        }
        return covered;
    }

    // A node can remain visible on several sides of a floating window. Advertise
    // one contiguous exposed rectangle so both endpoints of a swipe are safe.
    private static Rect exposedBounds(Rect bounds, Region covered) {
        if (covered == null || bounds.isEmpty() || covered.quickReject(bounds)) return bounds;
        Region visible = new Region(bounds);
        visible.op(covered, Region.Op.DIFFERENCE);
        Rect best = new Rect(), piece = new Rect();
        long largest = 0;
        RegionIterator parts = new RegionIterator(visible);
        while (parts.next(piece)) {
            long area = (long) piece.width() * piece.height();
            if (area > largest) {
                best.set(piece);
                largest = area;
            }
        }
        return best;
    }

    private void writeTree(XmlSerializer xml, AccessibilityNodeInfo root, int index, HierarchyBuffer output, Rect viewport, AccessibilityWindowInfo window, Region covered) throws Exception {
        try {
            writeNode(xml, root, index, 1, output, viewport, window, covered);
        } finally {
            recycleNodeSafe(root);
        }
    }

    private void writeWindowMetadata(XmlSerializer xml, int id, AccessibilityWindowInfo window, boolean hasRoot) throws IOException {
        attribute(xml, "window-id", Integer.toString(id));
        attribute(xml, "window-active", window == null || window.isActive());
        attribute(xml, "window-has-root", hasRoot);
        if (window != null) {
            attribute(xml, "window-type", Integer.toString(window.getType()));
            attribute(xml, "window-layer", Integer.toString(window.getLayer()));
            attribute(xml, "window-focused", window.isFocused());
        }
    }

    private void writeNode(XmlSerializer xml, AccessibilityNodeInfo node, int index, int depth, HierarchyBuffer output, Rect viewport, AccessibilityWindowInfo window, Region covered) throws Exception {
        output.visit(depth);
        long attributesStarted = SystemClock.elapsedRealtimeNanos();
        xml.startTag(null, "node");
        attribute(xml, "index", Integer.toString(index));
        if (depth == 1) {
            writeWindowMetadata(xml, node.getWindowId(), window, true);
            if (covered != null) attribute(xml, "window-touch-guard", true);
        }
        attribute(xml, "text", node.getText());
        attribute(xml, "resource-id", node.getViewIdResourceName());
        attribute(xml, "class", node.getClassName());
        attribute(xml, "package", node.getPackageName());
        attribute(xml, "content-desc", node.getContentDescription());
        attribute(xml, "checkable", node.isCheckable());
        attribute(xml, "checked", node.isChecked());
        attribute(xml, "clickable", node.isClickable());
        attribute(xml, "enabled", node.isEnabled());
        attribute(xml, "focusable", node.isFocusable());
        attribute(xml, "focused", node.isFocused());
        attribute(xml, "scrollable", node.isScrollable());
        if (node.isScrollable() && node.getCollectionInfo() != null) {
            attribute(xml, "scroll-collection", true);
        }
        AccessibilityNodeInfo.RangeInfo range = node.getRangeInfo();
        if (range != null && !node.isPassword() && !node.isEditable()
                && range.getMin() <= range.getCurrent() && range.getCurrent() <= range.getMax()
                && !Float.isInfinite(range.getMin()) && !Float.isInfinite(range.getMax())) {
            String domain = range.getType() + ":" + range.getMin() + ":" + range.getMax();
            attribute(xml, "range-domain", rangeToken(domain));
            attribute(xml, "range-position", rangeToken(domain + ":" + range.getCurrent()));
        }
        attribute(xml, "long-clickable", node.isLongClickable());
        attribute(xml, "password", node.isPassword());
        attribute(xml, "selected", node.isSelected());
        Rect bounds = new Rect();
        node.getBoundsInScreen(bounds);
        attribute(xml, "bounds", bounds.toShortString());
        if (viewport != null && !bounds.intersect(viewport)) bounds.setEmpty();
        Rect exposed = exposedBounds(bounds, covered);
        attribute(xml, "visible-bounds", exposed.toShortString());
        attribute(xml, "visible-to-user", node.isVisibleToUser() && !exposed.isEmpty());
        attribute(xml, "editable", node.isEditable());
        if (node.isEditable()) {
            attribute(xml, "input-type", Integer.toString(node.getInputType()));
            if (android.os.Build.VERSION.SDK_INT >= 26) {
                attribute(xml, "hint", node.getHintText());
            }
        }
        StringBuilder actions = new StringBuilder();
        for (AccessibilityNodeInfo.AccessibilityAction action : node.getActionList()) {
            if (actions.length() != 0) actions.append(',');
            actions.append(action.getId());
        }
        attribute(xml, "action-ids", actions.toString());
        Rect childViewport = node.isScrollable() ? bounds : viewport;
        lastReadAttributesMicros += elapsedMicros(attributesStarted);
        for (int childIndex = 0; childIndex < node.getChildCount(); childIndex++) {
            long childStarted = SystemClock.elapsedRealtimeNanos();
            AccessibilityNodeInfo child = node.getChild(childIndex);
            lastGetChildrenMicros += elapsedMicros(childStarted);
            if (child != null) {
                try {
                    writeNode(xml, child, childIndex, depth + 1, output, childViewport, null, covered);
                } finally {
                    recycleNodeSafe(child);
                }
            }
        }
        xml.endTag(null, "node");
    }

    // Only equality across observations in this instrumentation process matters.
    // Never put the underlying value or an unsalted low-entropy hash in the dump.
    private String rangeToken(String value) throws Exception {
        if (rangeToken == null) {
            byte[] key = new byte[32];
            new SecureRandom().nextBytes(key);
            rangeToken = Mac.getInstance("HmacSHA256");
            rangeToken.init(new SecretKeySpec(key, "HmacSHA256"));
        }
        return android.util.Base64.encodeToString(rangeToken.doFinal(value.getBytes(StandardCharsets.UTF_8)),
                android.util.Base64.NO_WRAP);
    }

    private String windows() {
        List<AccessibilityWindowInfo> values = requireBridge().getWindows();
        StringBuilder json = new StringBuilder("{\"windows\":[");
        for (int i = 0; i < values.size(); i++) {
            AccessibilityWindowInfo window = values.get(i);
            try {
                Rect bounds = new Rect();
                window.getBoundsInScreen(bounds);
                if (i > 0) json.append(',');
                json.append("{\"id\":").append(window.getId())
                        .append(",\"type\":").append(window.getType())
                        .append(",\"layer\":").append(window.getLayer())
                        .append(",\"active\":").append(window.isActive())
                        .append(",\"focused\":").append(window.isFocused())
                        .append(",\"bounds\":\"").append(jsonEscape(bounds.toShortString())).append("\"}");
            } finally {
                recycleWindowIfRequired(window);
            }
        }
        return json.append("]}").toString();
    }

    @SuppressWarnings("deprecation")
    private static void recycleWindowIfRequired(AccessibilityWindowInfo window) {
        if (AccessibilityRecyclingPolicy.shouldRecycleWindow(Build.VERSION.SDK_INT)) {
            window.recycle();
        }
    }

    private static void attribute(XmlSerializer xml, String name, Object value) throws IOException {
        if (value instanceof CharSequence && ((CharSequence) value).length() > MAX_HIERARCHY_BYTES) {
            throw new IOException("hierarchy attribute exceeds response limit");
        }
        xml.attribute(null, name, sanitizeXmlText(value == null ? "" : value.toString()));
    }

    private static String sanitizeXmlText(String raw) {
        if (raw == null || raw.isEmpty()) return "";
        StringBuilder cleaned = null;
        int len = raw.length();
        for (int i = 0; i < len; i++) {
            char c = raw.charAt(i);
            boolean valid;
            if (Character.isHighSurrogate(c)) {
                if (i + 1 < len && Character.isLowSurrogate(raw.charAt(i + 1))) {
                    if (cleaned != null) {
                        cleaned.append(c).append(raw.charAt(i + 1));
                    }
                    i++;
                    continue;
                }
                valid = false;
            } else if (Character.isLowSurrogate(c)) {
                valid = false;
            } else {
                valid = c == 0x9 || c == 0xA || c == 0xD || (c >= 0x20 && c <= 0xD7FF) || (c >= 0xE000 && c <= 0xFFFD);
            }
            if (!valid) {
                if (cleaned == null) {
                    cleaned = new StringBuilder(len);
                    cleaned.append(raw, 0, i);
                }
            } else if (cleaned != null) {
                cleaned.append(c);
            }
        }
        return cleaned == null ? raw : cleaned.toString();
    }

    private static void attribute(XmlSerializer xml, String name, boolean value) throws IOException {
        xml.attribute(null, name, Boolean.toString(value));
    }

    private static String jsonEscape(String value) {
        return value.replace("\\", "\\\\").replace("\"", "\\\"");
    }

    private void respondUnavailable(OutputStream output, Exception error) throws IOException {
        // A capture can lose its connection after the readiness check, while reading windows or nodes.
        if (!(error instanceof BridgeUnavailable)) {
            try {
                requireBridge();
            } catch (BridgeUnavailable disconnected) {
                error = disconnected;
            }
        }
        lastFailure = String.valueOf(error);
        failures++;
        String code = error instanceof BridgeUnavailable ? "ui_automation_disconnected" : "capture_failed";
        respond(output, 503, "application/json", "{\"code\":" + JSONObject.quote(code)
                + ",\"error\":" + JSONObject.quote(lastFailure) + "}");
    }

    private static void respond(OutputStream output, int status, String contentType, String body) throws IOException {
        respondBytes(output, status, contentType + "; charset=utf-8", body.getBytes(StandardCharsets.UTF_8));
    }

    private static void respondBytes(OutputStream output, int status, String contentType, byte[] body) throws IOException {
        String reason = status == 200 ? "OK" : "Error";
        String headers = "HTTP/1.1 " + status + " " + reason + "\r\nContent-Type: " + contentType
                + "\r\nContent-Length: " + body.length + "\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n";
        output.write(headers.getBytes(StandardCharsets.US_ASCII));
        output.write(body);
        output.flush();
    }

    private void respondHierarchy(OutputStream output, ByteArrayOutputStream body) throws IOException {
        String headers = "HTTP/1.1 200 OK\r\nContent-Type: application/xml; charset=utf-8"
                + "\r\nContent-Length: " + body.size() + "\r\nCache-Control: no-store\r\nConnection: close"
                + "\r\nX-Nova-Hierarchy-Micros: " + lastHierarchyMicros
                + "\r\nX-Nova-Get-Windows-Micros: " + lastGetWindowsMicros
                + "\r\nX-Nova-Get-Roots-Micros: " + lastGetRootsMicros
                + "\r\nX-Nova-Write-Nodes-Micros: " + lastWriteNodesMicros
                + "\r\nX-Nova-Read-Attributes-Micros: " + lastReadAttributesMicros
                + "\r\nX-Nova-Get-Children-Micros: " + lastGetChildrenMicros
                + "\r\nX-Nova-Finalize-Micros: " + lastFinalizeMicros
                + "\r\nX-Nova-Hierarchy-Nodes: " + lastHierarchyNodes + "\r\n\r\n";
        output.write(headers.getBytes(StandardCharsets.US_ASCII));
        body.writeTo(output);
        output.flush();
    }

    private static long elapsedMicros(long startedNanos) {
        return (SystemClock.elapsedRealtimeNanos() - startedNanos) / 1000L;
    }

    private int displayRotation() {
        DisplayManager manager = (DisplayManager) getContext().getSystemService(Context.DISPLAY_SERVICE);
        Display display = manager == null ? null : manager.getDisplay(Display.DEFAULT_DISPLAY);
        return display == null ? 0 : display.getRotation();
    }

    private static int parseInt(String value, int fallback, int minimum, int maximum) {
        long result = parseLong(value, fallback, minimum, maximum);
        return (int) result;
    }

    private static long parseLong(String value, long fallback, long minimum, long maximum) {
        try {
            long parsed = Long.parseLong(value);
            return parsed >= minimum && parsed <= maximum ? parsed : fallback;
        } catch (RuntimeException ignored) {
            return fallback;
        }
    }
}
