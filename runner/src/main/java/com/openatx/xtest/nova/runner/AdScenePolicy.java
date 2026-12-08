package com.openatx.xtest.nova.runner;

import java.util.List;
import java.util.Locale;
import java.util.regex.Pattern;

/** Conservative full-screen advertising recognition and dismiss-control selection. */
final class AdScenePolicy {
    static final class Scene {
        final String type, phase;
        final long waitMillis;
        Scene(String type, String phase, long waitMillis) { this.type = type; this.phase = phase; this.waitMillis = waitMillis; }
    }

    private static final String[] ACTIVITY_MARKERS = LexiconConfig.current().pkgArray("adActivityMarkers");
    private static final Pattern AD_CONTENT = Pattern.compile(
            "(?:^|[^\\p{L}\\p{N}])(?:advertisements?|sponsored|anuncios?|an[úu]ncios?|publicit[ée]|werbung|iklan|patrocinado|sponsoris[ée]|gesponsert|bersponsor|qu[ảa]ng c[áa]o)(?:$|[^\\p{L}\\p{N}])"
                    + "|\\b(?:skip|close)\\s+(?:ads?|advertisements?)\\b"
                    + "|广告|廣告|広告|광고|โฆษณา|реклама|إعلان",
            Pattern.CASE_INSENSITIVE | Pattern.UNICODE_CASE);
    private static final Pattern LAUNCH_URI = Pattern.compile(
            "(?i)(?:https?|market)(?::|%3a)(?:/|%2f){2}|intent(?::|%3a|;scheme=|%3bscheme%3d)");
    private static final String[] DISMISS_RESOURCES = LexiconConfig.current().pkgArray("dismissResourceFragments");
    private static final String[] DISMISS_MARKERS = mergeArrays(
            LexiconConfig.current().sceneArray("dismissTargets"),
            LexiconConfig.current().sceneArray("adDismissExtra"));
    private static final String[] REWARD_MARKERS = LexiconConfig.current().sceneArray("adRewardMarkers");
    private static final String[] PLAYABLE_MARKERS = LexiconConfig.current().sceneArray("adPlayableMarkers");
    private static final String[] APP_OPEN_MARKERS = LexiconConfig.current().sceneArray("adAppOpenMarkers");
    private static final String[] CONFIRM_MARKERS = LexiconConfig.current().sceneArray("adConfirmMarkers");
    private static final String[] END_CARD_MARKERS = LexiconConfig.current().sceneArray("adEndCardMarkers");
    private static final String[] EXIT_MARKERS = mergeArrays(
            LexiconConfig.current().sceneArray("adConfirmExitLabels"),
            LexiconConfig.current().sceneArray("adExitTargets"));
    private static final String[] CONTINUE_MARKERS = LexiconConfig.current().sceneArray("adConfirmStayLabels");

    private static String[] mergeArrays(String[] a, String[] b) {
        java.util.LinkedHashSet<String> set = new java.util.LinkedHashSet<>();
        for (String s : a) set.add(s);
        for (String s : b) set.add(s);
        return set.toArray(new String[0]);
    }

    private AdScenePolicy() {}

    static boolean isKnownActivity(String activity) {
        String component = normalized(activity);
        int slash = component.indexOf('/');
        String name = component.substring(slash + 1);
        if (slash >= 0 && name.startsWith(".")) name = component.substring(0, slash) + name;
        for (String marker : ACTIVITY_MARKERS) {
            if (marker.endsWith(".") ? name.startsWith(marker) : name.equals(marker)) return true;
        }
        return false;
    }

    static boolean hasContentEvidence(String page) {
        return AD_CONTENT.matcher(normalized(page)).find();
    }
    static boolean hasRewardEvidence(String page) {
        return containsAny(page, REWARD_MARKERS);
    }

