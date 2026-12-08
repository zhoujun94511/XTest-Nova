package com.openatx.xtest.popup;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONObject;

final class AgentClient {
    private static final int MAX_RESPONSE_BYTES = 1024 * 1024;
    private static final String PRIMARY = "http://127.0.0.1:7912";
    private static final String COMPANION = "http://127.0.0.1:8912";
    private static final Object MONKEY_IDENTITY_LOCK = new Object();
    private static long monkeyIdentityGeneration = 0L;
    private static String monkeySessionId = "";
    private static String monkeyOwnerToken = "";

    static final class Session {
        final String startResponse;
        private final String path;
        private final String id;
        private final String ownerToken;

        Session(String path, String response) throws IOException {
            this.path = path;
            startResponse = response;
            String identity = object(response, "identity");
            id = string(identity, "sessionId", "");
            ownerToken = string(identity, "ownerToken", "");
            if (id.isEmpty() || ownerToken.isEmpty()) throw new IOException("Agent session identity is missing");
        }

        String state() throws IOException {
            String response = request(PRIMARY, "GET", path, null);
            if (!id.equals(string(object(response, "identity"), "sessionId", ""))) {
                throw new IOException("当前会话已变更");
            }
            return response;
        }

        void stop() throws IOException { request(PRIMARY, "DELETE", path, null, id, ownerToken); }

        String update(String method, String suffix, String body) throws IOException {
            return request(PRIMARY, method, path + suffix, body, id, ownerToken);
        }
    }
    static final class CaseEntry {
        final String id;
        final String name;
        final int actions;
        final String task;
        final String recordedAt;
        CaseEntry(String id, String name, int actions, String task,String recordedAt) { this.recordedAt=recordedAt; this.id = id; this.name = name; this.actions = actions; this.task = task == null ? "" : task; }
    }
    static final class DraftEntry {
        final String id;
        final String name;
        final int actions;
        final String task;
        DraftEntry(String id, String name, int actions, String task) { this.id = id; this.name = name; this.actions = actions; this.task = task == null ? "" : task; }
    }

