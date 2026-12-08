package com.openatx.xtest.nova.runner;

import java.util.*;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Handles ads, billing, permissions and external-system interruptions before exploration input. */
final class SpecialHandler {
    private static final int MAX_EXTERNAL_RECOVERIES = 3;
    private static final String[] PERMISSION_PACKAGES = LexiconConfig.current().pkgArray("permissionControllers");
    private static final String[] REVIEW_PACKAGES = LexiconConfig.current().pkgArray("reviewControllers");
    private static final String[] SYSTEM_PICKER_PACKAGES = LexiconConfig.current().pkgArray("systemPickers");
    private static final String[] SYSTEM_SETTINGS_PACKAGES = LexiconConfig.current().pkgArray("systemSettings");
    private static final LexiconConfig.TermMatcher CONSENT_MATCHER = LexiconConfig.current().sceneMatcher("consentMarkers");
    private static final LexiconConfig.TermMatcher CONSENT_INTENT_MATCHER = LexiconConfig.current().sceneMatcher("consentIntentMarkers");
    private static final Set<String> CONSENT_ACCEPT = LexiconConfig.current().sceneSet("consentAcceptLabels");
    private static final Set<String> CONSENT_DECLINE = LexiconConfig.current().sceneSet("consentDeclineLabels");
    private static final String[] PERMISSION_TARGETS = LexiconConfig.current().sceneArray("permissionAllowTargets");
    private static final String[] PERMISSION_ALLOW_IDS = LexiconConfig.current().pkgArray("permissionAllowIds");
    private static final LexiconConfig.TermMatcher SUBSCRIPTION_MATCHER = LexiconConfig.current().sceneMatcher("paywallMarkers");
    private static final LexiconConfig.TermMatcher PAYWALL_HINTS_MATCHER = LexiconConfig.current().safetyMatcher("paywallHints");
    private static final LexiconConfig.TermMatcher BILLING_PERIOD_MATCHER = LexiconConfig.current().sceneMatcher("billingPeriodMarkers");
    static final Pattern CURRENCY_PRICE = Pattern.compile("\\p{Sc}\\s*[0-9]|[0-9][0-9.,]*\\s*\\p{Sc}");
    private static final LexiconConfig.TermMatcher REVIEW_MATCHER = LexiconConfig.current().sceneMatcher("reviewMarkers");
    private static final LexiconConfig.TermMatcher PURCHASE_MATCHER = LexiconConfig.current().safetyMatcher("purchaseMarkers");
    static final String[] TARGET_PURCHASE_CONFIRMATION_MARKERS = LexiconConfig.current().safetyArray("targetPurchaseConfirmationMarkers");
    private static final LexiconConfig.TermMatcher TARGET_PURCHASE_CONFIRMATION_MATCHER = LexiconConfig.current().safetyMatcher("targetPurchaseConfirmationMarkers");
    private static final LexiconConfig.TermMatcher BILLING_ERROR_MATCHER = LexiconConfig.current().sceneMatcher("billingErrorMarkers");
    private static final String[] BILLING_ERROR_TARGETS = LexiconConfig.current().sceneArray("billingErrorTargets");
    private static final String[] DISMISS_TARGETS = LexiconConfig.current().sceneArray("dismissTargets");
    private static final LexiconConfig.TermMatcher HANDOFF_OR_PAYMENT_MATCHER = LexiconConfig.current().safetyMatcher("handoffOrPayment");
    private static final LexiconConfig.TermMatcher RESOLVER_MATCHER = LexiconConfig.current().sceneMatcher("resolverMarkers");
    private static final LexiconConfig.TermMatcher ONBOARDING_SKIP_MATCHER = LexiconConfig.current().sceneMatcher("onboardingSkipMarkers");
    private static final String[] ONBOARDING_FORWARD_MARKERS = LexiconConfig.current().sceneArray("onboardingForwardMarkers");
    private static final LexiconConfig.TermMatcher ONBOARDING_FORWARD_MATCHER = LexiconConfig.current().sceneMatcher("onboardingForwardMarkers");
    final Config config;
    final ShellInput input;
    final ExplorationRecovery recovery;
    final Map<String,Integer> attempts = new HashMap<>();
    final Map<String,Long> attemptAt = new HashMap<>();
    boolean adActive;
    int adEncounter;
    int lastSuppressedAdEncounter;
    final Map<String,Long> adWaitStarted = new HashMap<>();
    private AdTapFeedback adFeedback = new AdTapFeedback();
    boolean suppressRandom;
    boolean paywallContext;
    private String observedHierarchy;
    String pickerPhase = "";
    static final long EXHAUSTION_BACK_MILLIS = 8_000L;
    boolean exhaustionBackPending;
    String exhaustionBackActivity = "";
    String exhaustionBackSemantic = "";
    boolean externalTaskReset;
    long exhaustionBackUntil;

    SpecialHandler(Config config, ShellInput input) { this(config, input, new ExplorationRecovery()); }

    private SpecialHandler(Config config, ShellInput input, ExplorationRecovery recovery) {
        this.config = config;
        this.input = input;
        this.recovery = recovery;
    }

    static SpecialHandler succeeding(SpecialHandler previous, Config config, ShellInput input) {
        SpecialHandler next = new SpecialHandler(config, input, previous == null ? new ExplorationRecovery() : previous.recovery);
        if (previous != null) {
            next.adFeedback = previous.adFeedback;
            next.exhaustionBackPending = previous.exhaustionBackPending;
            next.exhaustionBackActivity = previous.exhaustionBackActivity;
            next.exhaustionBackSemantic = previous.exhaustionBackSemantic;
            next.exhaustionBackUntil = previous.exhaustionBackUntil;
            next.externalTaskReset = previous.externalTaskReset;
        }
        return next;
    }