    static Scene classify(String activity, String page) {
        String activityValue = SafetyActionPolicy.activitySimpleName(activity), pageValue = normalized(page);
        String type = "interstitial";
        long wait = 8_000L;
        if (containsAny(pageValue, APP_OPEN_MARKERS) || activityValue.contains("appopen") || activityValue.contains("splash")) { type = "app_open"; wait = 8_000L; }
        else if (hasRewardEvidence(pageValue) || activityValue.contains("reward")) { type = "rewarded_video"; wait = 15_000L; }
        else if (containsAny(pageValue, PLAYABLE_MARKERS) || activityValue.contains("playable")) { type = "playable_fullscreen"; wait = 10_000L; }
        String phase = "waiting_close";
        if (containsAny(pageValue, CONFIRM_MARKERS)) phase = "confirm_exit";
        else if (containsAny(pageValue, END_CARD_MARKERS) && !containsAny(pageValue, APP_OPEN_MARKERS)) phase = "end_card";
        else if (containsDismissMarker(pageValue) || pageValue.contains("close-button")) phase = "close_ready";
        return new Scene(type, phase, wait);
    }

    static NodeExplorer.Node findExplicitDismiss(List<NodeExplorer.Node> nodes, String foreground, String phase) {
        String[] targets = "confirm_exit".equals(phase) ? EXIT_MARKERS : DISMISS_MARKERS;
        NodeExplorer.Node viewport = largest(nodes, foreground), best = null;
        long bestArea = Long.MAX_VALUE;
        int bestScore = -1;
        for (NodeExplorer.Node node : nodes) {
            if (!sameWindow(node, foreground) || !node.validArea() || !"true".equals(node.value("enabled"))
                    || "false".equals(node.value("visible-to-user"))
                    || "true".equals(node.value("password")) || "android.webkit.WebView".equals(node.value("class"))) continue;
            boolean resourceMatch = containsAny(SafetyActionPolicy.resourceEntry(node.value("resource-id")), DISMISS_RESOURCES);
            if (!"true".equals(node.value("clickable")) && !resourceMatch) continue;
            String label = node.controlEvidence();
            if ("confirm_exit".equals(phase) && containsAny(label, CONTINUE_MARKERS)) continue;
            boolean textMatch = matchesNodeMarkers(node, label, targets);
            if (!resourceMatch && !textMatch) continue;
            long area = area(node);
            if (viewport != null && area > area(viewport) / 4) continue;
            int score = (resourceMatch ? 200 : 0) + (textMatch ? 100 : 0) + (exactMarker(label, targets) ? 100 : 0);
            if (score > bestScore || score == bestScore && area < bestArea) { best = node; bestArea = area; bestScore = score; }
        }
        return best;
    }

    static int dismissX(NodeExplorer.Node node) {
        if (SafetyActionPolicy.resourceEntry(node.value("resource-id")).contains("close") && node.right - node.left > 2 * (node.bottom - node.top)) {
            return node.right - (node.bottom - node.top) / 2;
        }
        return node.centerX();
    }

    static String matchField(NodeExplorer.Node node, String phase, String source) {
        String[] markers = "confirm_exit".equals(phase) ? EXIT_MARKERS : DISMISS_MARKERS;
        for (String attr : new String[]{"text", "content-desc", "resource-id"}) {
            String raw = node.value(attr);
            String value = "resource-id".equals(attr) ? SafetyActionPolicy.resourceEntry(raw) : normalized(raw);
            if ("resource-id".equals(attr)) {
                if (containsAny(value, DISMISS_RESOURCES)) return attr;
            } else if (matchesValueMarkers(value, markers) || "x".equals(value)) {
                return attr;
            }
        }
        return "corner_control".equals(source) ? "corner_geometry" : "descendant_label";
    }

    static boolean isEmbeddedNode(NodeExplorer.Node node) {
        String entry = SafetyActionPolicy.resourceEntry(node.value("resource-id"));
        String value = normalized(entry + " " + node.value("content-desc") + " " + SafetyActionPolicy.activitySimpleName(node.value("class")));
        return value.contains("advertisement-card") || value.contains("ad_iframe") || value.contains("native_ad") ||
                value.contains("nativead") || value.contains("banner_ad") || value.contains("bannerad") ||
                value.contains("ad_container") || value.contains("adcontainer") || value.contains("ad_view") ||
                value.contains("adview") || entry.startsWith("ad_");
    }