    static String monkeyStart(String pkg, int minutes, int throttle, int minBattery, String allowActivities,
                              String blockActivities, String targetActivities, String blockedControls, String targetCases,
                              String renderFallbackMode, String engine, MonkeyDraft draft) throws IOException {
        String mode = !allowActivities.trim().isEmpty() ? "allowlist" : (!blockActivities.trim().isEmpty() ? "blocklist" : "none");
        String activities = "allowlist".equals(mode) ? allowActivities : blockActivities;
        String selected = "runner".equals(engine) ? "runner" : "exploration";
        if (!"runner".equals(selected) && throttle < 100) throttle = 100;
        String response = request(COMPANION, "POST", "/monkey", "{\"package\":\"" + escape(pkg)
                + "\",\"engine\":\"" + selected + "\""
                + ",\"durationSeconds\":" + (minutes * 60)
                + ",\"throttleMillis\":" + throttle
                + ",\"lowBatteryExit\":true,\"minBatteryPercent\":" + minBattery
                + ",\"activityMode\":\"" + mode + "\",\"activities\":" + stringArray(activities)
                + ",\"renderFallbackMode\":\"" + escape(renderFallbackMode) + "\""
                + ",\"targetActivities\":" + stringArray(targetActivities)
                + ",\"controlBlacklist\":" + stringArray(blockedControls)
                + ",\"stopOnScreenOff\":" + draft.stopOnScreenOff
                + ",\"advancedGestures\":" + draft.advancedGestures
                + ",\"handoffActivities\":" + stringArray(draft.handoffActivities)
                + ",\"blockedRegions\":" + new JSONArray(draft.blockedRegions.values())
                + ",\"targetCases\":" + targetCaseArray(targetCases) + "}");
        rememberMonkeyIdentityFromStart(response);
        return response;
    }
    static JSONArray controlChoices(String pkg) throws Exception {
        return new JSONArray(request(PRIMARY,"GET","/v1/exploration/controls?package="+path(pkg),null));
    }
    static String explorationState() throws IOException {
        return request(PRIMARY, "GET", "/v1/exploration/sessions/current", null, "", "", 2500);
    }
    static String monkeyState() throws IOException {
        long generation;
        synchronized (MONKEY_IDENTITY_LOCK) {
            generation = monkeyIdentityGeneration;
        }
        String response = request(COMPANION, "GET", "/monkey", null, "", "", 2500);
        rememberMonkeyIdentityIfCurrent(response, generation);
        return response;
    }
    static String monkeyStop() throws IOException {
        String sessionId;
        String ownerToken;
        synchronized (MONKEY_IDENTITY_LOCK) {
            sessionId = monkeySessionId;
            ownerToken = monkeyOwnerToken;
        }
        String response = request(COMPANION, "DELETE", "/monkey", null, sessionId, ownerToken, 120000);
        synchronized (MONKEY_IDENTITY_LOCK) {
            monkeyIdentityGeneration++;
            if (sessionId.equals(monkeySessionId)) {
                monkeySessionId = "";
                monkeyOwnerToken = "";
            }
        }
        return response;
    }
    static Session performanceStart(String pkg) throws IOException {
        String response = request(PRIMARY, "POST", "/v1/performance/sessions", "{\"package\":\"" + escape(pkg) + "\"}", "", "", 20000);
        return new Session("/v1/performance/sessions/current", response);
    }
    static String startupMeasure(String pkg, String mode) throws IOException {
        return request(PRIMARY, "POST", "/v1/performance/startup",
                "{\"package\":\"" + escape(pkg) + "\",\"mode\":\"" + escape(mode) + "\",\"runs\":5,\"cooldownMillis\":1000}",
                "", "", 180000);
    }
    static String formatStartup(String response) {
        String mode = string(response, "mode", "");
        String modeLabel = "warm".equals(mode) ? "热启动" : "冷启动";
        String verdict = string(response, "verdict", "");
        String reason = string(response, "reason", "");
        String path = string(response, "path", "");
        String statistics = object(response, "statistics");
        String p95 = "--";
        try { p95 = String.format(Locale.US, "%.0f ms", new JSONObject(statistics).optDouble("p95Millis", 0)); }
        catch (Exception ignored) { }
        return modeLabel
                + "\n判定: " + (verdict.isEmpty() ? "--" : verdict)
                + "\nP95: " + p95
                + (reason.isEmpty() ? "" : "\n" + reason)
                + (path.isEmpty() ? "" : "\n文件: " + path);
    }
    static String formatPerformance(String response) {
        try {
            JSONObject root = new JSONObject(response);
            JSONObject sample = root.optJSONObject("last");
            if (sample == null) sample = root;
            JSONObject cpu = sample.optJSONObject("cpuinfo");
            JSONObject memory = sample.optJSONObject("memoinfo");
            JSONObject network = sample.optJSONObject("network");
            JSONObject gpuValue = sample.optJSONObject("gpu");
            JSONObject battery = sample.optJSONObject("battery");
            JSONObject states = sample.optJSONObject("metricStates");
            if (cpu == null) cpu = new JSONObject();
            if (memory == null) memory = new JSONObject();
            if (network == null) network = new JSONObject();
            if (battery == null) battery = new JSONObject();
            long memoryKb = memory.has("total pss") ? memory.optLong("total pss") : memory.optLong("total", -1);
            String cpuText = metricText(states, "cpu", String.format(Locale.US, "%.2f%%", cpu.optDouble("percent", 0)), "空闲");
            String systemText = metricText(states, "cpu", String.format(Locale.US, "%.2f%%", cpu.optDouble("systemPercent", 0)), "空闲");
            String fpsValue = sample.isNull("fps") ? "--" : String.format(Locale.US, "%.1f", sample.optDouble("fps", 0));
            String fps = metricText(states, "fps", fpsValue, "静止");
            String gpu = gpuValue == null ? "--" : String.format(Locale.US, "%.1f%%", gpuValue.optDouble("percent", 0));
            gpu = metricText(states, "gpu", gpu, "空闲");
            String current = battery.isNull("currentMa") ? "--" : String.format(Locale.US, "%.1f mA", battery.optDouble("currentMa", 0));
            current = metricText(states, "battery_current", current, "空闲");
            double tempVal = battery.optDouble("temperatureC", Double.NaN);
            String temperature = (battery.isNull("temperatureC") || Double.isNaN(tempVal)) ? "--" : String.format(Locale.US, "%.1f°C", tempVal);
            String networkState = metricState(states, "network");
            String rx = "failed".equals(networkState) ? "--（失败）" : formatBytes(network.optLong("rx", 0));
            String tx = "failed".equals(networkState) ? "--（失败）" : formatBytes(network.optLong("tx", 0));
			String networkRateState = metricState(states, "network_rate");
			String rxRate = metricText(states, "network_rate", formatBytes((long) network.optDouble("rxBytesPerSecond", 0)) + "/秒", "空闲");
			String txRate = metricText(states, "network_rate", formatBytes((long) network.optDouble("txBytesPerSecond", 0)) + "/秒", "空闲");
			if ("warming_up".equals(networkRateState)) {
				rxRate = txRate = "--（预热中）";
			}
            return "PID: " + cpu.optLong("pid", 0)
                    + "\nCPU: " + cpuText
                    + "\n系统: " + systemText
                    + "\n内存: " + (memoryKb < 0 ? "--" : formatKilobytes(memoryKb))
                    + "\nFPS: " + fps
                    + "\nGPU: " + gpu
                    + "\n电流原值: " + current
                    + "\n电池: " + batteryStatus(battery.optString("status", "unknown")) + " " + battery.optInt("levelPercent", 0) + "%"
                    + "\n温度: " + temperature
                    + "\n下行速率: " + rxRate
					+ "\n上行速率: " + txRate
					+ "\n累计接收: " + rx
					+ "\n累计发送: " + tx;
        } catch (Exception ignored) {
            return "性能数据暂不可解析";
        }
    }

