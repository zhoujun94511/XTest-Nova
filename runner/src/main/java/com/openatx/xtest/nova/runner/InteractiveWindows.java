package com.openatx.xtest.nova.runner;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;

/** Keeps diagnostic window metadata while excluding covered roots from input selection. */
final class InteractiveWindows {
    private static final class Root {
        final int start, openEnd;
        final NodeExplorer.Node node;
        final Integer layer;
        int end;

        Root(Matcher tag) {
            start = tag.start();
            openEnd = tag.end();
            // Same-package modal ownership uses the original window bounds even when
            // the provider clips this root's exposed touch region.
            node = NodeExplorer.Node.parse(tag.group(), false);
            layer = applicationLayer(node);
        }

        private static Integer applicationLayer(NodeExplorer.Node node) {
            if (node == null || !"1".equals(node.value("window-type"))) return null;
            try {
                return Integer.valueOf(node.value("window-layer"));
            } catch (NumberFormatException absent) {
                return null;
            }
        }

        boolean coveredBy(List<Root> roots) {
            if (node == null || !node.validArea() || node.value("package").isEmpty()) return false;
            for (Root root : roots) {
                NodeExplorer.Node top = root.node;
                if (top == null || !top.validArea() || !top.value("package").equals(node.value("package"))) continue;
                boolean above = "false".equals(node.value("window-active")) && "false".equals(node.value("window-focused"))
                        && ("true".equals(top.value("window-active")) || "true".equals(top.value("window-focused")));
                if (layer != null && root.layer != null && !layer.equals(root.layer)) above = root.layer > layer;
                if (!above) continue;
                if (node.left < top.right && top.left < node.right && node.top < top.bottom && top.top < node.bottom) return true;
            }
            return false;
        }
    }

    static boolean guarded(String xml) {
        return xml != null && xml.contains("window-touch-guard=\"true\"");
    }

    static boolean confirms(String activity, String before, String fresh, NodeExplorer.Node target, int x, int y, int endX, int endY) {
        if (before == null || fresh == null || !fresh.contains("<hierarchy") || !fresh.contains("<node ")) return false;
        boolean clipped = guarded(before) || guarded(fresh);
        if (target == null) {
            if (clipped) return false;
            String owner = blindWindow(before, activity, x, y, endX, endY);
            return owner != null && owner.equals(blindWindow(fresh, activity, x, y, endX, endY));
        }
        if (!clipped && before.equals(fresh)) return true;
        String owner = touchOwner(before, target, x, y, endX, endY, false);
        return owner != null && (before.equals(fresh) || owner.equals(touchOwner(fresh, target, x, y, endX, endY, false)));
    }

    private static String blindWindow(String xml, String activity, int x, int y, int endX, int endY) {
        String pkg = SpecialHandler.activityPackage(activity), owner = null;
        Matcher tags = NodeExplorer.NODE_TAG.matcher(forInput(xml));
        int depth = 0;
        while (tags.find()) {
            String tag = tags.group();
            if (tag.startsWith("</")) { depth--; continue; }
            boolean root = depth == 0;
            if (!tag.endsWith("/>")) depth++;
            if (!root) continue;
            NodeExplorer.Node node = NodeExplorer.Node.parse(tag);
            if (node == null || !"1".equals(node.value("window-type")) || !pkg.equals(node.value("package"))
                    || !node.validArea() || "false".equals(node.value("visible-to-user")) || node.value("window-id").isEmpty()) continue;
            if (x >= 0 && (x < node.left || x >= node.right || y < node.top || y >= node.bottom
                    || endX < node.left || endX >= node.right || endY < node.top || endY >= node.bottom)) continue;
            if (owner != null) return null;
            owner = node.value("window-id");
        }
        return owner;
    }

    static String touchOwner(String xml, NodeExplorer.Node target, int x, int y, int endX, int endY, boolean requireFocus) {
        Matcher tags = NodeExplorer.NODE_TAG.matcher(forInput(xml));
        int depth = 0;
        String window = "", owner = null;
        boolean clipped = false;
        while (tags.find()) {
            String tag = tags.group();
            if (tag.startsWith("</")) { depth--; continue; }
            NodeExplorer.Node node = NodeExplorer.Node.parse(tag);
            if (depth == 0) {
                window = node == null ? "" : node.value("window-id");
                clipped = node != null && "true".equals(node.value("window-touch-guard"));
            }
            if (!tag.endsWith("/>")) depth++;
            if (node == null || "false".equals(node.value("visible-to-user")) || "false".equals(node.value("enabled"))
                    || (requireFocus && !"true".equals(node.value("focused")))
                    || x < node.left || x >= node.right || y < node.top || y >= node.bottom
                    || endX < node.left || endX >= node.right || endY < node.top || endY >= node.bottom) continue;
            if (clipped && (window.isEmpty() || node.value("visible-bounds").isEmpty() || !"true".equals(node.value("visible-to-user")))) continue;
            if (!node.value("package").equals(target.value("package")) || !node.value("class").equals(target.value("class"))
                    || !node.value("resource-id").equals(target.value("resource-id")) || !node.value("bounds").equals(target.value("bounds"))
                    || !node.value("text").equals(target.value("text")) || !node.value("content-desc").equals(target.value("content-desc"))) continue;
            if (owner != null) return null;
            owner = window;
        }
        return owner;
    }

    static String forInput(String xml) {
        if (xml == null || (!xml.contains("window-layer=")
                && (!xml.contains("window-active=\"false\"") || !xml.contains("window-focused=\"false\"")))) return xml;
        List<Root> roots = new ArrayList<>();
        Matcher tags = NodeExplorer.NODE_TAG.matcher(xml);
        Root root = null;
        int depth = 0;
        while (tags.find()) {
            String tag = tags.group();
            if (tag.startsWith("</")) {
                depth--;
            } else {
                if (depth == 0) {
                    root = new Root(tags);
                    roots.add(root);
                }
                if (!tag.endsWith("/>")) depth++;
            }
            if (depth == 0 && root != null) root.end = tags.end();
        }
        int copied = 0;
        StringBuilder result = new StringBuilder();
        for (Root candidate : roots) {
            if (candidate.end == 0 || !candidate.coveredBy(roots)) continue;
            result.append(xml, copied, candidate.start).append("<window");
            int attrsEnd = candidate.openEnd - (xml.charAt(candidate.openEnd - 2) == '/' ? 2 : 1);
            result.append(xml, candidate.start + "<node".length(), attrsEnd).append("/>");
            copied = candidate.end;
        }
        return copied == 0 ? xml : result.append(xml, copied, xml.length()).toString();
    }
}
