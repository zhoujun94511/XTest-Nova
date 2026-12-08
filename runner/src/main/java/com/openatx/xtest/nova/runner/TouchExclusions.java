package com.openatx.xtest.nova.runner;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.regex.Matcher;

final class TouchExclusions {
    private final List<NodeExplorer.Node> areas = new ArrayList<>();

    static String canonical(String component) {
        if (component == null) return "";
        int slash = component.indexOf("/.");
        return slash < 0 ? component : component.substring(0,slash+1) + component.substring(0,slash) + component.substring(slash+1);
    }

    void update(Config config, String activity, String hierarchy) {
        areas.clear();
        List<NodeExplorer.Node> targetNodes = new ArrayList<>();
        Matcher tags = NodeExplorer.NODE_TAG.matcher(InteractiveWindows.forInput(hierarchy));
        String component = canonical(activity);
        while (tags.find()) {
            if (tags.group().startsWith("</")) continue;
            NodeExplorer.Node node = NodeExplorer.Node.parse(tags.group());
            if (node == null || !config.packageName.equals(node.value("package")) || "false".equals(node.value("visible-to-user"))) continue;
            targetNodes.add(node);
            boolean blocked = false;
            for (String[] region : config.blockedRegions) {
                if (component.equals(region[0]) && region[2].equals(decoded(node.value(region[1])))) { blocked = true; break; }
            }
            String text = decoded(node.value("text")+" "+node.value("content-desc")+" "+node.value("resource-id")).toLowerCase(Locale.ROOT);
            for (String rule : config.blockedControls) {
                if (!rule.isEmpty() && text.contains(rule.toLowerCase(Locale.ROOT))) { blocked=true; break; }
            }
            if (blocked) areas.add(node);
        }
        // Point actions can target either the control or its passive label.
        for (NodeExplorer.Node dangerous : targetNodes) {
            if (dangerous.removalControl()) addControlAndOwner(dangerous, targetNodes);
        }
        addVerificationRequests(targetNodes);
        addBillingControls(activity, targetNodes);
    }

    void addVerificationRequests(List<NodeExplorer.Node> nodes) {
        for (NodeExplorer.Node node : nodes) {
            if (visible(node) && !"false".equals(node.value("enabled")) && node.verificationRequest())
                addControlAndOwner(node, nodes, true);
        }
    }

    void addBillingControls(String activity, List<NodeExplorer.Node> nodes) {
        boolean billing = SafetyActionPolicy.activitySimpleName(activity).contains("paywall");
        if (!billing) {
            for (NodeExplorer.Node node : nodes) {
                if (visible(node) && (SafetyActionPolicy.billingEvidence(node.value("text"))
                        || SafetyActionPolicy.billingEvidence(node.value("content-desc")))) {
                    billing = true;
                    break;
                }
            }
        }
        if (!billing) return;
        for (NodeExplorer.Node node : nodes) {
            if (visible(node) && (SafetyActionPolicy.submitsBilling(node.value("text"))
                    || SafetyActionPolicy.submitsBilling(node.value("content-desc")))) addControlAndOwner(node, nodes);
        }
    }

    private static boolean visible(NodeExplorer.Node node) {
        return node.validArea() && !"false".equals(node.value("visible-to-user"));
    }

    private void addControlAndOwner(NodeExplorer.Node control, List<NodeExplorer.Node> nodes) {
        addControlAndOwner(control, nodes, false);
    }

    private void addControlAndOwner(NodeExplorer.Node control, List<NodeExplorer.Node> nodes, boolean requireOwner) {
        if (control.actionable()) { areas.add(control); return; }
        NodeExplorer.Node owner = null;
        long ownerArea = Long.MAX_VALUE;
        for (NodeExplorer.Node candidate : nodes) {
            if (candidate == control || !visible(candidate) || requireOwner && "false".equals(candidate.value("enabled"))
                    || (!"true".equals(candidate.value("clickable")) && !"true".equals(candidate.value("long-clickable")))
                    || candidate.left > control.left || candidate.top > control.top
                    || candidate.right < control.right || candidate.bottom < control.bottom) continue;
            long area = (long) (candidate.right - candidate.left) * (candidate.bottom - candidate.top);
            if (area < ownerArea) {
                owner = candidate;
                ownerArea = area;
            }
        }
        if (!requireOwner || owner != null) areas.add(control);
        if (owner != null) areas.add(owner);
    }

    static void selfTest() {
        Config config = new Config();
        config.packageName = "com.example";
        TouchExclusions exclusions = new TouchExclusions();
        exclusions.update(config, "com.example/.Main", "<hierarchy>"
                + "<node package=\"com.example\" bounds=\"[0,0][500,500]\">"
                + "<node package=\"com.example\" clickable=\"true\" bounds=\"[0,0][500,80]\">"
                + "<node package=\"com.example\" text=\"Delete my account\" bounds=\"[2,2][200,30]\"/>"
                + "</node></hierarchy>");
        if (!exclusions.blocks(250, 40, 250, 40)) throw new AssertionError("account-removal coordinate was allowed");
        if (exclusions.blocks(250, 120, 250, 120)) throw new AssertionError("ordinary coordinate was blocked");
    }

    private static String decoded(String attribute) {
        return attribute.replace("&quot;","\"").replace("&apos;","'").replace("&lt;","<").replace("&gt;",">").replace("&amp;","&");
    }

    boolean blocks(int x, int y, int endX, int endY) {
        for (NodeExplorer.Node n : areas) {
            double[] interval = {0,1};
            if (intersectsAxis(x,endX,n.left,n.right-1,interval) && intersectsAxis(y,endY,n.top,n.bottom-1,interval)) return true;
        }
        return false;
    }

    private static boolean intersectsAxis(int start, int end, int low, int high, double[] interval) {
        if (start==end) return start>=low && start<=high;
        double first=(low-(double)start)/(end-(double)start), last=(high-(double)start)/(end-(double)start);
        interval[0]=Math.max(interval[0], Math.min(first,last));
        interval[1]=Math.min(interval[1], Math.max(first,last));
        return interval[0]<=interval[1];
    }
}
