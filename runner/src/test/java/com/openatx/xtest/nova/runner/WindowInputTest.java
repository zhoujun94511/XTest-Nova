package com.openatx.xtest.nova.runner;

/** JVM regression for window ownership, visible scene evidence and current display geometry. */
public final class WindowInputTest {
    private static final String PKG = "example.target";
    private static class Input extends ShellInput {
        int taps, rotation, lastX, lastY;
        @Override void tap(int x, int y) { taps++; lastX = x; lastY = y; }
        @Override void longPress(int x, int y) { lastX = x; lastY = y; }
        @Override String output(long timeout, String... command) {
            if (command[1].equals("size")) return "Physical size: 1440x3200\nOverride size: 1080x2400";
            if (command[1].equals("input")) return "SurfaceOrientation: " + rotation;
            return "Physical density: 420";
        }
    }
    private static String node(String label, boolean visible, boolean click) {
        return "<node package=\"" + PKG + "\" class=\"android.widget.Button\" text=\"" + label
                + "\" visible-to-user=\"" + visible + "\" enabled=\"true\" clickable=\"" + click + "\" bounds=\"[10,10][30,30]\"/>";
    }
    private static void check(Input input, Config config, String roots, int actions, boolean purchase) throws Exception {
        String xml = "<hierarchy>" + roots + "</hierarchy>";
        String activity = PKG + "/.Feed";
        NodeExplorer.SceneSnapshot snapshot = NodeExplorer.SceneSnapshot.parse(config, activity, xml, false);
        if (snapshot.actions.size() != actions) throw new AssertionError("actions=" + snapshot.actions.size());
        int before = input.taps;
        new SpecialHandler(config,input).handle(activity, xml);
        if (input.taps - before != (purchase ? 1 : 0)) throw new AssertionError("unexpected purchase action");
        if ("purchase_confirmation".equals(SpecialHandler.classifyEvidence(PKG,activity,xml)) != purchase)
            throw new AssertionError("coordinate result used stale scene evidence");
    }

    private static void checkNamespaceIsolation(Input input) throws Exception {
        String pkg = "example.premium.sponsored.download.payment.adview.close";
        String activity = pkg + "/.Feed";
        Config config = new Config();
        config.packageName = pkg;
        String field = "<node package=\"" + pkg + "\" class=\"" + pkg + ".EditText\" resource-id=\"" + pkg +
                ":id/query\" text=\"Search\" clickable=\"true\" enabled=\"true\" bounds=\"[10,10][90,40]\"/>";
        String xml = "<hierarchy>" + field + "</hierarchy>";
        NodeExplorer.Node query = NodeExplorer.Node.parse(field);
        if (!query.eligible(java.util.Collections.<String>emptyList()) || !query.safeInput() ||
                SpecialHandler.find(java.util.Collections.singletonList(query), new String[]{"close"}) != null ||
                !SpecialHandler.classifyEvidence(pkg, activity, xml).isEmpty())
            throw new AssertionError("a namespace supplied screen or control evidence");
        SpecialHandler handler = new SpecialHandler(config, input);
        if (handler.handle(activity, xml) != null || handler.paywallContext || handler.adActive ||
                NodeExplorer.SceneSnapshot.parse(config, activity, xml, false).actions.isEmpty())
            throw new AssertionError("a namespace changed the live exploration path");
        if (query.eligible(java.util.Collections.singletonList(pkg + ":id/query")) ||
                NodeExplorer.Node.parse(field.replace(":id/query", ":id/password")).safeInput() ||
                !AdScenePolicy.isEmbeddedNode(NodeExplorer.Node.parse(field.replace(":id/query", ":id/ad_banner"))))
            throw new AssertionError("explicit exclusions or sensitive resource entries lost their meaning");
        if (AdScenePolicy.isKnownActivity("example.com.facebook.ads.tools/.Feed") ||
                AdScenePolicy.isKnownActivity(pkg + "/com.google.android.gms.ads.AdActivityDetails") ||
                !AdScenePolicy.isKnownActivity("com.google.android.gms/.ads.AdActivity"))
            throw new AssertionError("an ad SDK activity must match its component class");

        String controller = "com.android.packageinstaller";
        String grant = "<node package=\"" + controller + "\" class=\"android.widget.Button\" resource-id=\"" + controller
                + ":id/permission_allow_button\" text=\"Autoriser\" clickable=\"true\" enabled=\"true\" bounds=\"[10,50][90,80]\"/>";
        String deny = grant.replace("permission_allow_button", "permission_deny_button").replace("Autoriser", "Don't allow");
        String permission = "<hierarchy>" + deny + grant + "</hierarchy>";
        int before = input.taps;
        NodeExplorer.Node allowNode = NodeExplorer.Node.parse(grant);
        if (!"permission".equals(SpecialHandler.classifyEvidence(pkg, controller + "/.Dialog", permission))
                || !"skip".equals(handler.handle(controller + "/.Dialog", permission)) || input.taps != before + 1
                || SpecialHandler.findPermissionAllow(java.util.Arrays.asList(NodeExplorer.Node.parse(deny), allowNode)) != allowNode)
            throw new AssertionError("package installer namespace suppressed the runtime permission button");
    }