    static NodeExplorer.Node findCornerDismiss(List<NodeExplorer.Node> nodes, String foreground) {
        NodeExplorer.Node viewport = largest(nodes, foreground);
        if (viewport == null || viewport.right - viewport.left < 400 || viewport.bottom - viewport.top < 600) return null;
        int width = viewport.right - viewport.left, height = viewport.bottom - viewport.top;
        long maxArea = (long) width * height / 30;
        NodeExplorer.Node best = null;
        int bestScore = -1;
        for (NodeExplorer.Node node : nodes) {
            if (!sameWindow(node, foreground) || !node.validArea() || !"true".equals(node.value("clickable")) ||
                    !"true".equals(node.value("enabled")) || "false".equals(node.value("visible-to-user")) ||
                    "true".equals(node.value("password")) || "android.webkit.WebView".equals(node.value("class"))) continue;
            int itemWidth = node.right - node.left, itemHeight = node.bottom - node.top;
            long area = area(node);
            int x = node.centerX(), y = node.centerY();
            boolean topBand = y <= viewport.top + height / 4;
            boolean corner = x <= viewport.left + width / 4 || x >= viewport.right - width / 4;
            if (!topBand || !corner || area < 144 || area > maxArea || itemWidth > width / 4 || itemHeight > height / 5) continue;
            String textEvidence = normalized(node.value("text") + " " + node.value("content-desc"));
            String resource = SafetyActionPolicy.resourceEntry(node.value("resource-id"));
            boolean textExplicit = containsDismissMarker(textEvidence);
            boolean resourceExplicit = containsAny(resource, DISMISS_RESOURCES);
            if (!textEvidence.isEmpty() && !textExplicit && !resourceExplicit) continue;
            // Generic top-corner surfaces are often the ad creative itself.
            // Keep unlabeled coordinate fallback for image/button controls or
            // an explicit dismiss resource only.
            if (!textExplicit && !resourceExplicit && !cornerDismissClass(node.value("class"))) continue;
            int score = 10 + (textExplicit || resourceExplicit ? 100 : 0) + (textEvidence.isEmpty() ? 20 : 0) + (area < maxArea / 3 ? 10 : 0);
            if (score > bestScore) { best = node; bestScore = score; }
        }
        return best;
    }

    private static boolean cornerDismissClass(String value) {
        String name = value == null ? "" : value.toLowerCase(Locale.ROOT);
        return name.contains("imageview") || name.contains("imagebutton") || name.endsWith("button");
    }

    static boolean hasLaunchURI(NodeExplorer.Node node) {
        return LAUNCH_URI.matcher(node.value("text")).find() || LAUNCH_URI.matcher(node.value("content-desc")).find()
                || LAUNCH_URI.matcher(node.value("resource-id")).find();
    }

    private static boolean sameWindow(NodeExplorer.Node node, String foreground) {
        String packageName = node.value("package");
        return packageName.isEmpty() || foreground == null || foreground.isEmpty() || foreground.equals(packageName);
    }

    private static NodeExplorer.Node largest(List<NodeExplorer.Node> nodes, String foreground) {
        NodeExplorer.Node viewport = null;
        long viewportArea = 0;
        for (NodeExplorer.Node node : nodes) {
            if (!sameWindow(node, foreground) || !node.validArea()) continue;
            long area = area(node);
            if (area > viewportArea) { viewport = node; viewportArea = area; }
        }
        return viewport;
    }

    private static long area(NodeExplorer.Node node) {
        return (long) (node.right - node.left) * (node.bottom - node.top);
    }