    void noteExhaustionBack(String activity, String semantic) {
        exhaustionBackPending = true;
        exhaustionBackActivity = activity == null ? "" : activity;
        exhaustionBackSemantic = semantic;
        exhaustionBackUntil = System.currentTimeMillis() + EXHAUSTION_BACK_MILLIS;
    }

    void observeAfterExhaustionBack(String semantic, boolean acted) {
        if (exhaustionBackPending && (acted || (!semantic.isEmpty() && !exhaustionBackSemantic.isEmpty()
                && !semantic.equals(exhaustionBackSemantic)))) {
            exhaustionBackPending = false;
        }
    }

    /** The same page keeps the pending cold start until the clock expires. Another in-app page clears it. */
    static boolean keepsExhaustionBack(String leftActivity, String currentActivity, long now, long until) {
        if (now >= until) return false;
        if (currentActivity == null || currentActivity.isEmpty()) return true;
        return currentActivity.equals(leftActivity == null ? "" : leftActivity);
    }

    /** System home processes. Matched as a whole package, not as a name fragment. */
    static final Set<String> SYSTEM_LAUNCHER_PACKAGES = new HashSet<>(Arrays.asList(
            "com.android.launcher",
            "com.android.launcher3",
            "com.google.android.apps.nexuslauncher",
            "com.sec.android.app.launcher",
            "com.miui.home",
            "com.mi.android.globallauncher",
            "com.huawei.android.launcher",
            "com.hihonor.android.launcher",
            "com.oppo.launcher",
            "net.oneplus.launcher",
            "com.bbk.launcher2",
            "com.vivo.launcher",
            "com.transsion.hilauncher",
            "com.transsion.xoslauncher",
            "com.transsion.itel.launcher",
            "com.motorola.launcher3",
            "com.nothing.launcher",
            "com.lge.launcher2",
            "com.lge.launcher3",
            "com.asus.launcher",
            "com.sonymobile.home",
            "com.sonyericsson.home",
            "com.htc.launcher",
            "com.meizu.flyme.launcher",
            "cn.nubia.launcher",
            "com.zte.mifavor.launcher",
            "com.zui.launcher",
            "com.lenovo.launcher",
            "com.smartisanos.launcher",
            "com.blackshark.launcher"
    ));

    static boolean isLauncherSurface(String foreground, String activity) {
        String pkg = foreground == null ? "" : foreground.toLowerCase(Locale.ROOT);
        if (pkg.endsWith(".home") || launcherSegment(lastPackageSegment(pkg)) || SYSTEM_LAUNCHER_PACKAGES.contains(pkg)) return true;
        if (SafetyActionPolicy.activitySimpleName(activity).endsWith("activitylauncher")) return false;
        String name = SafetyActionPolicy.activitySimpleName(activity);
        return "home".equals(name) || "homeactivity".equals(name) || "launcher".equals(name)
                || "launcheractivity".equals(name) || launcherSegment(name);
    }

    static String lastPackageSegment(String pkg) {
        if (pkg == null || pkg.isEmpty()) return "";
        int dot = pkg.lastIndexOf('.');
        return dot >= 0 ? pkg.substring(dot + 1) : pkg;
    }

    static boolean launcherSegment(String segment) {
        if (segment == null || segment.isEmpty()) return false;
        int index = segment.lastIndexOf("launcher");
        if (index < 0) return false;
        String rest = segment.substring(index + "launcher".length());
        for (int i = 0; i < rest.length(); i++) {
            char value = rest.charAt(i);
            if (value < '0' || value > '9') return false;
        }
        return true;
    }

    /** An exhaustion BACK that lands on the launcher must cold-start. A normal home visit only resumes. */
    static boolean coldStartAfterExhaustionBack(boolean exhaustionBackPending, boolean launcher) {
        return exhaustionBackPending && launcher;
    }

    static boolean permissionSurface(String activity, String page) {
        if (!contains(PERMISSION_PACKAGES, activityPackage(activity))) return false;
        String name = SafetyActionPolicy.activitySimpleName(activity);
        if ("grantpermissionsactivity".equals(name) || "requestpermissionsactivity".equals(name)
                || "permissionrequestactivity".equals(name) || "permissiondialogactivity".equals(name)
                || "requestpermissionactivity".equals(name) || "grantpermissionactivity".equals(name)) return true;
        return page.contains(":id/permission_allow") && (page.contains(":id/permission_deny") || page.contains(":id/permission_message"));
    }

    /** Pure classifier for post-coordinate evidence. It never authorizes or performs an action. */
    static String classifyEvidence(String targetPackage, String activity, String xml) {
        String foreground = activityPackage(activity);
        String page = visibleText(foreground, xml);
        if (!targetPackage.equals(foreground)) {
            if (permissionSurface(activity, page)) return "permission";
            if (contains(SYSTEM_PICKER_PACKAGES, foreground)) return "system_picker";
            if (contains(SYSTEM_SETTINGS_PACKAGES, foreground)) return "system_settings";
            if (contains(REVIEW_PACKAGES, foreground)) return PURCHASE_MATCHER.containsIn(page) ? "purchase_confirmation" : "review";
            if ("android".equals(foreground)) return "system_resolver";
            return "external_package";
        }
        if (AdScenePolicy.isKnownActivity(activity) || AdScenePolicy.hasContentEvidence(page)) return "ad";
        if (TARGET_PURCHASE_CONFIRMATION_MATCHER.containsIn(page)) return "purchase_confirmation";
        if (CONSENT_MATCHER.containsIn(page) && CONSENT_INTENT_MATCHER.containsIn(page)
                && consentControls(xml, foreground, Collections.<String>emptyList()).hasDecision) return "consent";
        if (isSubscriptionOffer(activity, page)) return "paywall";
        if (hasSkipAndContinue(page)) return "onboarding";
        if (PAYWALL_HINTS_MATCHER.containsIn(page)) return "paywall";
        return "";
    }