    private static void checkConsent(Input input, Config config, String controls, String outcome, boolean recognised) {
        String activity = PKG + "/.Document";
        String xml = "<hierarchy>" + node("Privacy Policy. By tapping below you agree to the terms.", true, false) + controls + "</hierarchy>";
        int before = input.taps;
        String actual = new SpecialHandler(config, input).handle(activity, xml);
        if (!java.util.Objects.equals(outcome, actual)
                || input.taps != before + ("skip".equals(outcome) ? 1 : 0)
                || "skip".equals(outcome) && input.lastX != 110
                || recognised != "consent".equals(SpecialHandler.classifyEvidence(PKG, activity, xml)))
            throw new AssertionError("unexpected consent result " + actual + " for " + controls);
    }

    private static void checkConsentDecisions(Input input, Config config) {
        String deny = node("Disagree", true, true);
        String accept = node("Agree", true, true).replace("[10,10][30,30]", "[100,10][120,30]");
        checkConsent(input, config, deny + accept, "skip", true);
        checkConsent(input, config, deny.replace("Disagree", "不同意") + accept.replace("Agree", "同意并继续"), "skip", true);
        checkConsent(input, config, deny, "stop:policy_required", true);
        checkConsent(input, config, deny.replace("Disagree", "不同意") + node("Read why users disagree with these terms", true, false),
                "stop:policy_required", true);
        checkConsent(input, config, deny.replace("Disagree", "Learn why users disagree") + node("Close", true, true), null, false);
        checkConsent(input, config, accept.replace("text=\"Agree\"", "text=\"不同意\" content-desc=\"同意\""), "stop:policy_required", true);
        String wrapper = accept.replace("text=\"Agree\"", "text=\"\"").replace("/>", ">");
        checkConsent(input, config, deny + wrapper + node("Accept", true, false) + "</node>", "skip", true);
        checkConsent(input, config, deny + wrapper + node("Accept", false, false) + "</node>", "stop:policy_required", true);
        config.blockedControls.add("agree");
        checkConsent(input, config, deny + accept, "stop:policy_required", true);
        config.blockedControls.clear();
    }

    private static void checkRemovalControls(Config config) throws Exception {
        String remove = node("", true, true).replace(" clickable=", " content-desc=\"删除\" resource-id=\"fixture:id/delete_archive\" long-clickable=\"true\" clickable=");
        for (String raw : new String[]{remove, remove.replace("clickable=\"true\"", "clickable=\"false\"").replace("content-desc=", "focusable=\"true\" content-desc=")}) {
            String xml = "<hierarchy>" + raw + "</hierarchy>";
            if (!NodeExplorer.SceneSnapshot.parse(config, PKG + "/.Main", xml, false).actions.isEmpty())
                throw new AssertionError("destructive button, long press or passive probe was offered");
            TouchExclusions exclusions = new TouchExclusions();
            exclusions.update(config, PKG + "/.Main", xml);
            if (!exclusions.blocks(20,20,20,20)) throw new AssertionError("destructive coordinate was reachable");
        }
        if (!SafetyActionPolicy.blocksGenericAction("", "", "fixture:id/btnDeleteArchive")
                || !SafetyActionPolicy.blocksGenericAction("", "Remove item", "fixture:id/icon")
                || !SafetyActionPolicy.blocksGenericAction("Delete record", "", "fixture:id/backspace")
                || SafetyActionPolicy.blocksGenericAction("", "删除", "fixture:id/key_backspace")
                || SafetyActionPolicy.blocksGenericAction("", "Delete previous character", "com.delete.example:id/key")
                || SafetyActionPolicy.blocksGenericAction("", "Cancel", "com.delete.example:id/button2"))
            throw new AssertionError("deletion evidence or character editing boundary");
    }

    private static void checkLanguageContent(Config config) throws Exception {
        String card = node("", true, true).replace(" clickable=", " resource-id=\"fixture:id/languageCollectionTile\" clickable=");
        String title = node("Introductory reading", true, false);
        String container = card.replace("/>", ">");
        String scene = "<hierarchy>" + container + title + "</node>"
                + card
                + container + node("Hidden lesson", false, false) + "</node>"
                + title
                + node("Open", true, true).replace(" clickable=", " resource-id=\"fixture:id/app_locale\" clickable=")
                + node("Choose", true, true).replace(" clickable=", " resource-id=\"fixture:id/displayLanguagePicker\" clickable=")
                + "</hierarchy>";
        NodeExplorer.SceneSnapshot snapshot = NodeExplorer.SceneSnapshot.parse(config, PKG + "/.Main", scene, false);
        if (snapshot.actions.size() != 1 || !"Introductory reading".equals(snapshot.actions.get(0).node.actionLabel()))
            throw new AssertionError("language content, missing titles or display-language settings were misclassified");
    }