    static boolean allowsSubstring(String marker) {
        if (marker == null) return false;
        int len = marker.length();
        if (len > 2) return true;
        if (len == 2) {
            // Allow 2-char CJK/Kana/Hangul dismiss labels (e.g., "关闭", "跳过", "닫기", "後で")
            // to match countdown text like "跳过 3s", while short ASCII/Latin/symbol markers
            // (e.g., "x", "ok") stay exact-match only.
            for (int i = 0; i < len; i++) {
                if (marker.charAt(i) >= 0x2E80) return true;
            }
        }
        return false;
    }

    static boolean matchesValueMarkers(String value, String[] markers) {
        if (value == null || value.isEmpty()) return false;
        for (String marker : markers) {
            if (value.equals(marker) || (allowsSubstring(marker) && value.contains(marker))) return true;
        }
        return false;
    }

    static boolean matchesNodeMarkers(NodeExplorer.Node node, String controlEvidence, String[] markers) {
        String text = normalized(node.value("text"));
        String desc = normalized(node.value("content-desc"));
        for (String marker : markers) {
            if (text.equals(marker) || desc.equals(marker)) return true;
            if (allowsSubstring(marker) && controlEvidence.contains(marker)) return true;
        }
        return false;
    }

    private static boolean containsDismissMarker(String value) {
        return matchesValueMarkers(value, DISMISS_MARKERS);
    }

    private static boolean containsAny(String value, String[] markers) {
        for (String marker : markers) if (value.contains(marker)) return true;
        return false;
    }

    private static boolean exactMarker(String value, String[] markers) {
        String text = value.replaceAll("[\\s?？!！:：]+", " ").trim();
        for (String marker : markers) if (text.equals(marker)) return true;
        return false;
    }

    private static String normalized(String value) {
        return value == null ? "" : value.trim().toLowerCase(Locale.ROOT);
    }