    static String adAttemptKey(int encounter, String activity, String phase) {
        return "ad|" + encounter + "|" + (activity == null ? "" : activity) + "|" + phase;
    }

    static String visibleText(String foreground, String xml) {
        if (xml == null || xml.isEmpty()) return "";
        if (!xml.contains("<")) return xml.toLowerCase(Locale.ROOT);
        Matcher tags = NodeExplorer.NODE_TAG.matcher(InteractiveWindows.forInput(xml));
        StringBuilder text = new StringBuilder();
        while (tags.find()) {
            if (tags.group().startsWith("</")) continue;
            Map<String,String> attrs = NodeExplorer.Node.attributes(tags.group());
            String pkg = attrs.getOrDefault("package", "");
            if (!pkg.isEmpty() && !foreground.equals(pkg) || "false".equals(attrs.get("visible-to-user"))) continue;
            text.append(' ').append(NodeExplorer.Node.controlEvidence(attrs));
        }
        return text.toString();
    }

    private static boolean isSubscriptionOffer(String activity, String page) {
        return SafetyActionPolicy.activitySimpleName(activity).contains("paywall")
                || SUBSCRIPTION_MATCHER.containsIn(page)
                || (BILLING_PERIOD_MATCHER.containsIn(page) && CURRENCY_PRICE.matcher(page).find());
    }

    // This only qualifies an alternative to Back. Ordinary sampling has its own policy.
    static boolean sensitiveForwardTap(NodeExplorer.Node node) {
        String evidence = node.controlEvidence();
        if (AdScenePolicy.hasContentEvidence(evidence) || AdScenePolicy.hasRewardEvidence(evidence)
                || HANDOFF_OR_PAYMENT_MATCHER.containsIn(evidence) || SUBSCRIPTION_MATCHER.containsIn(evidence)
                || PAYWALL_HINTS_MATCHER.containsIn(evidence) || TARGET_PURCHASE_CONFIRMATION_MATCHER.containsIn(evidence)) return true;
        for (String raw : new String[]{node.value("text"), node.value("content-desc"), SafetyActionPolicy.resourceEntry(node.value("resource-id"))}) {
            String label = SafetyActionPolicy.normalizeLabel(raw);
            if (contains(DISMISS_TARGETS, label) || "icon".equals(label) || "image".equals(label) || "button".equals(label) || SafetyActionPolicy.billingEvidence(label)
                    || SafetyActionPolicy.confirmsIrreversibleAction(label) || SafetyActionPolicy.submitsBilling(label)) return true;
        }
        return false;
    }

    private static boolean hasSkipAndContinue(String page) {
        return ONBOARDING_SKIP_MATCHER.containsIn(page) && ONBOARDING_FORWARD_MATCHER.containsIn(page);
    }

    String preflight(String activity) {
        try {
            long now = System.currentTimeMillis();
            if (exhaustionBackPending && now >= exhaustionBackUntil) {
                exhaustionBackPending = false;
                exhaustionBackActivity = "";
            }
            String foreground = activityPackage(activity);
            if (activity == null || activity.isEmpty() || foreground.isEmpty()) return "skip";
            if (!contains(SYSTEM_PICKER_PACKAGES, foreground)) pickerPhase = "";
            if (Main.systemHandoff(activity)) return null;
            if (config.packageName.equals(foreground)) {
                if (exhaustionBackPending && !keepsExhaustionBack(exhaustionBackActivity, activity, now, exhaustionBackUntil)) {
                    exhaustionBackPending = false;
                    exhaustionBackActivity = "";
                }
                resetExternalRecoveryBudget();
            }
            boolean knownController = contains(PERMISSION_PACKAGES, foreground) || contains(REVIEW_PACKAGES, foreground) ||
                    contains(SYSTEM_PICKER_PACKAGES, foreground) || contains(SYSTEM_SETTINGS_PACKAGES, foreground) || "android".equals(foreground);
            if (!config.packageName.equals(foreground) && !knownController) return recoverExternal(activity, "external_package");
            if (!config.packageName.equals(foreground) && contains(SYSTEM_PICKER_PACKAGES, foreground)) return handlePicker(activity);
            if (contains(SYSTEM_SETTINGS_PACKAGES, foreground)) return recoverExternal(activity, "system_settings");
        } catch (Exception error) {
            emit("special_fallback", activity, "unknown", "safe", ",\"error\":\"" + Guard.escape(String.valueOf(error.getMessage())) + "\"");
        }
        return null;
    }

    void observeAdForeground(String activity) {
        String fields = adFeedback.observe(activity, config.packageName, input.inputSequence, CoordinateActionEvidence.elapsedRealtimeMillis());
        if (fields != null) emit("ad_external_landing", activity, "ad", "dismiss", fields);
    }

