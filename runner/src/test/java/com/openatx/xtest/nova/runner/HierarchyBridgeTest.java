package com.openatx.xtest.nova.runner;

import com.sun.net.httpserver.HttpServer;
import java.io.File;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.concurrent.atomic.AtomicInteger;

/** Host-only regression using the same HTTP reader and retry loop as the device Runner. */
public final class HierarchyBridgeTest {
    private static final String DISCONNECTED = "{\"success\":false,\"error\":\"binder unavailable\",\"code\":\"ui_automation_disconnected\"}";

    public static void main(String[] args) throws Exception {
        String shortForm = "sample.app/.Flow", fullForm = "sample.app/sample.app.Flow";
        if (!Guard.matches(fullForm, shortForm) || !Guard.matches(shortForm, fullForm)
                || !Guard.matches(".Flow", shortForm) || !Guard.matches("sample.app.Flow", fullForm)
                || Guard.matches(fullForm, "other.app/sample.app.Flow") || Guard.matches(shortForm, "other.app/.Flow")
                || Guard.matches(shortForm, "sample.app/.Deep.Flow")) {
            throw new AssertionError("Activity guard lost component identity or a supported class-only match");
        }
        failureRecovery();
        if (Guard.bridgeErrorBody("{\"error\":\"\\\"code\\\":\\\"ui_automation_disconnected\\\"\"}")
                || Guard.bridgeErrorBody("{\"code\":\"other\",\"error\":\"ui_automation_disconnected\"}")) {
            throw new AssertionError("message text was interpreted as an error code");
        }
        File directory = Files.createTempDirectory("nova-hierarchy-test").toFile();
        File stop = new File(directory, "stop");
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicInteger failures = new AtomicInteger(1);
        AtomicInteger reads = new AtomicInteger();
        server.createContext("/", exchange -> {
            reads.incrementAndGet();
            boolean failed = failures.getAndDecrement() > 0;
            byte[] bytes = (failed ? DISCONNECTED : "<hierarchy/>").getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(failed ? 503 : 200, bytes.length);
            try { exchange.getResponseBody().write(bytes); } finally { exchange.close(); }
        });
        server.start();
        try {
            String url = "http://127.0.0.1:" + server.getAddress().getPort() + "/v1/hierarchy/raw";
            String tree = NodeExplorer.dumpHierarchy(url, System.currentTimeMillis() + 15000L, stop);
            if (!"<hierarchy/>".equals(tree) || reads.get() != 2) throw new AssertionError("transient outage did not recover");
            failures.set(100);
            reads.set(0);
            try {
                NodeExplorer.dumpHierarchy(url, System.currentTimeMillis() + 30000L, stop);
                throw new AssertionError("persistent outage returned a hierarchy");
            } catch (Guard.BridgeDisconnected expected) {
                if (reads.get() != 4) throw new AssertionError("unexpected retry count: " + reads);
            }
            reads.set(0);
            try {
                NodeExplorer.dumpHierarchy(url, System.currentTimeMillis() + 300L, stop);
                throw new AssertionError("deadline lost the bridge failure");
            } catch (Guard.BridgeDisconnected expected) {
                if (reads.get() != 1) throw new AssertionError("requested hierarchy past the deadline");
            }
            if (!stop.createNewFile() || NodeExplorer.dumpHierarchy(url, System.currentTimeMillis() + 30000L, stop) != null
                    || reads.get() != 1) throw new AssertionError("a stopped session requested a hierarchy");
        } finally {
            server.stop(0);
            Files.deleteIfExists(stop.toPath());
            Files.delete(directory.toPath());
        }
        System.out.println("HierarchyBridgeTest passed");
    }

    private static void failureRecovery() throws Exception {
        final String pkg = "app.example", current = pkg + "/.MainActivity";
        final String activeRecord = "ActivityRecord{abc u0 app.example/.MainActivity t24}";
        final String resumed = "topResumedActivity=" + activeRecord + "\n";
        final String currentHistory = "* Hist  #1: " + activeRecord + "\n";
        final String parent = "* Hist  #0: ActivityRecord{def u0 app.example/.Record t24}\n";
        final String tasks = resumed + currentHistory + parent;
        final String focus = "  mCurrentFocus=Window{abc u0 app.example/app.example.MainActivity}\n";
        if (HierarchyFailurePolicy.surface(pkg, current, tasks, focus) != HierarchyFailurePolicy.Surface.CHILD)
            throw new AssertionError("verified in-task child not recognized");
        for (String invalidParent : new String[] {"", parent.replace("t24", "t25"), parent.replace("u0", "u10"),
                parent.replace("app.example/", "app.external/"), parent.replace("#0", "#1")}) {
            if (HierarchyFailurePolicy.surface(pkg, current, resumed + currentHistory + invalidParent, focus)
                    != HierarchyFailurePolicy.Surface.TARGET) throw new AssertionError("unverified predecessor allowed Back");
        }
        for (String unknown : new String[] {"", focus.replace("u0", "u10"), focus.replace("app.example/", "external/"),
                focus + " mCurrentFocus=null\n"}) {
            if (HierarchyFailurePolicy.surface(pkg, current, tasks, unknown) != HierarchyFailurePolicy.Surface.UNVERIFIED)
                throw new AssertionError("ambiguous focus allowed recovery");
        }
        String[] taskDump = {tasks};
        int[] probes = {0};
        ShellInput input = new ShellInput() {
            @Override String output(long timeout, String... command) {
                probes[0]++;
                if ("window".equals(command[1])) return command.length == 2 ? focus : "";
                return taskDump[0];
            }
        };
        HierarchyFailurePolicy policy = new HierarchyFailurePolicy();
        for (int variant = 0; variant < 5; variant++) {
            policy.reset();
            probes[0] = 0;
            input.launcherComponent = variant == 1 ? TouchExclusions.canonical(current) : "";
            boolean knownRoot = variant == 2;
            taskDump[0] = variant == 3 ? resumed + currentHistory.replace("#1", "#0")
                    : variant == 4 ? "" : tasks;
            for (int attempt = 1; attempt <= 12; attempt++) {
                HierarchyFailurePolicy.Action want = HierarchyFailurePolicy.Action.WAIT;
                if (attempt == 3 && variant == 0) want = HierarchyFailurePolicy.Action.BACK;
                if (attempt == 6) want = variant == 4 ? HierarchyFailurePolicy.Action.STOP : HierarchyFailurePolicy.Action.RELAUNCH;
                if (attempt == 12) want = HierarchyFailurePolicy.Action.STOP;
                if (policy.fail(input,pkg,current,knownRoot) != want || policy.attempts() != attempt)
                    throw new AssertionError("unexpected recovery at attempt " + attempt + " for surface " + variant);
                if ((attempt < 3 && probes[0] != 0) || policy.retryMillis() != Math.min(2000L, 250L << (attempt-1)))
                    throw new AssertionError("short failure performed a probe or had wrong backoff");
                if (want == HierarchyFailurePolicy.Action.STOP) break;
            }
            if (probes[0] != 4) throw new AssertionError("invalid observation probe budget");
        }
    }
}