    private static void checkVerificationFields(Config config) throws Exception {
        String field = "<node package=\"" + PKG + "\" class=\"android.widget.EditText\" editable=\"true\" enabled=\"true\""
                + " bounds=\"[0,0][200,80]\" ";
        for (String attrs : new String[]{"resource-id=\"fixture:id/smsCodeInput\"",
                "resource-id=\"fixture:id/verification_code\"", "hint=\"One-time code\""}) {
            String scene = "<hierarchy>" + field + attrs + "/></hierarchy>";
            if (!NodeExplorer.SceneSnapshot.parse(config, PKG + "/.Form", scene, false).actions.isEmpty())
                throw new AssertionError("verification field received generated input: " + attrs);
        }
        String postal = field + "resource-id=\"one.smscode:id/postalCode\" hint=\"Postal code\"/>";
        if (NodeExplorer.SceneSnapshot.parse(config, PKG + "/.Form", "<hierarchy>" + postal + "</hierarchy>", false).actions.isEmpty())
            throw new AssertionError("ordinary code field lost generated input");
    }

    private static void checkVerificationRequests(Config config) throws Exception {
        String activity = PKG + "/.Form";
        String root = "<hierarchy><node package=\"" + PKG + "\" bounds=\"[0,0][500,300]\">";
        for (String label : new String[]{"獲取驗證碼", "重新發送簡訊驗證碼", "发送验证码", "获取短信验证码",
                "Get verification code", "Request an OTP", "Send me a one-time code", "Resend code"}) {
            String button = node(label, true, true).replace(" clickable=", " long-clickable=\"true\" clickable=");
            for (String visible : new String[]{button, button.replace("text=", "content-desc=")}) {
                NodeExplorer.Node node = NodeExplorer.Node.parse(visible);
                String xml = root + visible + "</node></hierarchy>";
                if (node.ordinaryForwardTap() || !NodeExplorer.SceneSnapshot.parse(config, activity, xml, false).actions.isEmpty())
                    throw new AssertionError("verification request reached the ordinary candidate list: " + label);
            }
        }
        for (String label : new String[]{"Copy verification code", "Help requesting an OTP", "查看验证码帮助",
                "如何獲取驗證碼", "複製驗證碼", "验证码已发送", "Get code", "Request code"}) {
            String help = node(label, true, true).replace(" clickable=", " resource-id=\"example:id/send_verification_code\" clickable=");
            String xml = root + help + "</node></hierarchy>";
            if (NodeExplorer.SceneSnapshot.parse(config, activity, xml, false).actions.size() != 1)
                throw new AssertionError("informational or ambiguous control was suppressed: " + label);
        }

        String parent = node("Choices", true, true).replace("[10,10][30,30]", "[0,0][150,80]").replace("/>", ">");
        String other = node("Read guide", true, true).replace("[10,10][30,30]", "[200,10][300,80]");
        String label = node("獲取驗證碼", true, false);
        String live = root + parent + label + "</node>" + other + "</node></hierarchy>";
        NodeExplorer.SceneSnapshot observed = NodeExplorer.SceneSnapshot.parse(config, activity, live, false);
        if (observed.actions.size() != 1 || !"Read guide".equals(observed.actions.get(0).node.actionLabel()))
            throw new AssertionError("passive verification caption failed to protect the enclosing control");
        TouchExclusions exclusions = new TouchExclusions();
        exclusions.update(config, activity, live);
        if (!exclusions.blocks(75,40,75,40) || exclusions.blocks(250,40,250,40))
            throw new AssertionError("coordinate guard did not isolate the request control from its neighbor");
        String old = live.replace("獲取驗證碼", "Read guide");
        ShellInput input = new ShellInput() {
            @Override String executeCommand(long timeout, String... command) {
                throw new AssertionError("stale tap dispatched after the request caption appeared");
            }
        };
        input.touchObservation = (a, before) -> {
            input.exclusions.update(config, a, live);
            return live;
        };
        NodeExplorer explorer = new NodeExplorer(config, input);
        NodeExplorer.Action choice = NodeExplorer.Action.tap(NodeExplorer.Node.parse(parent), false);
        try {
            explorer.execute(choice, activity, "prior", old);
            throw new AssertionError("stale ordinary tap did not encounter the fresh request guard");
        } catch (java.io.IOException expected) {
            if (!expected.getMessage().contains("blocked control")) throw expected;
        }
    }