    String handle(String activity, String xml) {
        observedHierarchy = xml;
        suppressRandom = false;
        paywallContext = false;
        try {
            String foreground = activityPackage(activity);
            boolean permissionHost = contains(PERMISSION_PACKAGES, foreground);
            boolean review = contains(REVIEW_PACKAGES, foreground);
            boolean external = !config.packageName.equals(foreground);
            boolean systemPicker = external && contains(SYSTEM_PICKER_PACKAGES, foreground);
            boolean systemSettings = external && isSystemSettings(foreground);
            boolean potentialResolver = external && "android".equals(foreground);
            if (external && !permissionHost && !review && !systemPicker && !systemSettings && !potentialResolver) {
                return recoverExternal(activity, "external_package");
            }
            List<NodeExplorer.Node> nodes = new ArrayList<>();
            StringBuilder page = new StringBuilder();
            Matcher tags = NodeExplorer.NODE_TAG.matcher(InteractiveWindows.forInput(xml));
            while (tags.find()) {
                String tag = tags.group();
                if (tag.startsWith("</")) continue;
                NodeExplorer.Node node = NodeExplorer.Node.parse(tag);
                if (node == null || "false".equals(node.value("visible-to-user")) || (!node.value("package").isEmpty() && !foreground.equals(node.value("package")))) continue;
                nodes.add(node);
                page.append(' ').append(node.controlEvidence());
            }
            String normalizedPage = page.toString();
            String destructiveReason = external ? "" : destructiveConfirmation(activity, normalizedPage, nodes);
            if (!destructiveReason.isEmpty()) {
                suppressRandom = true;
                String key = "protected_confirmation|" + activity;
                int attempt = attempts.getOrDefault(key, 0);
                String reasonField = ",\"reason\":\"" + destructiveReason + "\"";
                String event = reasonField + ",\"attempt\":" + attempt;
                if (attempt >= 2) {
                    emit("destructive_context_blocked", activity, "protected_confirmation", "dismiss", event + ",\"gesture\":\"stop\"");
                    return "stop:" + ExplorationRecovery.STALLED;
                }
                attempts.put(key, attempt + 1);
                try {
                    input.key("KEYCODE_BACK");
                    emit("destructive_context_blocked", activity, "protected_confirmation", "dismiss",
                            reasonField + ",\"attempt\":" + (attempt + 1) + ",\"gesture\":\"back\"");
                    return "skip";
                } catch (Exception failure) {
                    emit("destructive_context_blocked", activity, "protected_confirmation", "dismiss", event + ",\"gesture\":\"stop\",\"error\":\"back_failed\"");
                    return "stop:" + ExplorationRecovery.STALLED;
                }
            }
            attempts.keySet().removeIf(key -> key.startsWith("protected_confirmation|"));
            if (systemPicker) {
                return handlePicker(activity);
            }
            if (systemSettings) {
                return recoverExternal(activity, "system_settings");
            }
            if (potentialResolver) {
                if (RESOLVER_MATCHER.containsIn(normalizedPage)) {
                    input.key("KEYCODE_BACK");
                    emit("special_action", activity, "system_resolver", "dismiss", ",\"gesture\":\"back\"");
                    return "skip";
                }
                return recoverExternal(activity, "external_package");
            }
            if (external && permissionHost) {
                if (permissionSurface(activity, normalizedPage)) return act(nodes, PERMISSION_TARGETS, "permission", "allow", activity, normalizedPage);
                return recoverExternal(activity, "external_package");
            }
            if (review) {
                if (REVIEW_MATCHER.containsIn(normalizedPage)) return act(nodes, DISMISS_TARGETS, "review", "dismiss", activity, normalizedPage);
                if (BILLING_ERROR_MATCHER.containsIn(normalizedPage)) return act(nodes, BILLING_ERROR_TARGETS, "billing_error", "dismiss", activity, normalizedPage);
                if (PURCHASE_MATCHER.containsIn(normalizedPage)) {
                    input.key("KEYCODE_BACK");
                    emit("special_action", activity, "purchase_confirmation", "dismiss", ",\"gesture\":\"back\"");
                    return "skip";
                }
                return recoverExternal(activity, "external_package");
            }
            if (!external && TARGET_PURCHASE_CONFIRMATION_MATCHER.containsIn(normalizedPage)) {
                return act(nodes, DISMISS_TARGETS, "purchase_confirmation", "dismiss", activity, normalizedPage);
            }
            if (!external && CONSENT_MATCHER.containsIn(normalizedPage) && CONSENT_INTENT_MATCHER.containsIn(normalizedPage)) {
                ConsentControls controls = consentControls(xml, foreground, config.blockedControls);
                if (controls.accept != null) return act(controls.accept, "consent", "accept", activity, normalizedPage);
                if (controls.hasDecision) {
                    emit("special_unhandled", activity, "consent", "accept", ",\"reason\":\"no_enabled_accept_control\"");
                    return "stop:policy_required";
                }
            }
            boolean adActivity = AdScenePolicy.isKnownActivity(activity);
            boolean detectedAd = adActivity || AdScenePolicy.hasContentEvidence(normalizedPage);
            if (detectedAd) {
                if (!adActive) { adActive = true; adEncounter++; }
                AdScenePolicy.Scene adScene = AdScenePolicy.classify(activity, normalizedPage);
                long observedAt = CoordinateActionEvidence.elapsedRealtimeMillis();
                nodes.removeIf(AdScenePolicy::hasLaunchURI);
                if (nodes.removeIf(node -> adFeedback.blocked(activity, adScene.type, node, observedAt)) && lastSuppressedAdEncounter != adEncounter) {
                    lastSuppressedAdEncounter = adEncounter;
                    emit("ad_candidate_suppressed", activity, "ad", "dismiss", ",\"reason\":\"recent_external_landing\"");
                }
                String source = "explicit_dismiss";
                NodeExplorer.Node target = AdScenePolicy.findExplicitDismiss(nodes, foreground, adScene.phase);
                if (target == null && !"confirm_exit".equals(adScene.phase)) {
                    target = find(nodes, DISMISS_TARGETS);
                    source = "generic_dismiss";
                    if (target == null && adActivity) {
                        target = AdScenePolicy.findCornerDismiss(nodes, foreground);
                        source = "corner_control";
                    }
                }
                if (target != null) {
                    adWaitStarted.remove(activity);
                    String phaseKey = adAttemptKey(adEncounter, activity, adScene.phase);
                    String result = actAt(target, AdScenePolicy.dismissX(target), target.centerY(), "ad", "dismiss", activity, normalizedPage, phaseKey, source, adScene);
                    emit("ad_transition", activity, "ad", "dismiss", ",\"adType\":\"" + adScene.type + "\",\"adPhase\":\"" + adScene.phase + "\"");
                    return result;
                }
                if (adActivity) {
                    long now = System.currentTimeMillis();
                    Long started = adWaitStarted.get(activity);
                    if (started == null) { started = now; adWaitStarted.put(activity, started); }
                    suppressRandom = true;
                    if (now - started < adScene.waitMillis) {
                        emit("special_wait", activity, "ad", "dismiss", ",\"adType\":\"" + adScene.type + "\",\"adPhase\":\"" + adScene.phase + "\",\"elapsedMillis\":" + (now - started) + ",\"limitMillis\":" + adScene.waitMillis);
                        return "skip";
                    }
                    adWaitStarted.remove(activity);
                    String attemptKey = "ad-back|" + adEncounter + "|" + activity;
                    int attempt = attempts.containsKey(attemptKey) ? attempts.get(attemptKey) : 0;
                    if (attempt >= 1) {
                        attempts.remove(attemptKey);
                        adWaitStarted.remove(activity);
                        adActive = false;
                        return relaunchTarget(activity, "ad", attemptKey, "dismiss_timeout_exhausted");
                    }
                    attempts.put(attemptKey, attempt + 1);
                    input.key("KEYCODE_BACK");
                    adWaitStarted.put(activity, now - Math.max(0L, adScene.waitMillis - 1500L));
                    emit("special_action", activity, "ad", "dismiss", ",\"gesture\":\"back\",\"reason\":\"dismiss_timeout\",\"attempt\":1,\"limit\":1,\"relaunchGraceMillis\":1500");
                    return "skip";
                }
            } else if (adActive) {
                resetAdRecoveryState();
            }
            boolean offer = isSubscriptionOffer(activity, normalizedPage);
            if (!offer && hasSkipAndContinue(normalizedPage)) {
                NodeExplorer.Node target = find(nodes, ONBOARDING_FORWARD_MARKERS);
                String key = "onboarding|" + NodeExplorer.SceneSnapshot.digest(normalizedPage);
                if (target != null && !attempts.containsKey(key)) return act(target, "onboarding", "advance", activity, normalizedPage);
                return swipe(nodes, activity, normalizedPage);
            }
            if (offer || (PAYWALL_HINTS_MATCHER.containsIn(normalizedPage) && !hasGuideAdvance(activity, nodes))) {
                suppressRandom = true;
                paywallContext = true;
            }
        } catch (ShellInput.TouchChanged changed) {
            emit("special_wait", activity, "window", "reobserve", ",\"reason\":\"window_touch_unconfirmed\"");
            return "skip";
        } catch (Exception error) {
            emit("special_fallback", activity, "unknown", "safe", ",\"error\":\"" + Guard.escape(String.valueOf(error.getMessage())) + "\"");
        }
        return null;
    }

