package com.openatx.xtest.nova.runner;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.*;

final class Guard {
    private static final Pattern ACTIVITY = Pattern.compile("(?:topResumedActivity|ResumedActivity).*? ([A-Za-z0-9_.$]+/[A-Za-z0-9_.$]+)");
    private static final Pattern LEVEL = Pattern.compile("(?m)^\\s*level:\\s*(\\d+)");
    final Config config; final ShellInput input; final Set<String> reachedTargets = new HashSet<>(), completedCases = new HashSet<>(), observedActivities = new HashSet<>();
    long nextActivity, nextBattery, nextPowerCheck, handoffUntil; String activity;
    Guard(Config config, ShellInput input){this.config=config;this.input=input;}
    String check() throws Exception {
        long now=System.currentTimeMillis();
        if(config.stopOnScreenOff && now>=nextPowerCheck) {
            nextPowerCheck=now+1000;
            try {
                if (screenOff(input.output(2000,"dumpsys","power"))) return "stop:screen_off";
            } catch (IOException unavailable) {
                emit("screen_state_unavailable",activity==null?"":activity,"");
                nextPowerCheck=now+5000;
            }
        }
        if(config.lowBatteryExit&&now>=nextBattery){
            nextBattery=now+30000;
            try {
                Matcher m=LEVEL.matcher(input.output("dumpsys","battery"));
                if(m.find()&&Integer.parseInt(m.group(1))<=config.minBattery)return "stop:low_battery";
            } catch (IOException unavailable) {
                emit("battery_check_unavailable",activity==null?"":activity,"");
            }
        }
        boolean inspectTargets = now >= nextActivity;
        if(now>=nextActivity){
            nextActivity=now+1000;
            try {
                Matcher m=ACTIVITY.matcher(input.output("dumpsys","activity","activities"));
                activity=m.find()?m.group(1):"";
                if(!activity.isEmpty()&&observedActivities.add(activity))emit("activity",activity,"");
                for(String target:config.targetActivities)if(matches(target,activity)&&reachedTargets.add(target))emit("target_page",activity,"");
            } catch (IOException unavailable) {
                emit("activity_check_unavailable",activity==null?"":activity,"");
                if(activity==null) activity="";
            }
        }
        if(activity!=null && activity.startsWith(config.packageName+"/")) handoffUntil=0;
        if(config.handoffActivities.contains(TouchExclusions.canonical(activity))) {
            if(handoffUntil==0) { handoffUntil=now+15000; emit("handoff_wait",activity,""); }
            if(now<handoffUntil) return "skip";
        }
        boolean listed=false;for(String value:config.activities)if(matches(value,activity)){listed=true;break;}
        if(("allowlist".equals(config.activityMode)&&!listed)||("blocklist".equals(config.activityMode)&&listed)){
            try { input.key("KEYCODE_BACK"); } catch (IOException ignored) {}
            emit("guarded",activity,"");
            return "skip";
        }
        if (inspectTargets && activity.startsWith(config.packageName + "/") && checkTargetCases(now)) return hostScreenOff ? "stop:screen_off" : "skip";
        return null;
    }

    private boolean hostScreenOff;
    private final Map<String,Long> retryAfter = new HashMap<>();
    private boolean checkTargetCases(long now) throws Exception {
        for (String mapping : config.targetCases) {
            if (completedCases.contains(mapping) || now < retryAfter.getOrDefault(mapping, 0L)) continue;
            String[] parts = mapping.split("\\|", -1);
            if (parts.length != 3) continue;
            try {
                String body = "{\"token\":\"" + escape(config.targetToken) + "\",\"activity\":\"" + escape(parts[0])
                        + "\",\"observedActivity\":\"" + escape(activity) + "\",\"task\":\"" + escape(parts[1])
                        + "\",\"case\":\"" + escape(parts[2]) + "\"}";
                input.requireInteractive();
                String result = post("http://127.0.0.1:7912/v1/monkey/target-case", body);
                if (result.contains("\"screenOff\":true")) { hostScreenOff=true; return true; }
                if (result.contains("\"completed\":true")) {
                    completedCases.add(mapping);
                    emit("target_case_completed", activity, ",\"case\":\"" + escape(parts[2]) + "\"");
                }
                if (result.contains("\"advanced\":true")) return true;
            } catch (ShellInput.ScreenOff stopped) {
                throw stopped;
            } catch (IOException error) {
                retryAfter.put(mapping, now + 10000L);
                emit("target_case_retry", activity, ",\"error\":\"" + escape(String.valueOf(error.getMessage())) + "\"");
            }
        }
        return false;
    }