    private static void checkBillingControls(Config config) throws Exception {
        String activity = PKG + "/.Plans";
        String heading = node("Monthly", true, false).replace("[10,10][30,30]", "[0,0][100,20]");
        String card = node("", true, true).replace("[10,10][30,30]", "[0,50][500,130]").replace("/>", ">");
        String cta = node("试用&amp;订阅", true, false).replace("[10,10][30,30]", "[10,60][70,100]");
        String details = node("查看套餐", true, true).replace("[10,10][30,30]", "[0,160][500,230]");
        String root = "<hierarchy><node package=\"" + PKG + "\" bounds=\"[0,0][500,300]\">";
        String page = root + heading + card + cta + "</node>" + details + "</node></hierarchy>";
        NodeExplorer.SceneSnapshot snapshot = NodeExplorer.SceneSnapshot.parse(config, activity, page, true);
        if (snapshot.actions.size() != 1 || !"查看套餐".equals(snapshot.actions.get(0).node.actionLabel()))
            throw new AssertionError("price page did not retain its ordinary entry or exposed the billing submission");
        TouchExclusions exclusions = new TouchExclusions();
        exclusions.update(config, activity, page);
        if (!exclusions.blocks(250, 90, 250, 90) || !exclusions.blocks(250, 0, 250, 150) || exclusions.blocks(250, 190, 250, 190))
            throw new AssertionError("touch or swipe reached the billing control or its owner");
        String subscribe = node("Subscribe", true, true);
        String feed = root + subscribe + node("$4.99", false, false) + "</node></hierarchy>";
        if (NodeExplorer.SceneSnapshot.parse(config, activity, feed, true).actions.size() != 1)
            throw new AssertionError("ordinary subscribe action used a hidden price or weak scene evidence");
        if (!SafetyActionPolicy.submitsBilling("单次购买") || !SafetyActionPolicy.submitsBilling("Start free trial")
                || SafetyActionPolicy.submitsBilling("订阅管理") || SafetyActionPolicy.submitsBilling("View subscription plans"))
            throw new AssertionError("submission and plan navigation labels overlap");
        for (String label : new String[]{"使用US$4.49购买", "以4,49 €購買", "支付￥12", "Buy now for US$4.49", "Pay 7 CAD$"}) {
            String onlyButton = root + node(label, true, true) + "</node></hierarchy>";
            exclusions.update(config, activity, onlyButton);
            if (!NodeExplorer.SceneSnapshot.parse(config, activity, onlyButton, false).actions.isEmpty() || !exclusions.blocks(20, 20, 20, 20))
                throw new AssertionError("priced submission was reachable: " + label);
        }
        for (String label : new String[]{"Compare US$4.49 vs US$12", "Learn how to buy for $4.49", "查看使用US$4.49购买的商品"}) {
            String info = root + node(label, true, true) + "</node></hierarchy>";
            exclusions.update(config, activity, info);
            if (NodeExplorer.SceneSnapshot.parse(config, activity, info, true).actions.size() != 1 || exclusions.blocks(20, 20, 20, 20))
                throw new AssertionError("price information was blocked: " + label);
        }
    }

    private static void checkBackdropPress(Config config, Input input) throws Exception {
        String activity = PKG + "/.Content";
        String attrs = "<node package=\"" + PKG + "\" enabled=\"true\" ";
        String bounds = "bounds=\"[0,10][400,810]\"";
        String root = "<hierarchy>" + attrs + bounds + ">";
        String backdrop = attrs + "resource-id=\"mask\" clickable=\"true\" long-clickable=\"true\" " + bounds + "/>";
        String panel = attrs + "bounds=\"[0,210][400,810]\">" + attrs
                + "bounds=\"[120,310][290,510]\" clickable=\"true\" text=\"Details\"/></node>";
        String suffix = "</node></hierarchy>";
        String xml = root + panel + backdrop + suffix;
        NodeExplorer explorer = new NodeExplorer(config, input);
        config.blockedRegions.add(new String[]{TouchExclusions.canonical(activity), "text", "Details"});
        try {
            for (String tree : new String[]{xml, root + backdrop + panel + suffix}) {
                NodeExplorer.SceneSnapshot scene = NodeExplorer.SceneSnapshot.parse(config, activity, tree, false);
                if (scene.actions.size() != 2) throw new AssertionError("expected both backdrop presses");
                for (NodeExplorer.Action a : scene.actions) {
                    if (!a.node.value("resource-id").equals("mask") || a.node.centerY() != 410)
                        throw new AssertionError("backdrop identity or geometry changed");
                    explorer.execute(a, activity, scene.id, tree);
                    if (input.lastX != 200 || input.lastY != 110) throw new AssertionError("press hit the panel");
                }
            }
            String full = xml.replace("[0,210][400,810]", "[0,10][400,810]");
            if (!NodeExplorer.SceneSnapshot.parse(config, activity, full, false).actions.isEmpty())
                throw new AssertionError("fully occluded backdrop was offered");
            String blocked = root + panel + backdrop + attrs + "text=\"Excluded\" bounds=\"[180,90][220,130]\"/>" + suffix;
            config.blockedRegions.add(new String[]{TouchExclusions.canonical(activity), "text", "Excluded"});
            if (!NodeExplorer.SceneSnapshot.parse(config, activity, blocked, false).actions.isEmpty())
                throw new AssertionError("exclusions did not use the actual backdrop press point");
        } finally {
            config.blockedRegions.clear();
        }
    }