    private static String destructiveConfirmation(String activity, String page, List<NodeExplorer.Node> nodes) {
        if (SafetyActionPolicy.accountRemovalIntent(SafetyActionPolicy.activitySimpleName(activity))) return "account_removal";
        if (!SafetyActionPolicy.irreversibleWarning(page)) return "";
        if (SafetyActionPolicy.accountRemovalIntent(page)) return "account_removal";
        for (NodeExplorer.Node node : nodes) {
            if (!node.actionable() || !node.validArea() || !"true".equals(node.value("enabled"))) continue;
            String label = node.withDescendantActionLabel(nodes).actionLabel();
            if (SafetyActionPolicy.confirmsIrreversibleAction(label)
                    || "true".equals(node.value("checkable")) && SafetyActionPolicy.irreversibleWarning(label)) return "irreversible_confirmation";
        }
        return "";
    }

    private static boolean hasGuideAdvance(String activity, List<NodeExplorer.Node> nodes) {
        if (!NodeExplorer.SceneSnapshot.hasOnboardingContext(activity, nodes)) return false;
        for (NodeExplorer.Node node : nodes) {
            if (node.validArea() && !"false".equals(node.value("visible-to-user")) && node.isOnboardingAdvance()) return true;
        }
        return false;
    }

    String handlePicker(String activity) throws Exception {
        if (config.pickerFixtureSha256.isEmpty() || "dismiss".equals(pickerPhase)) return recoverExternal(activity, "system_picker");
        input.requireInteractive();
        try {
            String body = "{\"token\":\"" + Guard.escape(config.controlToken) + "\",\"activity\":\"" +
                    Guard.escape(activity) + "\",\"phase\":\"" + Guard.escape(pickerPhase) + "\"}";
            String result = Guard.post("http://127.0.0.1:7912/v1/monkey/picker", body);
            Matcher match = Pattern.compile("\"phase\"\\s*:\\s*\"(collections|device|album|select|confirm|dismiss)\"").matcher(result);
            if (!match.find()) throw new java.io.IOException("invalid picker phase");
            pickerPhase = match.group(1);
            emit("special_action", activity, "system_picker", "fixture", ",\"phase\":\"" + pickerPhase + "\"");
        } catch (java.io.IOException error) {
            // Reobserve foreground on the next turn before issuing any fallback input.
            pickerPhase = "dismiss";
            emit("special_fallback", activity, "system_picker", "fixture_unavailable", "");
        }
        return "skip";
    }