    static void selfTest() {
        for (String label : new String[]{"Close add menu", "Skip address entry", "Disclose ad preferences"}) {
            if (hasContentEvidence(label)) throw new AssertionError("ordinary control classified as ad: " + label);
        }
        for (String label : new String[]{"Tap to close ad!", "Skip ads", "Close advertisement", "Sponsored", "关闭广告并继续"}) {
            if (!hasContentEvidence(label)) throw new AssertionError("ad label missed: " + label);
        }
        if (!isKnownActivity("com.example/com.google.android.gms.ads.AdActivity")) throw new AssertionError("AdMob activity was not recognized");
        if (!isKnownActivity("com.example/com.facebook.ads.AudienceNetworkActivity")) throw new AssertionError("Facebook activity was not recognized");
        if (!isKnownActivity("com.example/com.mbridge.msdk.reward.player.MBRewardVideoActivity")) throw new AssertionError("Mintegral activity was not recognized");
        if (isKnownActivity("com.example/.MainActivity")) throw new AssertionError("ordinary activity was classified as an ad");
        NodeExplorer.Node root = NodeExplorer.Node.parse("<node package=\"com.example\" class=\"android.widget.FrameLayout\" bounds=\"[0,0][1080,2400]\" enabled=\"true\" visible-to-user=\"true\"/>");
        NodeExplorer.Node corner = NodeExplorer.Node.parse("<node package=\"com.example\" class=\"android.widget.ImageView\" bounds=\"[972,48][1056,132]\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\"/>");
        if (findCornerDismiss(java.util.Arrays.asList(root, corner), "com.example") != corner) throw new AssertionError("top-corner icon was not selected");
        NodeExplorer.Node generic = NodeExplorer.Node.parse("<node package=\"com.example\" class=\"android.view.View\" bounds=\"[48,48][132,132]\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\"/>");
        if (findCornerDismiss(java.util.Arrays.asList(root, generic), "com.example") != null) throw new AssertionError("generic corner surface was treated as a dismiss control");
        NodeExplorer.Node genericResource = NodeExplorer.Node.parse("<node package=\"com.example\" class=\"android.view.View\" resource-id=\"fixture-42\" bounds=\"[48,48][132,132]\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\"/>");
        if (findCornerDismiss(java.util.Arrays.asList(root, genericResource), "com.example") != null) throw new AssertionError("arbitrary resource corner surface was treated as a dismiss control");
        NodeExplorer.Node genericText = NodeExplorer.Node.parse("<node package=\"com.example\" class=\"android.view.View\" content-desc=\"creative\" bounds=\"[48,48][132,132]\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\"/>");
        if (findCornerDismiss(java.util.Arrays.asList(root, genericText), "com.example") != null) throw new AssertionError("generic text corner surface was treated as a dismiss control");
        Scene appOpen = classify("com.example/com.google.android.gms.ads.AdActivity", "关闭广告并继续打开应用 Play Now");
        if (!"app_open".equals(appOpen.type) || appOpen.waitMillis != 8_000L) throw new AssertionError("app-open ad was not classified");
        Scene interstitial = classify("com.example/com.applovin.adview.AppLovinFullscreenActivity", "advertisement");
        if (!"interstitial".equals(interstitial.type) || interstitial.waitMillis != 8_000L) throw new AssertionError("interstitial recovery budget changed");
        Scene rewarded = classify("com.example/com.applovin.adview.AppLovinFullscreenActivity", "rewarded video");
        if (!"rewarded_video".equals(rewarded.type) || rewarded.waitMillis != 15_000L) throw new AssertionError("rewarded recovery budget changed");
        Scene confirmation = classify("com.example/com.google.android.gms.ads.AdActivity", "Close Ad? You will lose your reward CLOSE RESUME");
        if (!"confirm_exit".equals(confirmation.phase)) throw new AssertionError("reward-loss confirmation was not classified");
        NodeExplorer.Node close = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" text=\"CLOSE\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[400,1200][600,1320]\"/>");
        NodeExplorer.Node resume = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" text=\"RESUME\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[620,1200][900,1320]\"/>");
        NodeExplorer.Node title = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.TextView\" text=\"Close Ad?\" clickable=\"false\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[180,900][800,1020]\"/>");
        if (findExplicitDismiss(java.util.Arrays.asList(root, title, resume, close), "", confirmation.phase) != close) throw new AssertionError("close was not preferred over resume on reward confirmation");
        NodeExplorer.Node closeZh = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" text=\"关闭\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[400,1200][600,1320]\"/>");
        NodeExplorer.Node continueZh = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" text=\"继续\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[620,1200][900,1320]\"/>");
        if (findExplicitDismiss(java.util.Arrays.asList(root, continueZh, closeZh), "", "confirm_exit") != closeZh) throw new AssertionError("Chinese close was not preferred over continue");
        // Single-char "x" in dismissTargets must never match ordinary ad CTAs like "Next" / "Explore" / "id/cta_box".
        NodeExplorer.Node nextCta = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" resource-id=\"com.example:id/cta_box\" text=\"Explore Next\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[200,1800][880,1920]\"/>");
        if (findExplicitDismiss(java.util.Arrays.asList(root, nextCta), "", "waiting_close") != null) {
            throw new AssertionError("ordinary CTA containing letter 'x' was falsely treated as explicit ad dismiss");
        }
        NodeExplorer.Node exactX = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" resource-id=\"com.example:id/btn_1\" text=\"X\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[960,48][1040,128]\"/>");
        if (findExplicitDismiss(java.util.Arrays.asList(root, nextCta, exactX), "", "waiting_close") != exactX) {
            throw new AssertionError("exact 'X' button was not recognized as explicit ad dismiss");
        }
        NodeExplorer.Node countdownSkip = NodeExplorer.Node.parse("<node package=\"com.google.android.gms\" class=\"android.widget.Button\" text=\"跳过 3s\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[880,48][1040,128]\"/>");
        if (findExplicitDismiss(java.util.Arrays.asList(root, countdownSkip), "", "waiting_close") != countdownSkip) {
            throw new AssertionError("2-char CJK countdown dismiss '跳过 3s' was missed");
        }
        if (!hasContentEvidence("広告") || !hasContentEvidence("Publicité") || !hasContentEvidence("Реклама")) {
            throw new AssertionError("multi-locale ad content evidence missed");
        }
    }
}