    private static void checkStartupLanguage(Config config) throws Exception {
        String title = node("Langue de l’application", true, false).replace("widget.Button", "widget.TextView");
        String german = node("Deutsch", true, true).replace("[10,10][30,30]", "[10,70][130,100]")
                .replace("widget.Button", "widget.RadioButton").replace("clickable=", "checked=\"true\" clickable=");
        String french = node("Français", true, true).replace("[10,10][30,30]", "[10,35][130,65]")
                .replace("widget.Button", "widget.RadioButton");
        String confirm = node("Continuer", true, true).replace("[10,10][30,30]", "[10,115][130,145]");
        String xml = "<hierarchy>" + title + german + french + confirm + "</hierarchy>";
        String activity = PKG + "/.LanguageActivity";
        for (String[] example : new String[][]{
                {activity, xml, "Continuer"},
                {activity, xml.replace("checked=\"true\"", "selected=\"true\""), "Continuer"},
                {activity, xml.replace("checked=\"true\"", "checked=\"false\""), "Français"},
                {activity, xml.replace(french, french.replace("clickable=", "checked=\"true\" clickable=")), ""},
                {activity, xml.replace(confirm, confirm + confirm.replace("Continuer", "Suivant").replace("[10,115][130,145]", "[10,150][130,180]")), ""},
                {PKG + "/.Settings", xml, ""},
                {"com.android.settings/.Main", xml, ""},
                {PKG + "/.Welcome", xml.replace("Langue de l’application", "Quelles langues apprenez-vous ?"), ""},
                {PKG + "/.Welcome", xml.replace(title, ""), "Continuer"},
                {PKG + "/.Main", xml.replace(title, ""), ""},
        }) {
            NodeExplorer.SceneSnapshot snapshot = NodeExplorer.SceneSnapshot.parse(config, example[0], example[1], false);
            NodeExplorer.SceneState state = new NodeExplorer.SceneState(snapshot);
            state.activity = example[0];
            NodeExplorer explorer = new NodeExplorer(config, new Input());
            NodeExplorer.Action choice = explorer.nextUntried(state, snapshot.id, snapshot.semanticId, snapshot.cycleId, example[0]);
            String actual = choice == null ? "" : choice.node.actionLabel();
            if (!example[2].equals(actual)) throw new AssertionError(example[0] + " expected '" + example[2] + "' got '" + actual + "'");
        }
    }

    private static void checkVisibleBackChoice() throws Exception {
        Config config = new Config();
        config.packageName = PKG;
        String activity = PKG + "/.Document";
        String back = node("", true, true).replace("text=\"\"", "content-desc=\"Navigate up\"");
        String details = node("Browse records", true, true).replace("[10,10][30,30]", "[10,50][130,90]");
        String list = node("Read notes", true, true).replace("[10,10][30,30]", "[10,110][130,150]");
        String root = "<hierarchy><node package=\"" + PKG + "\" bounds=\"[0,0][200,200]\">" + back;
        String end = "</node></hierarchy>";
        String[] alternatives = {details, details.replace("text=", "content-desc="), "",
                details.replace("Browse records", "").replace("text=", "resource-id=\"sample:id/open_item\" text="),
                details.replace("Browse records", "Subscribe"), details.replace("Browse records", "Confirm"),
                details.replace("Browse records", "Sign in"), details.replace("clickable=", "checkable=\"true\" clickable="),
                details.replace("widget.Button", "widget.EditText"), details.replace("Browse records", "Image"),
                details.replace("Browse records", "Reward video"), details.replace("clickable=", "selected=\"true\" clickable=")};
        for (int i = 0; i < alternatives.length; i++) {
            String xml = root + alternatives[i] + end;
            NodeExplorer.SceneSnapshot snapshot = NodeExplorer.SceneSnapshot.parse(config, activity, xml, false);
            chooseSeedThatSelectsBack(config, snapshot, activity);
            Input input = new Input();
            NodeExplorer explorer = new NodeExplorer(config, input);
            if (explorer.act(activity, false, xml) != NodeExplorer.ActResult.EXECUTED
                    || input.taps != 1 || input.lastY != (i < 2 ? 70 : 20))
                throw new AssertionError("wrong dispatched point for Back with alternative " + alternatives[i]);
            if (i == 0 && (new NodeExplorer(config, input).act(activity, true, xml) != NodeExplorer.ActResult.EXECUTED || input.lastY != 20))
                throw new AssertionError("Back was displaced on a paywall");
        }

        String offered = root + details + end;
        NodeExplorer.SceneSnapshot original = NodeExplorer.SceneSnapshot.parse(config, activity, offered, false);
        boolean retried = false;
        for (int seed = 0; seed < 256 && !retried; seed++) {
            config.seed = seed;
            Input input = new Input();
            NodeExplorer probe = new NodeExplorer(config, input);
            NodeExplorer.SceneState state = new NodeExplorer.SceneState(original);
            if (!probe.nextUntried(state, original.id, original.semanticId, original.cycleId, activity).isVisibleBack()) continue;
            probe.scheduler.select(original.actions, activity); // Consume the selection ordinal used by the replacement.
            if (!probe.nextUntried(state, original.id, original.semanticId, original.cycleId, activity).isVisibleBack()) continue;
            NodeExplorer explorer = new NodeExplorer(config, input);
            String[] fresh = {root + details + node("Pay now", true, false) + end};
            input.touchObservation = (a, before) -> fresh[0];
            if (explorer.act(activity, false, offered) != NodeExplorer.ActResult.WAITING || input.taps != 0)
                throw new AssertionError("a changed scene with the same target received the replacement");
            fresh[0] = offered;
            if (explorer.act(activity, false, offered) != NodeExplorer.ActResult.EXECUTED || input.taps != 1 || input.lastY != 70)
                throw new AssertionError("dispatch rejection consumed the page's one successful replacement");
            retried = true;
        }
        if (!retried) throw new AssertionError("did not exercise a replacement after a rejected dispatch");

        String xml = root + details + list + end;
        NodeExplorer.SceneSnapshot snapshot = NodeExplorer.SceneSnapshot.parse(config, activity, xml, false);
        // Both original draws must select Back. After one successful replacement, a
        // second untouched business control must not displace it again on this page.
        for (int seed = 0; seed < 256; seed++) {
            config.seed = seed;
            Input input = new Input();
            NodeExplorer probe = new NodeExplorer(config, input);
            NodeExplorer.SceneState state = new NodeExplorer.SceneState(snapshot);
            if (!probe.nextUntried(state, snapshot.id, snapshot.semanticId, snapshot.cycleId, activity).isVisibleBack()) continue;
            NodeExplorer explorer = new NodeExplorer(config, input);
            if (explorer.act(activity, false, xml) != NodeExplorer.ActResult.EXECUTED || input.lastY == 20)
                throw new AssertionError("a fresh forward tap was not dispatched");
            NodeExplorer resumed = new NodeExplorer(config, input);
            resumed.inheritHistory(explorer);
            NodeExplorer check = new NodeExplorer(config, input);
            check.inheritHistory(resumed);
            if (!check.nextUntried(resumed.scenes.get(snapshot.id), snapshot.id, snapshot.semanticId, snapshot.cycleId, activity).isVisibleBack()) continue;
            if (resumed.act(activity, false, xml) != NodeExplorer.ActResult.EXECUTED || input.lastY != 20)
                throw new AssertionError("a second business control displaced Back on the same page");
            return;
        }
        throw new AssertionError("did not exercise a second Back draw");
    }