    String recoverExternal(String activity, String kind) throws Exception {
        String foreground = activityPackage(activity);
        String key = "external|" + foreground;
        int count = attempts.containsKey(key) ? attempts.get(key) : 0;
        boolean launcher = isLauncherSurface(foreground, activity);
        if (coldStartAfterExhaustionBack(exhaustionBackPending, launcher)) {
            recovery.recordTaskRoot(exhaustionBackActivity, exhaustionBackSemantic);
            exhaustionBackPending = false;
            exhaustionBackActivity = "";
            return relaunchTarget(activity, kind, key, "exhaustion_left_task");
        }
        if (launcher) {
            input.wakeAndDismissKeyguard();
            input.launchApp(config.packageName);
            recovery.launched();
            Thread.sleep(300);
            if (config.packageName.equals(activityPackage(Guard.currentActivity(input)))) {
                emit("special_action", activity, kind, "recover", ",\"gesture\":\"launch\",\"reason\":\"launcher_recovery\"");
                return "skip";
            }
            return relaunchTarget(activity, kind, key, "launcher_recovery");
        }
        if (count >= MAX_EXTERNAL_RECOVERIES) {
            // Check the current foreground again after the last BACK. Only a
            // persistent external screen justifies clearing the target task.
            if (!activity.equals(Guard.currentActivity(input))) return "skip";
            if (externalTaskReset) return "stop:target_foreground_unavailable";
            externalTaskReset = true;
            String observed = input.launchApp(config.packageName, true);
            recovery.launched();
            emit("external_task_recovery", observed, kind, "recover",
                    ",\"previousActivity\":\"" + Guard.escape(activity) + "\",\"targetReached\":" +
                    config.packageName.equals(activityPackage(observed)));
            return "skip";
        }
        attempts.put(key, count + 1);
        input.key("KEYCODE_BACK");
        emit("special_action", activity, kind, "recover", ",\"gesture\":\"back\",\"attempt\":" + (count + 1) + ",\"limit\":" + MAX_EXTERNAL_RECOVERIES);
        return "skip";
    }

    String relaunchTarget(String activity, String kind, String key, String reason) throws Exception {
        if (!recovery.reserveColdStart()) {
            emit("relaunch_suppressed", activity, kind, "recover",
                    ",\"reason\":\"" + reason + "\",\"coldStartsWithoutProgress\":" + recovery.coldStartsWithoutProgress +
                    ",\"limit\":" + ExplorationRecovery.MAX_COLD_STARTS_WITHOUT_PROGRESS +
                    ",\"confirmedProgress\":" + recovery.confirmedProgress);
            return "stop:" + ExplorationRecovery.STALLED;
        }
        input.wakeAndDismissKeyguard();
        long requestedAt = System.currentTimeMillis();
        emit("relaunch_requested", activity, kind, "recover",
                ",\"reason\":\"" + reason + "\",\"targetPackage\":\"" + config.packageName +
                "\",\"coldStartsWithoutProgress\":" + recovery.coldStartsWithoutProgress +
                ",\"confirmedProgress\":" + recovery.confirmedProgress);
        input.run("am", "force-stop", config.packageName);
        Thread.sleep(300);
        String observed = input.launchApp(config.packageName, false);
        recovery.launched();
        attempts.remove(key);
        if ("ad".equals(kind)) resetAdRecoveryState();
        boolean reached = config.packageName.equals(activityPackage(observed));
        emit(reached ? "relaunch_completed" : "relaunch_foreground_pending", observed, kind, "recover",
                ",\"reason\":\"" + reason + "\",\"targetPackage\":\"" + config.packageName +
                "\",\"durationMillis\":" + (System.currentTimeMillis() - requestedAt));
        emit("special_action", activity, kind, "recover",
                ",\"gesture\":\"relaunch\",\"reason\":\"" + reason + "\"");
        return "skip";
    }

    void resetAdRecoveryState() {
        String prefix = "ad|" + adEncounter + "|";
        attempts.keySet().removeIf(value -> value.startsWith(prefix) || value.startsWith("ad-back|"));
        attemptAt.keySet().removeIf(value -> value.startsWith(prefix));
        adWaitStarted.clear();
        adActive = false;
    }

    void resetExternalRecoveryBudget() {
        Iterator<String> keys = attempts.keySet().iterator();
        while (keys.hasNext()) if (keys.next().startsWith("external|")) keys.remove();
    }

