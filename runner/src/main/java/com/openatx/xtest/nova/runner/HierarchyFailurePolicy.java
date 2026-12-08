package com.openatx.xtest.nova.runner;

import java.io.IOException;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Recovery while the target's hierarchy is unreadable. */
final class HierarchyFailurePolicy {
    enum Action { WAIT, BACK, RELAUNCH, STOP }
    enum Surface { UNVERIFIED, TARGET, CHILD }

    private static final int RELAUNCH_AT = 6;
    private static final String COMPONENT = "([A-Za-z0-9_.$]+/[A-Za-z0-9_.$]+)";
    private static final String RECORD = "ActivityRecord\\{(\\S+) (u\\d+) " + COMPONENT + " t(\\d+)(?: d\\d+)?\\}";
    private static final Pattern RESUMED = Pattern.compile("(?:topResumedActivity|mResumedActivity)\\s*[:=]\\s*" + RECORD);
    private static final Pattern HIST = Pattern.compile("\\bHist\\s+#(\\d{1,5}):\\s*" + RECORD);
    private static final Pattern FOCUS = Pattern.compile("(?m)^\\s*mCurrentFocus=(.*)$");
    private static final Pattern WINDOW = Pattern.compile("Window\\{\\S+ (u\\d+) " + COMPONENT + "\\}");
    private int failures;

    int attempts() { return failures; }

    long retryMillis() { return 250L << Math.min(3, Math.max(0, failures - 1)); }

    Action fail(ShellInput input, String target, String activity, boolean knownRoot) throws Exception {
        failures++;
        if (failures != 3 && failures != RELAUNCH_AT) {
            return failures >= 2 * RELAUNCH_AT ? Action.STOP : Action.WAIT;
        }
        if (activity == null || !activity.startsWith(target + "/")) {
            return failures == RELAUNCH_AT ? Action.STOP : Action.WAIT;
        }
        Surface surface = Surface.UNVERIFIED;
        try {
            String tasks = input.output(2500, "dumpsys", "activity", "activities");
            // Android versions place mCurrentFocus in different dump sections.
            String windows = input.output(2500, "dumpsys", "window");
            surface = surface(target, activity, tasks, windows);
        } catch (IOException unavailable) {
            // Missing ownership observations consume the ordinary failure budget.
        }
        if (failures == RELAUNCH_AT) return surface == Surface.UNVERIFIED ? Action.STOP : Action.RELAUNCH;
        boolean launcher = TouchExclusions.canonical(activity).equals(input.launcherComponent);
        return surface == Surface.CHILD && !knownRoot && !launcher ? Action.BACK : Action.WAIT;
    }

    void reset() { failures = 0; }

    static Surface surface(String target, String expected, String tasks, String windows) {
        String current = TouchExclusions.canonical(expected);
        Matcher focus = FOCUS.matcher(windows);
        if (!current.startsWith(target + "/") || !focus.find()) return Surface.UNVERIFIED;
        Matcher window = WINDOW.matcher(focus.group(1).trim());
        if (!window.matches() || !current.equals(TouchExclusions.canonical(window.group(2))) || focus.find()) return Surface.UNVERIFIED;
        Matcher resumed = RESUMED.matcher(tasks);
        if (!resumed.find() || !current.equals(TouchExclusions.canonical(resumed.group(3)))
                || !window.group(1).equals(resumed.group(2))) return Surface.UNVERIFIED;
        String token = resumed.group(1), user = resumed.group(2), task = resumed.group(4);
        Matcher history = HIST.matcher(tasks);
        while (history.find()) {
            if (!token.equals(history.group(2)) || !user.equals(history.group(3)) || !task.equals(history.group(5))
                    || !current.equals(TouchExclusions.canonical(history.group(4)))) continue;
            int index = Integer.parseInt(history.group(1));
            if (index > 0 && history.find() && Integer.parseInt(history.group(1)) == index - 1
                    && user.equals(history.group(3)) && task.equals(history.group(5))
                    && history.group(4).startsWith(target + "/")) return Surface.CHILD;
            break;
        }
        return Surface.TARGET;
    }

    static void selfTest() throws Exception {
        HierarchyFailurePolicy policy = new HierarchyFailurePolicy();
        for (int i = 1; i <= RELAUNCH_AT; i++) {
            Action expected = i == RELAUNCH_AT ? Action.STOP : Action.WAIT;
            if (policy.fail(null, "test.app", "", false) != expected)
                throw new AssertionError("hierarchy failure exceeded its ownership budget");
        }
    }
}