    private static void chooseSeedThatSelectsBack(Config config, NodeExplorer.SceneSnapshot page, String activity) {
        for (int seed = 0; seed < 256; seed++) {
            config.seed = seed;
            NodeExplorer explorer = new NodeExplorer(config, new Input());
            NodeExplorer.Action initial = explorer.nextUntried(new NodeExplorer.SceneState(page), page.id, page.semanticId, page.cycleId, activity);
            if (initial != null && initial.isVisibleBack()) return;
        }
        throw new AssertionError("could not reproduce an ordinary Back draw");
    }

    private static void checkFloatingWindow(Config config) throws Exception {
        String activity = PKG + "/.Document";
        String window = "<node package=\"" + PKG + "\" window-id=\"71\" window-type=\"1\" window-layer=\"0\" bounds=\"[0,0][700,600]\"";
        String button = node("Close", true, true).replace("[10,10][30,30]", "[100,200][620,300]");
        String exposed = button.replace("/>", " visible-bounds=\"[100,200][220,300]\"/>");
        String occluded = button.replace("visible-to-user=\"true\"", "visible-to-user=\"false\"").replace("/>", " visible-bounds=\"[0,0][0,0]\"/>");
        String overlay = "<node package=\"another.owner\" window-id=\"82\" window-type=\"1\" window-layer=\"1\" bounds=\"[220,100][680,480]\"/>";
        String clear = "<hierarchy>" + window + ">" + button + "</node></hierarchy>";
        String prefix = "<hierarchy>" + overlay + window + " window-touch-guard=\"true\" visible-bounds=\"[0,0][220,600]\">";
        String suffix = node("Pay now", true, false) + "</node></hierarchy>";
        String partial = prefix + exposed + suffix, covered = prefix + occluded + suffix;
        Input input = new Input();
        String[] observed = {partial};
        input.touchObservation = (a, original) -> observed[0];
        NodeExplorer explorer = new NodeExplorer(config, input);
        NodeExplorer.Node control = NodeExplorer.Node.parse(exposed);
        NodeExplorer.Action selected = NodeExplorer.Action.tap(control, false);
        explorer.execute(selected, activity, "page", partial);
        if (input.taps != 1 || input.lastX != 160 || input.lastY != 250)
            throw new AssertionError("tap did not use the partially exposed control");
        if (InteractiveWindows.confirms(activity, partial, partial, control, 160, 250, 400, 250)
                || InteractiveWindows.confirms(activity, partial, partial, null, 160, 250, 160, 250)
                || InteractiveWindows.confirms(activity, clear, partial, NodeExplorer.Node.parse(button), 360, 250, 360, 250)
                || InteractiveWindows.confirms(activity, partial, partial.replace("window-id=\"71\"", "window-id=\"99\""), control, 160, 250, 160, 250)
                || InteractiveWindows.confirms(activity, partial, partial.replace(overlay, overlay.replace("another.owner", PKG)), control, 160, 250, 160, 250)
                || InteractiveWindows.confirms(activity, partial, partial.replace(exposed, button), control, 160, 250, 160, 250)
                || !InteractiveWindows.confirms(activity, clear, clear, null, 160, 250, 500, 250)
                || InteractiveWindows.confirms(activity, clear, clear, null, 160, 250, 999, 250))
            throw new AssertionError("unsafe window ownership or swipe path");
        observed[0] = covered;
        try {
            explorer.execute(selected, activity, "page", partial);
            throw new AssertionError("stale tap reached a fully covered control");
        } catch (ShellInput.TouchChanged expected) {
            if (input.taps != 1) throw new AssertionError("stale tap was dispatched");
        }
        SpecialHandler specials = new SpecialHandler(config, input);
        if (!"skip".equals(specials.handle(activity, partial)) || input.taps != 1 || !specials.attempts.isEmpty())
            throw new AssertionError("stale special action dispatched or consumed recovery budget");
        observed[0] = partial;
        if (!"skip".equals(specials.handle(activity, partial)) || input.taps != 2 || input.lastX != 160)
            throw new AssertionError("uncovered special action did not resume");
    }