    String act(List<NodeExplorer.Node> nodes, String[] targets, String kind, String policy, String activity, String page) throws Exception {
        NodeExplorer.Node target = "permission".equals(kind) ? findPermissionAllow(nodes) : find(nodes, targets);
        if (target == null) {
            if ("permission".equals(kind)) {
                String key = "permission-wait|" + activity;
                int count = attempts.containsKey(key) ? attempts.get(key) : 0;
                if (count < 10) {
                    attempts.put(key, count + 1);
                    emit("special_wait", activity, kind, policy, ",\"reason\":\"controls_loading\",\"attempt\":" + (count + 1) + ",\"limit\":10");
                    return "skip";
                }
                if (count == 10) {
                    attempts.put(key, count + 1);
                    input.key("KEYCODE_BACK");
                    emit("special_action", activity, kind, policy, ",\"gesture\":\"back\",\"reason\":\"controls_unavailable\"");
                    return "skip";
                }
                return "stop:permission_controls_unavailable";
            }
            if ("review".equals(kind)) {
                input.key("KEYCODE_BACK");
                emit("special_action", activity, kind, policy, ",\"gesture\":\"back\",\"reason\":\"no_explicit_dismiss_control\"");
                return "skip";
            }
            emit("special_unhandled", activity, kind, policy, ",\"recovery\":\"relaunch\"");
            return relaunchTarget(activity, kind, kind + "|unhandled", "controls_unavailable");
        }
        return act(target, kind, policy, activity, page);
    }

    String act(NodeExplorer.Node target, String kind, String policy, String activity, String page) throws Exception {
        return actAt(target, target.centerX(), target.centerY(), kind, policy, activity, page);
    }

    String actAt(NodeExplorer.Node target, int x, int y, String kind, String policy, String activity, String page) throws Exception {
        return actAt(target, x, y, kind, policy, activity, page, null, null, null);
    }

    String actAt(NodeExplorer.Node target, int x, int y, String kind, String policy, String activity, String page, String scopedKey, String adSource, AdScenePolicy.Scene adScene) throws Exception {
        String key = scopedKey != null ? scopedKey : ("ad".equals(kind) ? "ad|" + adEncounter + "|" + activity : kind + "|" + NodeExplorer.SceneSnapshot.digest(page));
        int count = attempts.containsKey(key) ? attempts.get(key) : 0;
        long now = System.currentTimeMillis();
        Long previous = attemptAt.get(key);
        if (count > 0 && previous != null && now - previous < 2000L) {
            emit("special_wait", activity, kind, policy, ",\"reason\":\"action_cooldown\",\"remainingMillis\":" + (2000L - (now - previous)));
            return "skip";
        }
        if (count >= 3) {
            if ("ad".equals(kind)) {
                emit("special_attempt_limit", activity, kind, policy, ",\"recovery\":\"relaunch\",\"adPhaseKey\":\"" + Guard.escape(key) + "\"");
                return relaunchTarget(activity, kind, key, "dismiss_attempts_exhausted");
            }
            emit("special_attempt_limit", activity, kind, policy, ",\"recovery\":\"relaunch\"");
            return relaunchTarget(activity, kind, key, "action_attempts_exhausted");
        }
        input.confirmTouch(activity, observedHierarchy, target, x, y, x, y);
        attempts.put(key, count + 1);
        attemptAt.put(key, now);
        input.tap(x, y);
        String sourceField = "";
        if (adScene != null) {
            String controlKey = adFeedback.controlKey(activity, adScene.type, target);
            String keyField = ",\"candidateKey\":\"" + NodeExplorer.SceneSnapshot.digest(controlKey) + "\"";
            adFeedback.dispatched(controlKey, activity, input.lastPointField() + keyField, input.inputSequence, CoordinateActionEvidence.elapsedRealtimeMillis());
            sourceField = ",\"adCandidateSource\":\"" + adSource + "\",\"adMatchField\":\"" +
                    AdScenePolicy.matchField(target, adScene.phase, adSource) + "\"" + keyField;
        }
        emit("special_action", activity, kind, policy, input.lastPointField() + sourceField + ",\"gesture\":\"tap\",\"node\":\""
                + Guard.escape(target.key()) + "\",\"x\":" + x + ",\"y\":" + y);
        return "skip";
    }

    String swipe(List<NodeExplorer.Node> nodes, String activity, String page) throws Exception {
        NodeExplorer.Node largest = null;
        long largestArea = 0;
        for (NodeExplorer.Node node : nodes) {
            long area = (long)(node.right - node.left) * (node.bottom - node.top);
            if (area > largestArea) { largest = node; largestArea = area; }
        }
        if (largest == null || largest.right - largest.left < 200) return relaunchTarget(activity, "onboarding", "onboarding|invalid", "no_swipe_surface");
        String key = "onboarding|" + NodeExplorer.SceneSnapshot.digest(page);
        int count = attempts.containsKey(key) ? attempts.get(key) : 0;
        if (count >= 3) return relaunchTarget(activity, "onboarding", key, "advance_attempts_exhausted");
        int y = largest.top + (largest.bottom - largest.top) / 2;
        int startX = largest.left + (largest.right - largest.left) * 4 / 5;
        int endX = largest.left + (largest.right - largest.left) / 5;
        input.confirmTouch(activity, observedHierarchy, largest, startX, y, endX, y);
        attempts.put(key, count + 1);
        input.swipe(startX, y, endX, y);
        emit("special_action", activity, "onboarding", "advance", ",\"gesture\":\"swipe_left\"");
        return "skip";
    }

    static final class ConsentControls {
        boolean hasDecision;
        NodeExplorer.Node accept;
    }