    private static String metricState(JSONObject states, String key) {
        if (states == null) return "";
        JSONObject value = states.optJSONObject(key);
        return value == null ? "" : value.optString("state", "");
    }

    private static String metricText(JSONObject states, String key, String value, String idleLabel) {
        String state = metricState(states, key);
        if ("warming_up".equals(state)) return "--（预热中）";
        if ("unsupported".equals(state)) return "--（不支持）";
        if ("failed".equals(state)) return "--（失败）";
        if ("idle".equals(state)) return value + "（" + idleLabel + "）";
        return value;
    }
    static String formatPerformanceSession(String response) {
        String path = string(response, "path", "");
        return formatPerformance(response) + "\n记录: " + integer(response, "rows", 0) + " 行"
                + (path.isEmpty() ? "" : "\n文件: " + path);
    }
    static String launchApp(String pkg) throws IOException {
        return request(PRIMARY, "POST", "/v1/apps/" + path(pkg) + "/launch", "{}", "", "", 15000);
    }
    static String foregroundPackage() throws IOException {
        return string(request(PRIMARY, "GET", "/foregroundPkg", null), "package", "");
    }
    static void ensureForeground(String pkg) throws IOException {
        if (pkg == null || pkg.isEmpty()) throw new IOException("missing target package");
        String current = foregroundPackage();
        if (pkg.equals(current)) return;
        launchApp(pkg);
        long deadline = System.nanoTime() + 12_000_000_000L;
        while (System.nanoTime() - deadline < 0) {
            current = foregroundPackage();
            if (pkg.equals(current)) return;
            try { Thread.sleep(250); }
            catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                throw new IOException("interrupted while waiting for foreground", interrupted);
            }
        }
        throw new IOException("target package is not foreground: " + current);
    }
    static String packageFromCase(String caseJson, String fallback) {
        try {
            String value = new JSONObject(caseJson).optString("package", "");
            if (!value.isEmpty()) return value;
        } catch (Exception ignored) { }
        return fallback == null ? "" : fallback;
    }
    static Session recordingStart(String pkg, String task, String name, String excludedBoundsJson) throws IOException {
        String response = request(PRIMARY, "POST", "/v1/recordings", "{\"package\":\"" + escape(pkg) + "\",\"task\":\"" + escape(task) + "\",\"name\":\"" + escape(name)
                + "\",\"excludedBounds\":" + excludedBoundsJson + "}");
        return new Session("/v1/recordings/current", response);
    }
    static String formatAgentError(Exception error) {
        String message = error == null || error.getMessage() == null ? "" : error.getMessage();
        if (message.contains("target package is not foreground")) {
            return "目标应用未能进入前台。请确认应用已安装，或等启动完成后再试。";
        }
        int jsonAt = message.indexOf('{');
        if (jsonAt >= 0) {
            try {
                String detail = new JSONObject(message.substring(jsonAt)).optString("error", "");
                if (!detail.isEmpty()) return detail;
            } catch (Exception ignored) { }
        }
        return message.isEmpty() ? "启动失败" : message;
    }
    static String recordingBack(Session session) throws IOException { return session.update("POST", "/key", "{\"keyCode\":4}"); }
    static String recordingScreenshot(Session session) throws IOException { return session.update("POST", "/assertions/screenshot", "{\"maxHashDistance\":16}"); }
    static String recordingFocusedText(Session session) throws IOException { return session.update("POST", "/focused-text", "{}"); }
    static List<CaseEntry> recordingCases(String pkg) throws IOException {
        String response = request(PRIMARY, "GET", "/v1/recordings?package=" + path(pkg), null);
        List<CaseEntry> result = new ArrayList<>();
        try {
            JSONArray values = new JSONObject(response).getJSONArray("cases");
            for (int index = 0; index < values.length(); index++) {
                JSONObject value = values.getJSONObject(index);
                result.add(new CaseEntry(value.getString("id"), value.getString("name"), value.optInt("actions", 0), value.optString("task", ""),value.optString("recordedAt","")));
            }
        } catch (Exception error) {
            throw new IOException("Agent returned invalid recording list JSON", error);
        }
        return result;
    }
    static String recordingCase(String id) throws IOException {
        return request(PRIMARY, "GET", "/v1/recordings/cases/" + path(id), null);
    }
    static String recordingCaseDelete(String id) throws IOException {
        return request(PRIMARY, "DELETE", "/v1/recordings/cases/" + path(id), null);
    }
    static List<DraftEntry> recordingDrafts(String pkg) throws IOException {
        String response = request(PRIMARY, "GET", "/v1/recordings/drafts?package=" + path(pkg), null);
        List<DraftEntry> result = new ArrayList<>();
        try {
            JSONArray values = new JSONObject(response).getJSONArray("drafts");
            for (int index = 0; index < values.length(); index++) {
                JSONObject value = values.getJSONObject(index);
                result.add(new DraftEntry(value.getString("id"), value.getString("name"), value.optInt("actions", 0), value.optString("task", "")));
            }
        } catch (Exception error) {
            throw new IOException("Agent returned invalid recording draft list JSON", error);
        }
        return result;
    }
    static String recordingDraftFinalize(String id) throws IOException {
        return request(PRIMARY, "POST", "/v1/recordings/drafts/" + path(id) + "/finalize", "{}");
    }
    static String reviseStep(String id,String fingerprint,int index,JSONObject action,boolean insertBefore) throws Exception {
        JSONObject change = new JSONObject().put("fingerprint",fingerprint).put("index",index).put("action",action).put("insertBefore",insertBefore);
        return request(PRIMARY,"POST","/v1/recordings/cases/"+path(id)+"/revise",change.toString());
    }
    static JSONObject latestReplay(String id) throws Exception {
        return new JSONObject(request(PRIMARY,"GET","/v1/recordings/cases/"+path(id)+"/result",null)).optJSONObject("result");
    }
    static Session replayStart(String caseJson, int loops) throws IOException {
        return replayStart(caseJson,loops,0,0,false);
    }
    static Session replayStart(String caseJson,int loops,int first,int end,boolean performance) throws IOException {
        String response = request(PRIMARY, "POST", "/v1/replays", "{\"execute\":true,\"speed\":1,\"loops\":" + loops + ",\"resumeFrom\":" + first + ",\"endBefore\":" + end + ",\"collectPerformance\":" + performance + ",\"case\":" + caseJson + "}");
        return new Session("/v1/replays/current", response);
    }
    static String formatReplayProgress(String response) {
        int cycle = (int) integer(response, "cycle", 1);
        int loops = (int) integer(response, "loops", 1);
        if (loops < 0) return "循环中 · 第 " + cycle + " 轮";
        if (loops > 1) return "第 " + cycle + "/" + loops + " 轮";
        return "";
    }
    static boolean isRunning(String response) { return booleanValue(response, "running", false); }
    static boolean isCompleted(String response) { return "completed".equals(string(response, "stopReason", "")); }
    static int actions(String response) {
        return (int) integer(response, "actions", 0);
    }
    static String compact(String response) {
        if (response == null) return "";
        String value = response.replace("{", "").replace("}", "").replace("\"", "").replace(",", "\n");
        return value.length() > 700 ? value.substring(0, 700) + "…" : value;
    }

    private static String object(String json, String key) {
        try {
            JSONObject value = new JSONObject(json).optJSONObject(key);
            return value == null ? "{}" : value.toString();
        } catch (Exception ignored) { return "{}"; }
    }

    private static long integer(String json, String key, long fallback) {
        try { return new JSONObject(json).optLong(key, fallback); }
        catch (Exception ignored) { return fallback; }
    }

    private static double decimal(String json, String key, double fallback) {
        try { return new JSONObject(json).optDouble(key, fallback); }
        catch (Exception ignored) { return fallback; }
    }

    private static String string(String json, String key, String fallback) {
        try { return new JSONObject(json).optString(key, fallback); }
        catch (Exception ignored) { return fallback; }
    }

    private static boolean booleanValue(String json, String key, boolean fallback) {
        try { return new JSONObject(json).optBoolean(key, fallback); }
        catch (Exception ignored) { return fallback; }
    }

    private static String formatKilobytes(long value) {
        if (value >= 1024 * 1024) return String.format(Locale.US, "%.2f GB", value / 1048576.0);
        if (value >= 1024) return String.format(Locale.US, "%.2f MB", value / 1024.0);
        return value + " KB";
    }

    private static String formatBytes(long value) {
        if (value >= 1024L * 1024 * 1024) return String.format(Locale.US, "%.2f GB", value / 1073741824.0);
        if (value >= 1024L * 1024) return String.format(Locale.US, "%.2f MB", value / 1048576.0);
        if (value >= 1024) return String.format(Locale.US, "%.2f KB", value / 1024.0);
        return value + " B";
    }

    private static String batteryStatus(String value) {
        if ("charging".equals(value)) return "充电中";
        if ("discharging".equals(value)) return "放电中";
        if ("not_charging".equals(value)) return "未充电";
        if ("full".equals(value)) return "已充满";
        return "未知";
    }

    private static String request(String base, String method, String path, String body) throws IOException {
        return request(base, method, path, body, "", "");
    }

    private static String request(String base, String method, String path, String body, String sessionId, String ownerToken) throws IOException {
        return request(base, method, path, body, sessionId, ownerToken, "DELETE".equals(method) ? 15000 : 5000);
    }

    private static String request(String base, String method, String path, String body, String sessionId, String ownerToken, int readTimeoutMs) throws IOException {
        HttpURLConnection connection = (HttpURLConnection) new URL(base + path).openConnection();
        try {
            connection.setRequestMethod(method);
            connection.setConnectTimeout(3000);
            connection.setReadTimeout(readTimeoutMs);
            connection.setRequestProperty("X-XTest-Control", "true");
            if (sessionId != null && !sessionId.isEmpty()) connection.setRequestProperty("X-XTest-Session-Id", sessionId);
            if (ownerToken != null && !ownerToken.isEmpty()) connection.setRequestProperty("X-XTest-Owner-Token", ownerToken);
            if (body != null) {
                connection.setDoOutput(true);
                connection.setRequestProperty("Content-Type", "application/json");
                try (OutputStream output = connection.getOutputStream()) { output.write(body.getBytes(StandardCharsets.UTF_8)); }
            }
            int status = connection.getResponseCode();
            InputStream stream = status < 400 ? connection.getInputStream() : connection.getErrorStream();
            if (stream == null) throw new IOException("Agent returned HTTP " + status + " without a response body");
            try (InputStream input = stream; ByteArrayOutputStream output = new ByteArrayOutputStream()) {
                byte[] buffer = new byte[1024];
                for (int count; (count = input.read(buffer)) >= 0; ) {
                    if (output.size() + count > MAX_RESPONSE_BYTES) throw new IOException("Agent response is too large");
                    output.write(buffer, 0, count);
                }
                String response = output.toString("UTF-8");
                if (status >= 400) throw new IOException("Agent returned HTTP " + status + ": " + response);
                return response;
            }
        } finally { connection.disconnect(); }
    }

    private static void rememberMonkeyIdentityFromStart(String response) {
        String identity = object(response, "identity");
        String sessionId = string(identity, "sessionId", "");
        String ownerToken = string(identity, "ownerToken", "");
        synchronized (MONKEY_IDENTITY_LOCK) {
            monkeyIdentityGeneration++;
            if (!sessionId.isEmpty()) monkeySessionId = sessionId;
            if (!ownerToken.isEmpty()) monkeyOwnerToken = ownerToken;
        }
    }

    private static void rememberMonkeyIdentityIfCurrent(String response, long expectedGeneration) {
        if (!isRunning(response)) return;
        String identity = object(response, "identity");
        String sessionId = string(identity, "sessionId", "");
        String ownerToken = string(identity, "ownerToken", "");
        if (sessionId.isEmpty() && ownerToken.isEmpty()) return;
        synchronized (MONKEY_IDENTITY_LOCK) {
            if (monkeyIdentityGeneration != expectedGeneration) return;
            if (!sessionId.isEmpty()) monkeySessionId = sessionId;
            if (!ownerToken.isEmpty()) monkeyOwnerToken = ownerToken;
        }
    }

    private static String path(String value) throws IOException { return URLEncoder.encode(value, "UTF-8").replace("+", "%20"); }
    private static String stringArray(String csv) {
        StringBuilder result = new StringBuilder("[");
        for (String raw : csv.split(",")) {
            String value = raw.trim();
            if (value.isEmpty()) continue;
            if (result.length() > 1) result.append(',');
            result.append('\"').append(escape(value)).append('\"');
        }
        return result.append(']').toString();
    }
    private static String targetCaseArray(String definitions) throws IOException {
        StringBuilder result = new StringBuilder("[");
        for (String raw : definitions.split("[;；]")) {
            String value = raw.trim();
            if (value.isEmpty()) continue;
            int equals = value.indexOf('=');
            int slash = value.lastIndexOf('/');
            if (equals < 1 || slash <= equals + 1 || slash == value.length() - 1) {
                throw new IOException("目标页用例格式应为 Activity=任务/用例；...");
            }
            String activity = value.substring(0, equals).trim();
            String task = value.substring(equals + 1, slash).trim();
            String caseName = value.substring(slash + 1).trim();
            if (result.length() > 1) result.append(',');
            result.append("{\"activity\":\"").append(escape(activity)).append("\",\"task\":\"")
                    .append(escape(task)).append("\",\"case\":\"").append(escape(caseName)).append("\"}");
        }
        return result.append(']').toString();
    }
    static String escape(String value) {
        if (value == null || value.isEmpty()) return "";
        StringBuilder out = new StringBuilder(value.length() + 8);
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            switch (c) {
                case '\\': out.append("\\\\"); break;
                case '"': out.append("\\\""); break;
                case '\n': out.append("\\n"); break;
                case '\r': out.append("\\r"); break;
                case '\t': out.append("\\t"); break;
                case '\b': out.append("\\b"); break;
                case '\f': out.append("\\f"); break;
                default:
                    if (c < 0x20) out.append(String.format(Locale.US, "\\u%04x", (int) c));
                    else out.append(c);
            }
        }
        return out.toString();
    }
}