    private static void checkAdOwnership(Config config) {
        String sdk = "/com.google.android.gms.ads.AdActivity";
        String creative = "<hierarchy>" + node("Sponsored", true, false) + node("Close ad", true, true) + "</hierarchy>";
        String foreign = "example.other";
        for (String component : new String[]{sdk, "/.Feed"}) {
            String activity = foreign + component;
            int[] backs = {0};
            Input input = new Input() {
                @Override void key(String code) {
                    if (!"KEYCODE_BACK".equals(code)) throw new AssertionError(code);
                    backs[0]++;
                }
            };
            SpecialHandler handler = new SpecialHandler(config, input);
            String xml = creative.replace(PKG, foreign);
            if (!"external_package".equals(SpecialHandler.classifyEvidence(PKG, activity, xml))
                    || !"skip".equals(handler.preflight(activity)) || !"skip".equals(handler.handle(activity, xml))
                    || backs[0] != 2 || input.taps != 0 || handler.adEncounter != 0)
                throw new AssertionError("foreign advertising did not use external recovery for " + activity);
        }
        Input input = new Input();
        SpecialHandler handler = new SpecialHandler(config, input);
        String owned = PKG + sdk;
        if (!"ad".equals(SpecialHandler.classifyEvidence(PKG, owned, creative)) || handler.preflight(owned) != null
                || !"skip".equals(handler.handle(owned, creative)) || input.taps != 1 || handler.adEncounter != 1)
            throw new AssertionError("target-owned SDK activity did not use advertising handling");
    }

    private static void checkAdOutcome(Config config) {
        String ad = PKG + "/com.google.android.gms.ads.AdActivity", store = "fixture.store/.Listing";
        String first = node("Close", true, true);
        String other = first.replace("Close", "Dismiss").replace("[10,10][30,30]", "[950,20][990,60]");
        String root = "<hierarchy><node package=\"" + PKG + "\" bounds=\"[0,0][1080,2400]\">", end = "</node></hierarchy>";
        Input input = new Input();
        SpecialHandler handler = new SpecialHandler(config, input);
        handler.handle(ad, root + first + end);
        handler.observeAdForeground(store);
        handler.attemptAt.clear();
        handler.handle(ad, root + first + other + end);
        if (input.taps != 2 || input.lastX != 970) throw new AssertionError("external ad exit retried or sibling exit suppressed");
        handler.observeAdForeground(PKG + "/.Feed");
        handler.attemptAt.clear();
        handler.handle(ad, root + first + end);
        if (input.taps != 2 || !handler.suppressRandom) throw new AssertionError("no-exit ad did not enter bounded recovery");
        handler.adWaitStarted.put(ad, 1L);
        handler.handle(ad, root + node("Countdown 2", true, false) + end);
        handler.adWaitStarted.put(ad, 1L);
        while (handler.recovery.reserveColdStart()) { /* consume the test's cold launch budget */ }
        String outcome = handler.handle(ad, root + node("Countdown 1", true, false) + end);
        if (!("stop:" + ExplorationRecovery.STALLED).equals(outcome))
            throw new AssertionError("dynamic countdown text reset the encounter's Back budget");
        String key = "fixture";
        AdTapFeedback memory = new AdTapFeedback();
        memory.dispatched(key, ad, "", 2, 10);
        if (memory.observe(store, PKG, 3, 11) != null) throw new AssertionError("intervening input was attributed");
        memory.dispatched(key, ad, "", 2, 10);
        if (memory.observe(store, PKG, 2, 11 + AdTapFeedback.OBSERVE_MILLIS) != null) throw new AssertionError("late handoff was attributed");
        memory.dispatched(key, ad, "", 2, 10);
        memory.observe(PKG + "/.Feed", PKG, 2, 20);
        if (memory.observe(store, PKG, 2, 30) != null) throw new AssertionError("handoff after business activity was attributed");
        NodeExplorer.Node n = NodeExplorer.Node.parse(first);
        memory.dispatched(memory.controlKey(ad, "interstitial", n), ad, "", 2, 10);
        if (memory.observe(store, PKG, 2, 11) == null || !memory.blocked(ad, "interstitial", n, 12)
                || memory.blocked(ad, "rewarded_video", n, 12) || memory.blocked(ad, "interstitial", n, 12 + AdTapFeedback.RETRY_MILLIS))
            throw new AssertionError("candidate cooldown, context or expiry changed");
    }