    static ConsentControls consentControls(String xml, String foreground, List<String> blocked) {
        // A label may be a child of an otherwise unlabeled clickable view. Bind it
        // to its actual accessibility ancestor, never to an overlapping sibling.
        List<NodeExplorer.Node> ancestors = new ArrayList<>();
        Map<NodeExplorer.Node, Boolean> choices = new LinkedHashMap<>();
        Matcher tags = NodeExplorer.NODE_TAG.matcher(InteractiveWindows.forInput(xml));
        int hiddenDepth = -1;
        while (tags.find()) {
            String tag = tags.group();
            if (tag.startsWith("</")) {
                if (!ancestors.isEmpty()) ancestors.remove(ancestors.size() - 1);
                if (hiddenDepth == ancestors.size()) hiddenDepth = -1;
                continue;
            }
            NodeExplorer.Node node = NodeExplorer.Node.parse(tag);
            boolean nested = !tag.endsWith("/>");
            NodeExplorer.Node owner = ancestors.isEmpty() ? null : ancestors.get(ancestors.size() - 1);
            boolean hidden = hiddenDepth >= 0 || node != null && ("false".equals(node.value("visible-to-user"))
                    || !node.value("package").isEmpty() && !foreground.equals(node.value("package")));
            if (hidden && nested && hiddenDepth < 0) hiddenDepth = ancestors.size();
            if (hidden) owner = null;
            else if (node != null && node.validArea()) {
                if ("true".equals(node.value("clickable"))) owner = "android.webkit.WebView".equals(node.value("class")) ? null : node;
                if (owner != null) {
                    String text = SafetyActionPolicy.normalizeLabel(node.value("text").replace("&apos;", "'"));
                    String desc = SafetyActionPolicy.normalizeLabel(node.value("content-desc").replace("&apos;", "'"));
                    if (CONSENT_DECLINE.contains(text) || CONSENT_DECLINE.contains(desc)) choices.put(owner, false);
                    else if (CONSENT_ACCEPT.contains(text.isEmpty() ? desc : text)) choices.putIfAbsent(owner, true);
                    else if (CONSENT_ACCEPT.contains(desc)) choices.put(owner, false);
                }
            }
            if (nested) ancestors.add(owner);
        }
        ConsentControls result = new ConsentControls();
        result.hasDecision = !choices.isEmpty();
        for (Map.Entry<NodeExplorer.Node,Boolean> choice : choices.entrySet()) {
            if (choice.getValue() && choice.getKey().eligible(blocked)) { result.accept = choice.getKey(); break; }
        }
        return result;
    }

    static NodeExplorer.Node findPermissionAllow(List<NodeExplorer.Node> nodes) {
        NodeExplorer.Node byLabel = null;
        for (NodeExplorer.Node node : nodes) {
            if (!node.validArea() || !"true".equals(node.value("clickable")) || !node.eligible(Collections.<String>emptyList())) continue;
            String id = SafetyActionPolicy.resourceEntry(node.value("resource-id"));
            if (id.startsWith("permission_deny") || id.startsWith("permission_dont_allow")) continue;
            if (contains(PERMISSION_ALLOW_IDS, id)) return node;
            String text = node.value("text").trim().toLowerCase(Locale.ROOT);
            String description = node.value("content-desc").trim().toLowerCase(Locale.ROOT);
            String label = text.isEmpty() ? description : text;
            if (byLabel == null && contains(PERMISSION_TARGETS, label)) byLabel = node;
        }
        return byLabel;
    }

    static NodeExplorer.Node find(List<NodeExplorer.Node> nodes, String[] targets) {
        for (NodeExplorer.Node node : nodes) {
            if ("android.webkit.WebView".equals(node.value("class"))) continue;
            if (!node.validArea() || !"true".equals(node.value("clickable")) || !node.eligible(Collections.<String>emptyList())) continue;
            if (AdScenePolicy.matchesNodeMarkers(node, node.controlEvidence(), targets)) return node;
        }
        for (NodeExplorer.Node labelNode : nodes) {
            if (!AdScenePolicy.matchesNodeMarkers(labelNode, labelNode.controlEvidence(), targets)) continue;
            NodeExplorer.Node best = null;
            long bestArea = Long.MAX_VALUE;
            int x = labelNode.centerX(), y = labelNode.centerY();
            for (NodeExplorer.Node candidate : nodes) {
                if ("android.webkit.WebView".equals(candidate.value("class"))) continue;
                if (!candidate.validArea() || !"true".equals(candidate.value("clickable")) || !candidate.eligible(Collections.<String>emptyList())) continue;
                if (x < candidate.left || x > candidate.right || y < candidate.top || y > candidate.bottom) continue;
                long area = (long)(candidate.right - candidate.left) * (candidate.bottom - candidate.top);
                if (area < bestArea) { best = candidate; bestArea = area; }
            }
            if (best != null) return best;
        }
        return null;
    }

    static boolean matchesLabel(String label, String[] targets) {
        return AdScenePolicy.matchesValueMarkers(label, targets);
    }

    static boolean containsAny(String value, String[] candidates) { for (String candidate : candidates) if (value.contains(candidate)) return true; return false; }
    static boolean isSystemSettings(String pkg) { return contains(SYSTEM_SETTINGS_PACKAGES, pkg); }
    static boolean contains(String[] values, String candidate) { for (String value : values) if (value.equals(candidate)) return true; return false; }
    static String activityPackage(String activity) { int slash = activity == null ? -1 : activity.indexOf('/'); return slash < 0 ? "" : activity.substring(0, slash); }
    void emit(String state, String activity, String kind, String policy, String extra) { System.out.println("{\"state\":\""+state+"\",\"requestId\":\""+Guard.escape(config.requestId)+"\",\"package\":\""+config.packageName+"\",\"activity\":\""+Guard.escape(activity == null ? "" : activity)+"\",\"specialKind\":\""+kind+"\",\"policy\":\""+policy+"\""+extra+",\"time\":"+System.currentTimeMillis()+"}"); }
}
