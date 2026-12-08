package com.openatx.xtest.nova.runner;

import java.util.LinkedHashMap;
import java.util.Map;

/** Session-local outcomes of dispatched ad controls, scoped to their activity and ad type. */
final class AdTapFeedback {
    static final long OBSERVE_MILLIS = 3_000L;
    static final long RETRY_MILLIS = 120_000L;
    private final Map<String, Long> blocked = new LinkedHashMap<>();
    private String pendingKey, originActivity, pointField;
    private long inputSequence, dispatchedAt;

    String controlKey(String activity, String adType, NodeExplorer.Node node) {
        return activity + "|" + adType + "|" + node.key() + "|" + node.value("content-desc") + "|" + node.value("bounds");
    }

    void dispatched(String key, String activity, String point, long sequence, long now) {
        pendingKey = key;
        originActivity = activity;
        pointField = point;
        inputSequence = sequence;
        dispatchedAt = now;
    }

    String observe(String activity, String targetPackage, long sequence, long now) {
        if (pendingKey == null) return null;
        if (sequence != inputSequence || now - dispatchedAt > OBSERVE_MILLIS) {
            pendingKey = null;
            return null;
        }
        if (activity == null || activity.indexOf('/') < 1) return null;
        String key = pendingKey;
        pendingKey = null;
        String foreground = SpecialHandler.activityPackage(activity);
        if (foreground.equals(targetPackage) || foreground.equals(SpecialHandler.activityPackage(originActivity))) return null;
        if (!blocked.containsKey(key) && blocked.size() >= 8) blocked.remove(blocked.keySet().iterator().next());
        blocked.put(key, now + RETRY_MILLIS);
        return pointField + ",\"elapsedMillis\":" + (now - dispatchedAt);
    }

    boolean blocked(String activity, String adType, NodeExplorer.Node node, long now) {
        if (blocked.isEmpty()) return false;
        String key = controlKey(activity, adType, node);
        Long until = blocked.get(key);
        if (until == null) return false;
        if (now < until) return true;
        blocked.remove(key);
        return false;
    }
}