    private static void checkAdLinks(Config config) {
        String activity = PKG + "/com.google.android.gms.ads.AdActivity";
        String root = "<hierarchy><node package=\"" + PKG + "\" bounds=\"[0,0][1080,2400]\">";
        for (String attrs : new String[]{"resource-id=\"https://fixture.invalid/close\" text=\"Close\"",
                "text=\"payload%23Intent%3Bscheme%3Dhttps%3Bpackage%3Dfixture%3Bend\"",
                "content-desc=\"https%3A%2F%2Ffixture.invalid/close\" resource-id=\"fixture:id/close_button\"",
                "text=\"Play now\" resource-id=\"fixture-42\""}) {
            String image = "<node package=\"" + PKG + "\" class=\"android.widget.ImageView\" enabled=\"true\" clickable=\"true\" bounds=\"[48,48][132,132]\" " + attrs + "/>";
            Input input = new Input();
            String result = new SpecialHandler(config, input).handle(activity, root + image + "</node></hierarchy>");
            if (!"skip".equals(result) || input.taps != 0) throw new AssertionError("ad entry was tapped: " + attrs);
            String close = node("Close", true, true).replace("[10,10][30,30]", "[950,20][990,60]");
            new SpecialHandler(config, input).handle(activity, root + image + close + "</node></hierarchy>");
            if (input.taps != 1 || input.lastX != 970) throw new AssertionError("legitimate sibling exit was missed");
        }
    }

    public static void main(String[] args) throws Exception {
        Config config = new Config();
        config.packageName = PKG;
        Input input = new Input();
        checkAdLinks(config);
        checkAdOwnership(config);
        checkAdOutcome(config);
        checkVisibleBackChoice();
        checkFloatingWindow(config);
        checkBackdropPress(config, input);
        checkRemovalControls(config);
        checkLanguageContent(config);
        checkStartupLanguage(config);
        checkVerificationFields(config);
        checkVerificationRequests(config);
        checkBillingControls(config);
        checkNamespaceIsolation(input);
        checkConsentDecisions(input, config);
        String close = node("Close",true,true), edit = node("Edit",true,true), pay = node("Pay now",true,false);
        String foreground = "<node package=\"example.target\" window-focused=\"true\" window-active=\"true\" bounds=\"[0,0][200,200]\">" + close + "</node>";
        String background = "<node package=\"example.target\" window-focused=\"false\" window-active=\"false\" bounds=\"[0,0][200,200]\">" + edit + pay + "</node>";
        check(input, config, close + node("Pay now",false,false), 1, false);
        check(input, config, close + pay, 1, true);
        check(input, config, foreground + background, 1, false);
        check(input, config, background + foreground, 1, false);
        String panel = foreground.replace("=\"true\" window-active=\"true\"", "=\"false\" window-active=\"false\" window-type=\"1\" window-layer=\"3\"");
        String activity = background.replace("=\"false\" window-active=\"false\"", "=\"true\" window-active=\"true\" window-type=\"1\" window-layer=\"0\"");
        check(input, config, panel + activity, 1, false);
        check(input, config, activity + panel, 1, false);
        check(input, config, foreground + background.replace("[0,0][200,200]","[200,0][400,200]").replace("[10,10][30,30]","[210,10][230,30]"), 2, true);
        SafeTouchRegion portrait = input.safeTouchRegion("<hierarchy/>");
        input.rotation = 1;
        SafeTouchRegion landscape = input.safeTouchRegion("<hierarchy/>");
        SafeTouchRegion snapshot = input.safeTouchRegion("<hierarchy rotation=\"1\" screen-width=\"800\" screen-height=\"600\"/>");
        if (portrait.width != 1080 || portrait.height != 2400 || landscape.width != 2400 || landscape.height != 1080
                || snapshot.width != 800 || snapshot.height != 600 || landscape.xPermille(1200) != 500)
            throw new AssertionError("geometry did not match the current observation");
        System.out.println("WindowInputTest passed");
    }
}
