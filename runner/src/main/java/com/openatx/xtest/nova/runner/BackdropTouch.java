package com.openatx.xtest.nova.runner;

import java.util.ArrayList;
import java.util.List;

/** Computes an exposed press point for a full-parent backdrop in one hierarchy snapshot. */
final class BackdropTouch {
    private final List<Layer> stack = new ArrayList<>();

    private static final class Layer {
        final NodeExplorer.Node node;
        final List<Layer> children = new ArrayList<>();
        boolean interactive;

        Layer(NodeExplorer.Node node) { this.node = node; }

        boolean visible() {
            return !"false".equals(node.value("visible-to-user"));
        }
    }

    void open(NodeExplorer.Node node, String tag, boolean leaf) {
        if (node == null) node = new NodeExplorer.Node(NodeExplorer.Node.attributes(tag), 0, 0, 0, 0);
        Layer layer = new Layer(node);
        if (!stack.isEmpty()) stack.get(stack.size() - 1).children.add(layer);
        stack.add(layer);
        if (leaf) close();
    }

    void close() {
        if (stack.isEmpty()) return;
        Layer parent = stack.remove(stack.size() - 1);
        if (!parent.visible()) return;
        parent.interactive = parent.node.actionable() || parent.node.hasAction(16) || parent.node.hasAction(32) || parent.node.hasAction(2097152);
        for (Layer child : parent.children) parent.interactive |= child.interactive;
        if (parent.children.size() < 2) return;
        for (Layer child : parent.children) {
            NodeExplorer.Node n = child.node;
            if (!child.visible() || !n.validArea() || !child.interactive || "false".equals(n.value("enabled"))
                    || !child.children.isEmpty() || n.editable()
                    || "true".equals(n.value("scrollable")) || !n.actionLabel().trim().isEmpty()
                    || n.left != parent.node.left || n.right != parent.node.right
                    || n.top != parent.node.top || n.bottom != parent.node.bottom) continue;
            n.exposedPress = exposedPoint(child, parent.children);
        }
    }

    private static int[] exposedPoint(Layer backdrop, List<Layer> siblings) {
        NodeExplorer.Node n = backdrop.node;
        int left = n.right, top = n.bottom, right = n.left, bottom = n.top;
        boolean centerCovered = false;
        for (Layer sibling : siblings) {
            if (sibling == backdrop || !sibling.interactive) continue;
            NodeExplorer.Node s = sibling.node;
            if (!s.validArea()) return new int[0];
            int l = Math.max(s.left, n.left), t = Math.max(s.top, n.top);
            int r = Math.min(s.right, n.right), b = Math.min(s.bottom, n.bottom);
            if (l >= r || t >= b) continue;
            centerCovered |= l <= n.centerX() && n.centerX() < r && t <= n.centerY() && n.centerY() < b;
            left = Math.min(left, l);
            top = Math.min(top, t);
            right = Math.max(right, r);
            bottom = Math.max(bottom, b);
        }
        if (!centerCovered) return null;
        int[][] strips = {{n.left,n.top,n.right,top}, {n.left,bottom,n.right,n.bottom},
                          {n.left,n.top,left,n.bottom}, {right,n.top,n.right,n.bottom}};
        long best = 0;
        int[] point = new int[0];
        for (int[] strip : strips) {
            long area = (long)(strip[2]-strip[0]) * (strip[3]-strip[1]);
            if (area > best) {
                best = area;
                point = new int[]{(strip[0]+strip[2])/2, (strip[1]+strip[3])/2};
            }
        }
        return point;
    }
}