    static boolean screenOff(String power) {
        for(String line : power.split("\n")) {
            String field=line.trim();
            if(field.equals("mWakefulness=Asleep") || field.equals("mWakefulness=Dozing") || field.equals("mInteractive=false")) return true;
        }
        return false;
    }
    static String currentActivity(ShellInput input) throws Exception {Matcher matcher=ACTIVITY.matcher(input.output("dumpsys","activity","activities"));return matcher.find()?matcher.group(1):"";}
    void emit(String state,String currentActivity,String extra){System.out.println("{\"state\":\""+state+"\",\"requestId\":\""+escape(config.requestId)+"\",\"package\":\""+config.packageName+"\",\"activity\":\""+escape(currentActivity)+"\""+extra+",\"time\":"+System.currentTimeMillis()+"}");}
    static boolean matches(String expected, String actual) {
        if (expected.contains("/")) {
            return TouchExclusions.canonical(expected).equals(TouchExclusions.canonical(actual));
        }
        return expected.equals(actual) || actual.endsWith("/" + expected);
    }
    static final String BRIDGE_DISCONNECTED = "ui_automation_disconnected";

    static final class BridgeDisconnected extends IOException {
        BridgeDisconnected() { super(BRIDGE_DISCONNECTED); }
    }

    static final class HierarchyHttpError extends IOException {
        HierarchyHttpError(int status) { super("Hierarchy HTTP " + status); }
    }

    // The Agent returns a flat JSON object with string, numeric, and boolean fields.
    private static final Pattern ERROR_FIELD = Pattern.compile(
            "\\s*\"([^\"\\\\]+)\"\\s*:\\s*(\"(?:[^\"\\\\]++|\\\\.)*+\"|-?\\d+(?:\\.\\d+)?(?:[eE][+-]?\\d+)?|true|false|null)\\s*([,}])");

    static boolean bridgeErrorBody(String body) {
        String object = body.trim();
        if (!object.startsWith("{")) return false;
        Matcher field = ERROR_FIELD.matcher(object);
        int position = 1;
        boolean disconnected = false;
        while (position < object.length()) {
            if (!field.region(position, object.length()).lookingAt()) return false;
            if ("code".equals(field.group(1))) disconnected = ("\"" + BRIDGE_DISCONNECTED + "\"").equals(field.group(2));
            position = field.end();
            if ("}".equals(field.group(3))) return disconnected && position == object.length();
        }
        return false;
    }

    static String http(String address, int timeoutMillis) throws IOException {
        HttpURLConnection connection = (HttpURLConnection) new URL(address).openConnection();
        connection.setConnectTimeout(Math.min(timeoutMillis, 2000));
        connection.setReadTimeout(timeoutMillis);
        try {
            int status = connection.getResponseCode();
            if (status / 100 == 2) return readHierarchyBody(connection.getInputStream(), 4 * 1024 * 1024);
            if (status == 503 && bridgeErrorBody(readHierarchyBody(connection.getErrorStream(), 8192))) {
                throw new BridgeDisconnected();
            }
            throw new HierarchyHttpError(status);
        } finally {
            connection.disconnect();
        }
    }

    private static String readHierarchyBody(InputStream stream, int limit) throws IOException {
        if (stream == null) return "";
        StringBuilder value = new StringBuilder();
        try (Reader reader = new InputStreamReader(stream, StandardCharsets.UTF_8)) {
            char[] buffer = new char[4096];
            for (int count; (count = reader.read(buffer)) >= 0;) {
                if (value.length() + count > limit) throw new IOException("Hierarchy response too large");
                value.append(buffer, 0, count);
            }
        }
        return value.toString();
    }
    static String post(String address,String body)throws IOException{HttpURLConnection connection=(HttpURLConnection)new URL(address).openConnection();connection.setConnectTimeout(1000);connection.setReadTimeout(300000);connection.setRequestMethod("POST");connection.setDoOutput(true);connection.setRequestProperty("Content-Type","application/json");try(OutputStream output=connection.getOutputStream()){output.write(body.getBytes("UTF-8"));}try{int status=connection.getResponseCode();InputStream stream=status<400?connection.getInputStream():connection.getErrorStream();StringBuilder value=new StringBuilder();if(stream!=null)try(Reader reader=new InputStreamReader(stream,"UTF-8")){char[] buffer=new char[1024];for(int count;(count=reader.read(buffer))>=0;)value.append(buffer,0,count);}if(status/100!=2)throw new IOException("Target case HTTP "+status+": "+value);return value.toString();}finally{connection.disconnect();}}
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
                    if (c < 0x20) out.append(String.format(Locale.ROOT, "\\u%04x", (int) c));
                    else out.append(c);
            }
        }
        return out.toString();
    }
}
