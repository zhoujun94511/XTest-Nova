package com.openatx.xtest.nova.runner;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.*;

final class NodeExplorer {
    enum ActResult { EXECUTED, WAITING, EXHAUSTED, ERROR, OBSERVATION_ERROR, TARGET_WINDOW_UNAVAILABLE }
    enum UnityExhaustionRecovery { RELEASE, BACK, FALLTHROUGH }
    private static final int MAX_RECENT_TRANSITIONS = 64;
    private static final int MAX_CYCLE_PERIOD = 8;
    private static final int CYCLE_REPETITIONS = 3;
    private static final int REPEATED_TRANSITION_LIMIT = 4;
    private static final int MAX_NON_SCROLL_BEFORE_SCROLL = 2;
    private static final int MAX_STABLE_SCROLL_ATTEMPTS = 3;
    private static final int MAX_VALUE_SAMPLES_PER_COLUMN = 3;
    private static final long MAX_ONBOARDING_TRANSITION_WAIT_MILLIS = 20_000L;
    private static final int MAX_EMPTY_ACTION_CAPTURES = 3;
    private long missingTargetSince;
    private int missingTargetCaptures;
    static final Pattern NODE_TAG = Pattern.compile("</?node\\b(?:\"[^\"]*\"|[^>])*>");
    private static final Pattern DIGITS = Pattern.compile("\\d+");
    private static final Pattern ROOTLESS_WINDOW = Pattern.compile("<window\\b[^>]*>");
    private static final Pattern ATTRIBUTE = Pattern.compile("([A-Za-z0-9_-]+)=\"([^\"]*)\"");
    private static final Pattern BOUNDS = Pattern.compile("\\[(\\d+),(\\d+)]\\[(\\d+),(\\d+)]");
    private static final Pattern VERIFICATION_FIELD = Pattern.compile("(?:sms|verification|security|one[\\s_-]*time)[\\s_-]*code(?:$|[^a-z]|input|field|edit|view|text|digit|box|entry)");
    private static final LexiconConfig.TermMatcher SENSITIVE_INPUTS = LexiconConfig.current().safetyMatcher("sensitiveInputs");
    static final int DEFAULT_INPUT_CASES_PER_FIELD = 1;
    static final int MAX_INPUT_CASES_PER_FIELD = 18;
    static final int DEFAULT_INPUT_MAX_LENGTH = 64;
    final Config config;
    final ShellInput input;
    final Map<String, SceneState> scenes = new LinkedHashMap<>();
    final Map<String, Map<String, String>> transitions = new LinkedHashMap<>();
    final Map<String, Map<String, EdgeStats>> transitionStats = new LinkedHashMap<>();
    final Map<String, String> parents = new HashMap<>();
    final Map<String, Integer> routedAtCompletedCount = new HashMap<>();
    final Set<String> blockedEdges = new HashSet<>();
    final Set<String> blockedSemanticEdges = new HashSet<>();
    final Map<String, Set<String>> semanticTried = new HashMap<>();
    final Set<String> onboardingTried = new HashSet<>();
    final Set<String> repeatableOnboarding = new HashSet<>();
    final Map<String, Integer> unityExhaustionRecoveryAttempts = new HashMap<>();
    final Set<String> inputTried = new HashSet<>();
    private final Map<String, Set<String>> columnSamples = new HashMap<>();
    private final Set<String> knownNumericColumns = new HashSet<>();
    private final Set<String> replayedColumnGoals = new HashSet<>();
    final AdaptiveScheduler scheduler;
    final Map<String, Integer> semanticTransitionCounts = new HashMap<>();
    final Set<String> confirmedActions = new HashSet<>();
    final Set<String> confirmedForwardEdges = new HashSet<>();
    Set<String> observedTaskRoots = Collections.emptySet();
    final ArrayDeque<TransitionSample> recentTransitions = new ArrayDeque<>();
    TransitionSample entryVisit;
    boolean navigationInterrupted;
    boolean firstNavigationSample = true;
    private Set<String> previousPageCandidates;
    private int pageActionSequence;
    int navigationStep;
    final Map<String,String> startupLanguageAccepted = new HashMap<>();
    boolean leftInitialLanguage;
    final Map<String, ReturnHistory> returnHistory = new HashMap<>();
    private final Map<String, ReturnFamily> returnFamilies = new HashMap<>();
    private ReturnFamily entryFamily;
    private Action yieldedReturn;
    private final Set<String> visibleBackYields = new HashSet<>();
    private final Map<String, RepeatedEntry> repeatedEntries = new HashMap<>();
    private RepeatedEntry landedRepeatedEntry;
    String previousScene;
    String previousSemanticScene;
    String previousCycleScene;
    String previousViewportScene;
    String previousActivity;
    Action previousAction;
    RouteReplay previousReplay;
    boolean previousLocalCandidate;
    long previousActionAt;
    final Map<String, Integer> emptyActionCaptures = new HashMap<>();
    String lastExhaustedSemanticId = "";
    String observedSemanticId = "";
    boolean lastExhaustedOnboarding;
    String lastOnboardingExhaustionReason = "safe_advance_actions_exhausted";
    String onboardingActivity;
    int onboardingTransitionWaits;
    long onboardingTransitionStartedAt;
    RenderSceneProbe.Signal lastRenderSignal = RenderSceneProbe.Signal.NONE;

    NodeExplorer(Config config, ShellInput input){this.config=config;this.input=input;this.scheduler=new AdaptiveScheduler(config.seed);}

    void inheritHistory(NodeExplorer previous) {
        inheritGraph(previous);
        scheduler.inherit(previous.scheduler);
        repeatableOnboarding.addAll(previous.repeatableOnboarding);
        onboardingActivity = previous.onboardingActivity;
        onboardingTransitionWaits = previous.onboardingTransitionWaits;
        onboardingTransitionStartedAt = previous.onboardingTransitionStartedAt;
    }

    void inheritRecoveryHistory(NodeExplorer previous) {
        inheritGraph(previous);
        scheduler.inheritRecovery(previous.scheduler);
        // A live guide can require another advance after relaunch. This does not create new graph work.
        repeatableOnboarding.addAll(previous.onboardingTried);
    }

    // Only the immediately preceding explorer in this run hands off its graph.
    // The current observation always refreshes the first hop's controls and bounds.
    private void inheritGraph(NodeExplorer previous) {
        scenes.putAll(previous.scenes);
        transitions.putAll(previous.transitions);
        transitionStats.putAll(previous.transitionStats);
        parents.putAll(previous.parents);
        routedAtCompletedCount.putAll(previous.routedAtCompletedCount);
        semanticTried.putAll(previous.semanticTried);
        onboardingTried.addAll(previous.onboardingTried);
        inputTried.addAll(previous.inputTried);
        columnSamples.putAll(previous.columnSamples);
        knownNumericColumns.addAll(previous.knownNumericColumns);
        replayedColumnGoals.addAll(previous.replayedColumnGoals);
        navigationStep = previous.navigationStep;
        returnHistory.putAll(previous.returnHistory);
        visibleBackYields.addAll(previous.visibleBackYields);
        returnFamilies.putAll(previous.returnFamilies);
        repeatedEntries.putAll(previous.repeatedEntries);
        blockedEdges.addAll(previous.blockedEdges);
        blockedSemanticEdges.addAll(previous.blockedSemanticEdges);
        semanticTransitionCounts.putAll(previous.semanticTransitionCounts);
        unityExhaustionRecoveryAttempts.putAll(previous.unityExhaustionRecoveryAttempts);
        confirmedActions.addAll(previous.confirmedActions);
        confirmedForwardEdges.addAll(previous.confirmedForwardEdges);
        observedTaskRoots = previous.observedTaskRoots;
    }

    long confirmedProgressVersion() {
        return (long) confirmedActions.size() + confirmedForwardEdges.size();
    }

    boolean hasKnownFrontier() {
        for (Map.Entry<String, SceneState> entry : scenes.entrySet()) {
            if (frontierAction(entry.getKey(), entry.getValue(), null, true) != null) return true;
        }
        return false;
    }

    void inheritSoftRefresh(NodeExplorer previous, String semanticScene) {
        inheritHistory(previous);
        if (semanticScene == null || semanticScene.isEmpty()) return;
        blockedSemanticEdges.removeIf(key -> key.startsWith(semanticScene + "|"));
        for (Map.Entry<String, SceneState> entry : previous.scenes.entrySet()) {
            if (semanticScene.equals(entry.getValue().semanticId)) {
                blockedEdges.removeIf(key -> key.startsWith(entry.getKey() + "|"));
            }
        }
    }

    /** Unity continuous mode gets one replay, then an active Back recovery before normal generation recovery. */
    boolean canReleaseContinuousRenderExhaustion() {
        return lastExhaustedSemanticId != null && !lastExhaustedSemanticId.isEmpty();
    }

    UnityExhaustionRecovery recoverContinuousRenderExhaustion() {
        if (!canReleaseContinuousRenderExhaustion()) return UnityExhaustionRecovery.FALLTHROUGH;
        String semantic = lastExhaustedSemanticId;
        lastExhaustedSemanticId = "";
        int attempt = unityExhaustionRecoveryAttempts.getOrDefault(semantic, 0) + 1;
        unityExhaustionRecoveryAttempts.put(semantic, attempt);
        if (attempt == 2) return UnityExhaustionRecovery.BACK;
        if (attempt > 2) return UnityExhaustionRecovery.FALLTHROUGH;
        for (SceneState state : scenes.values()) {
            if (!semantic.equals(state.semanticId)) continue;
            state.tried.clear();
            state.attempts.clear();
            state.nonScrollSelections = 0;
            semanticTried.remove(state.cycleId);
            for (String sceneId : new ArrayList<>(scenes.keySet())) {
                SceneState candidate = scenes.get(sceneId);
                if (candidate != null && semantic.equals(candidate.semanticId)) {
                    blockedEdges.removeIf(key -> key.startsWith(sceneId + "|"));
                }
            }
        }
        blockedSemanticEdges.removeIf(key -> key.startsWith(semantic + "|"));
        return UnityExhaustionRecovery.RELEASE;
    }

    Observation observe(String activity, long deadline, File stop) throws Exception {
        String beforeActivity = activity == null ? "" : activity;
        String hierarchy = dumpHierarchy("http://127.0.0.1:7912/v1/hierarchy/raw", deadline, stop);
        if (hierarchy == null || !Main.withinExecutionBudget(System.currentTimeMillis(), deadline, stop.exists())) return null;
        String afterActivity = Guard.currentActivity(input);
        if (!beforeActivity.equals(afterActivity)) {
            emit("unstable_snapshot", afterActivity, ",\"beforeActivity\":\"" + Guard.escape(beforeActivity) + "\",\"afterActivity\":\"" + Guard.escape(afterActivity) + "\"");
            return null;
        }
        return new Observation(afterActivity.isEmpty() ? activity : afterActivity, hierarchy);
    }

    static String dumpHierarchy(String address, long deadline, File stop) throws Exception {
        Guard.BridgeDisconnected disconnected = null;
        boolean retriedHttpError = false;
        int bridgeRetries = 0;
        while (Main.withinExecutionBudget(System.currentTimeMillis(), deadline, stop.exists())) {
            long remaining = Math.max(1, deadline - System.currentTimeMillis());
            try {
                return Guard.http(address, (int) Math.min(remaining, 15000L));
            } catch (IOException failure) {
                if (failure instanceof Guard.BridgeDisconnected && disconnected == null) {
                    disconnected = (Guard.BridgeDisconnected) failure;
                    deadline = Math.min(deadline, System.currentTimeMillis() + 12000L);
                }
                long delay;
                if (disconnected != null) {
                    // Keep retrying the read in place. Guard and special-scene recovery can issue input.
                    if (bridgeRetries >= 3) throw disconnected;
                    delay = 1000L << bridgeRetries++;
                } else if (failure instanceof Guard.HierarchyHttpError && !retriedHttpError) {
                    retriedHttpError = true;
                    delay = 400L;
                } else {
                    throw failure;
                }
                long resume = Math.min(deadline, System.currentTimeMillis() + delay);
                while (!stop.exists()) {
                    long wait = resume - System.currentTimeMillis();
                    if (wait <= 0) break;
                    Thread.sleep(Math.min(wait, 100L));
                }
            }
        }
        if (disconnected != null) throw disconnected;
        return null;
    }

    ActResult act(String activity, boolean paywallContext, String hierarchy) {
        return act(activity, paywallContext, hierarchy, 0L, false, null, 0);
    }

    ActResult act(String activity, boolean paywallContext, String hierarchy, long initialSettleUntil) {
        return act(activity, paywallContext, hierarchy, initialSettleUntil, true, null, 0);
    }

    static final class GestureBudget {
        boolean attemptedPinch, attemptedRotate;
        long lastStep;
        String eligible(Config config, SceneSnapshot snapshot, String activity, long events) {
            if (!config.advancedGestures || !config.blockedControls.isEmpty() || !config.blockedRegions.isEmpty()
                    || events - lastStep < 3 || snapshot.visibleNode == null || activity == null || !activity.startsWith(config.packageName + "/")) return "";
            if (snapshot.pinchCanvas && !attemptedPinch) return "pinch";
            return attemptedRotate ? "" : "rotate";
        }
        void reserve(String gesture, long events) {
            if ("pinch".equals(gesture)) attemptedPinch = true;
            else attemptedRotate = true;
            lastStep = events;
        }
    }

    ActResult act(String activity, boolean paywallContext, String hierarchy, long initialSettleUntil,
                  boolean deferEmptyActions, GestureBudget budget, long events) {
        observedSemanticId = "";
        try {
            lastExhaustedOnboarding = false;
            lastOnboardingExhaustionReason = "safe_advance_actions_exhausted";
            if (paywallContext || !Objects.equals(onboardingActivity, activity)) {
                onboardingActivity = null;
                onboardingTransitionWaits = 0;
                onboardingTransitionStartedAt = 0L;
            }
            SceneSnapshot snapshot = SceneSnapshot.parse(config, activity, hierarchy, paywallContext, knownNumericColumns);
            observedSemanticId = snapshot.nodeCount > 0 ? snapshot.semanticId : "";
            if (snapshot.nodeCount == 0 && activity != null && activity.startsWith(config.packageName + "/")) {
                long now = CoordinateActionEvidence.elapsedRealtimeMillis();
                if (missingTargetCaptures++ == 0) missingTargetSince = now;
                long elapsed = now - missingTargetSince;
                emit("target_window_missing", activity, ",\"captures\":" + missingTargetCaptures
                        + ",\"elapsedMillis\":" + elapsed + ",\"windows\":" + snapshot.windows);
                if (missingTargetCaptures >= 4 && elapsed >= 8000L) return ActResult.TARGET_WINDOW_UNAVAILABLE;
                return ActResult.WAITING;
            }
            if (missingTargetCaptures > 0 && snapshot.nodeCount > 0 && activity != null && activity.startsWith(config.packageName + "/")) {
                long elapsed = CoordinateActionEvidence.elapsedRealtimeMillis() - missingTargetSince;
                emit("target_window_recovered", activity, ",\"captures\":" + missingTargetCaptures + ",\"elapsedMillis\":" + elapsed);
                missingTargetCaptures = 0;
            }
            String gesture = budget == null || InteractiveWindows.guarded(hierarchy) ? "" : budget.eligible(config, snapshot, activity, events);
            if (snapshot.actions.isEmpty() && gesture.isEmpty()) {
                String emptyKey = (activity == null ? "" : activity) + "|" + snapshot.semanticId;
                int captures = emptyActionCaptures.getOrDefault(emptyKey, 0) + 1;
                emptyActionCaptures.put(emptyKey, captures);
                long now = System.currentTimeMillis();
                if (deferEmptyActions && now < initialSettleUntil) {
                    emit("startup_wait", activity,
                            ",\"remainingMillis\":" + Math.max(0L, initialSettleUntil - now) +
                            ",\"emptyCaptures\":" + captures);
                    return ActResult.WAITING;
                }
                if (deferEmptyActions && captures <= MAX_EMPTY_ACTION_CAPTURES) {
                    emit("empty_scene_wait", activity,
                            ",\"emptyCaptures\":" + captures +
                            ",\"limit\":" + MAX_EMPTY_ACTION_CAPTURES);
                    return ActResult.WAITING;
                }
            } else {
                emptyActionCaptures.clear();
            }
            lastRenderSignal = RenderSceneProbe.detect(activity, snapshot.renderSurface, !snapshot.actions.isEmpty() || !gesture.isEmpty());
            if (RenderSceneProbe.isRenderScene(lastRenderSignal)) {
                emit("render_scene_detected", activity,
                        ",\"signal\":\"" + lastRenderSignal.wireName + "\",\"mode\":\"" + config.renderFallbackMode +
                        "\",\"nodes\":" + snapshot.nodeCount);
                if ("off".equals(config.renderFallbackMode)) return ActResult.EXHAUSTED;
                if (!InteractiveWindows.confirms(activity, hierarchy, hierarchy, null, -1, -1, -1, -1)
                        && (input.touchObservation != null || InteractiveWindows.guarded(hierarchy))) {
                    emit("coordinate_fallback_suppressed", activity, ",\"reason\":\"window_touch_unconfirmed\"");
                    return ActResult.OBSERVATION_ERROR;
                }
                emit("hierarchy_fallback", activity,
                        ",\"reason\":\"render_scene_without_actionable_nodes\",\"signal\":\"" + lastRenderSignal.wireName +
                        "\",\"nodes\":" + snapshot.nodeCount);
                return ActResult.ERROR;
            }
            boolean globallyNewState = scheduler.observeState((activity == null ? "" : activity) + "|" + snapshot.semanticId);
            SceneState state = scenes.get(snapshot.id);
            boolean newScene = state == null;
            if (state == null) {
                state = new SceneState(snapshot);
                scenes.put(snapshot.id, state);
                if (snapshot.destructiveNodes > 0) emit("destructive_action_blocked", activity, ",\"scene\":\"" + snapshot.id
                        + "\",\"reason\":\"account_removal\",\"blockedNodes\":" + snapshot.destructiveNodes);
                emit("scene", activity, ",\"scene\":\"" + snapshot.id + "\",\"semanticScene\":\"" + snapshot.semanticId + "\",\"cycleScene\":\"" + snapshot.cycleId + "\",\"nodes\":" + snapshot.nodeCount + ",\"eligibleNodes\":" + snapshot.eligibleNodeCount + ",\"filteredNodes\":" + snapshot.filteredNodeCount + ",\"actions\":" + snapshot.actions.size() + ",\"duplicateActions\":" + snapshot.duplicateActionCount);
            }
            else {
                state.refresh(snapshot);
            }
            state.activity = activity == null ? "" : activity;
            state.paywall = paywallContext;
            boolean reachedByAdvance = previousAction != null && "tap".equals(previousAction.type)
                    && previousAction.node != null && previousAction.node.isForwardControl()
                    && Objects.equals(previousActivity, activity)
                    && !Objects.equals(previousSemanticScene, snapshot.semanticId);
            boolean replayLanding = previousReplay != null;
            if (!recordTransition(snapshot.id, snapshot.semanticId, snapshot.cycleId, snapshot.viewportId, newScene, globallyNewState, activity)) return ActResult.WAITING;

            boolean priorGuide = Objects.equals(onboardingActivity, activity);
            boolean continuingGuide = !paywallContext && (priorGuide || reachedByAdvance)
                    && OnboardingStep.matches(state.actions, priorGuide, reachedByAdvance);
            boolean wasGuideStep = state.guideStep;
            state.guideStep = hasOnboardingAdvance(state.actions) || continuingGuide;
            if (continuingGuide) {
                for (int i = 0; i < state.actions.size(); i++) {
                    Action candidate = state.actions.get(i);
                    if (!candidate.isOnboardingAdvance() && "tap".equals(candidate.type) && candidate.node.isOnboardingAdvance())
                        state.actions.set(i, new Action(candidate.type, candidate.node, candidate.inputKind, candidate.text, candidate.id, true));
                }
                if (!wasGuideStep) promoteGuideActions(state);
            }
            if (state.guideStep) onboardingActivity = activity;
            if (Objects.equals(onboardingActivity, activity) && (state.actions.isEmpty() || OnboardingStep.onlyBack(state.actions))) {
                long now = System.currentTimeMillis();
                if (onboardingTransitionStartedAt == 0L) onboardingTransitionStartedAt = now;
                long elapsed = Math.max(0L, now - onboardingTransitionStartedAt);
                if (elapsed < MAX_ONBOARDING_TRANSITION_WAIT_MILLIS) {
                    onboardingTransitionWaits++;
                    emit("onboarding_transition_wait", activity,
                            ",\"attempt\":" + onboardingTransitionWaits + ",\"elapsedMillis\":" + elapsed +
                            ",\"limitMillis\":" + MAX_ONBOARDING_TRANSITION_WAIT_MILLIS);
                    return ActResult.WAITING;
                }
                lastExhaustedSemanticId = snapshot.semanticId;
                lastExhaustedOnboarding = true;
                lastOnboardingExhaustionReason = state.actions.isEmpty() ? "transition_timeout" : "no_forward_action";
                return ActResult.EXHAUSTED;
            } else {
                if (!state.guideStep) onboardingActivity = null;
                onboardingTransitionWaits = 0;
                onboardingTransitionStartedAt = 0L;
            }

            yieldedReturn = null;
            Action action;
            if (state.guideStep) gesture = "";
            if (gesture.isEmpty()) {
                action = nextUntried(state, snapshot.id, snapshot.semanticId, snapshot.cycleId, activity);
            } else {
                budget.reserve(gesture, events);
                action = new Action(gesture, snapshot.visibleNode);
            }
            boolean localCandidate = gesture.isEmpty() && action != null;
            RouteReplay route = null;
            if (!state.guideStep && (action == null || deferDirectEntry(state, action))) {
                route = action == null ? findPath(snapshot.id) : findPath(snapshot.id, false);
                if (route != null) {
                    action = route.first;
                    localCandidate = false;
                    emit("graph_path", activity, ",\"scene\":\"" + snapshot.id + "\",\"action\":\"" + Guard.escape(action.id)
                            + "\",\"targetScene\":\"" + route.targetScene + "\",\"targetAction\":\"" + Guard.escape(route.targetAction) + "\"");
                }
            }
            // A special page can still have a verified graph parent and must retain
            // a safe way back after its local controls are exhausted. Require the
            // parent state itself so a transient or synthetic entry cannot
            // manufacture a backtrack.
            String knownParent = parents.get(snapshot.id);
            if (action == null && !state.guideStep && knownParent != null && scenes.containsKey(knownParent)
                    && !state.tried.contains("back") && !observedTaskRoots.contains(edgeKey(activity, snapshot.semanticId))
                    && !isBlocked(snapshot.id, snapshot.cycleId, "back")) {
                action = Action.back();
            }
            if (action == null) {
                lastExhaustedSemanticId = snapshot.semanticId;
                lastExhaustedOnboarding = state.guideStep;
                if (!state.guideStep && landedRepeatedEntry != null && entryVisit != null && entryVisit.to.equals(snapshot.id)) {
                    String scope = landedRepeatedEntry.noteExhaustion(entryVisit.action, snapshot.semanticId, snapshot.id, navigationStep);
                    if (scope != null) {
                        emit("repeated_entry_deferred", activity, ",\"scene\":\"" + snapshot.id + "\",\"from\":\"" +
                                entryVisit.from + "\",\"action\":\"" + Guard.escape(entryVisit.action) + "\",\"scope\":\"" + scope +
                                "\",\"toSemantic\":\"" + snapshot.semanticId + "\"");
                    }
                    landedRepeatedEntry = null;
                }
                emit("scene_exhausted", activity,
                        ",\"scene\":\"" + snapshot.id + "\",\"semanticScene\":\"" + snapshot.semanticId +
                                "\",\"nodes\":" + snapshot.nodeCount +
                                ",\"eligibleNodes\":" + snapshot.eligibleNodeCount +
                                ",\"filteredNodes\":" + snapshot.filteredNodeCount +
                                ",\"actions\":" + snapshot.actions.size() +
                                ",\"duplicateActions\":" + snapshot.duplicateActionCount + exhaustionEvidence(snapshot.id, state));
                return ActResult.EXHAUSTED;
            }

            Action displacedBack = null;
            String page = edgeKey(activity, snapshot.semanticId);
            if (localCandidate && !replayLanding && !state.guideStep && !state.paywall && action.isVisibleBack()
                    && !visibleBackYields.contains(page) && !explicitStartupPicker(state, activity)
                    && !state.actions.stream().anyMatch(a -> a.column != null) && !deferDirectEntry(state, action)) {
                Action alternative = freshForwardTap(state, snapshot.id, activity);
                if (alternative != null) {
                    displacedBack = action;
                    action = alternative;
                }
            }
            try {
                execute(action, activity, snapshot.id, hierarchy, displacedBack != null);
                pageActionSequence++;
            } catch (ShellInput.TouchChanged changed) {
                emit("touch_reobserved", activity, ",\"scene\":\"" + snapshot.id + "\",\"action\":\"" + Guard.escape(action.id) + "\"");
                return ActResult.WAITING;
            } catch (Exception actionError) {
                pageActionSequence++;
                blockEdge(snapshot.id, snapshot.cycleId, action.id, "action_failed", activity);
                emit("action_failed", activity, ",\"scene\":\"" + snapshot.id + "\",\"action\":\"" + Guard.escape(action.id) + "\",\"error\":\"" + Guard.escape(String.valueOf(actionError.getMessage())) + "\"");
                return ActResult.WAITING;
            }
            if (displacedBack != null) {
                visibleBackYields.add(page);
                emit("visible_back_yielded", activity, ",\"scene\":\"" + snapshot.id + "\",\"fromSemantic\":\"" + snapshot.semanticId
                        + "\",\"displacedActionId\":\"" + Guard.escape(displacedBack.id) + "\",\"selectedAction\":\"" + Guard.escape(action.id) + "\"");
            }
            if (yieldedReturn != null && !yieldedReturn.id.equals(action.id) && !deferDirectEntry(state, action)) {
                emit("immediate_return_yielded", activity, ",\"scene\":\"" + snapshot.id + "\",\"deferredAction\":\""
                        + Guard.escape(yieldedReturn.id) + "\",\"selectedAction\":\"" + Guard.escape(action.id)
                        + "\",\"knownPathReplay\":" + (route != null));
            }
            markExecuted(state, snapshot.cycleId, activity, action);
            navigationInterrupted = false;
            previousScene = snapshot.id;
            previousSemanticScene = snapshot.semanticId;
            previousCycleScene = snapshot.cycleId;
            previousViewportScene = snapshot.viewportId;
            previousAction = action;
            previousPageCandidates = localCandidate && route == null && !state.guideStep && !state.paywall
                    && "tap".equals(action.type) && !action.isOnboardingAdvance() && !OnboardingStep.isBackward(action)
                    && !"true".equals(action.node.value("checkable")) ? pageCandidateKeys(state.actions) : null;
            previousReplay = route;
            previousLocalCandidate = localCandidate;
            previousActivity = activity;
            previousActionAt = System.currentTimeMillis();
            lastRenderSignal = RenderSceneProbe.Signal.NONE;
            return ActResult.EXECUTED;
        } catch(Exception error) {
            lastRenderSignal = RenderSceneProbe.Signal.NONE;
            emit("hierarchy_fallback", activity, ",\"error\":\"" + Guard.escape(String.valueOf(error.getMessage())) + "\"");
        }
        return ActResult.OBSERVATION_ERROR;
    }

    RenderSceneProbe.Signal renderSignal() { return lastRenderSignal; }

    boolean isOnboardingExhaustion() { return lastExhaustedOnboarding; }

    String onboardingExhaustionReason() { return lastOnboardingExhaustionReason; }

    String lastSemanticScene() { return previousSemanticScene == null ? "" : previousSemanticScene; }

    static final class Observation {
        final String activity, hierarchy;
        Observation(String activity, String hierarchy) { this.activity = activity; this.hierarchy = hierarchy; }
    }

    Action nextUntried(SceneState state, String scene, String semanticScene, String cycleScene, String activity) {
        // The cycle fingerprint is Activity + available action identities.
        // It remains stable while prices, timers and other dynamic labels
        // churn, so completed actions are not rediscovered as new coverage.
        Set<String> attempted = semanticTried.computeIfAbsent(cycleScene, ignored -> new HashSet<>());
        boolean strongPicker = explicitStartupPicker(state, activity);
        Action explicit = strongPicker ? nextStartupPickerAction(state, activity) : null;
        if (explicit != null && startupConfirmUsable(state, attempted, scene, cycleScene, activity, explicit)) return explicit;
        if (SafetyActionPolicy.languagePageCensus(languageTaps(state))[0] < 2) {
            List<Action> onboardingCandidates = new ArrayList<>();
            for (Action action : state.actions) {
                if (action.isOnboardingAdvance() && usable(state, attempted, scene, cycleScene, activity, action)) {
                    onboardingCandidates.add(action);
                }
            }
            Action onboarding = scheduler.select(onboardingCandidates, activity);
            if (onboarding != null) return onboarding;
        }
        if (state.nonScrollSelections >= MAX_NON_SCROLL_BEFORE_SCROLL) {
            List<Action> scrollCandidates = new ArrayList<>();
            for (Action action : state.actions) {
                if (action.isScrollGesture() && usable(state, attempted, scene, cycleScene, activity, action)) scrollCandidates.add(action);
            }
            Action selected = scheduler.select(scrollCandidates, activity);
            if (selected != null) return selected;
        }
        List<Action> primaryCandidates = new ArrayList<>();
        List<Action> inputCandidates = new ArrayList<>();
        List<Action> deferred = new ArrayList<>();
        for (Action action : state.actions) {
            if (!usable(state, attempted, scene, cycleScene, activity, action)) continue;
            if (deferImmediateReturn(state, action)) {
                deferred.add(action);
                yieldedReturn = action;
            } else if (deferAfterReturns(state.cycleId, action) || deferRepeatedEntry(state, action)) deferred.add(action);
            else if ("input".equals(action.type)) inputCandidates.add(action);
            else primaryCandidates.add(action);
        }
        Action selected = scheduler.select(primaryCandidates, activity);
        if (selected != null) return selected;
        selected = scheduler.select(inputCandidates, activity);
        return selected != null ? selected : scheduler.select(deferred, activity);
    }

    private Action freshForwardTap(SceneState state, String scene, String activity) {
        Set<String> attempted = semanticTried.getOrDefault(state.cycleId, Collections.emptySet());
        List<Action> alternatives = new ArrayList<>();
        for (Action candidate : state.actions) {
            if (!"tap".equals(candidate.type) || candidate.node == null || candidate.column != null
                    || candidate.isOnboardingAdvance() || candidate.isVisibleBack() || OnboardingStep.isBackward(candidate)
                    || !candidate.node.ordinaryForwardTap() || state.completedLocalActions.contains(candidate.id)
                    || candidateStatus(state, attempted, scene, state.cycleId, activity, candidate) != CandidateStatus.AVAILABLE
                    || deferDirectEntry(state, candidate)) continue;
            alternatives.add(candidate);
        }
        return scheduler.select(alternatives, activity);
    }

    void interruptNavigation() {
        pageActionSequence++;
        previousPageCandidates = null;
        firstNavigationSample = true;
        entryVisit = null;
        entryFamily = null;
        landedRepeatedEntry = null;
        navigationInterrupted = true;
        previousAction = null;
        previousReplay = null;
        recentTransitions.clear();
    }

    boolean deferAfterReturns(String page, Action action) {
        String origin = entryVisit != null && entryVisit.semanticTo.equals(page) ? returnOrigin(entryVisit) : null;
        return deferAfterReturns(page, action, origin);
    }

    private boolean deferAfterReturns(String page, Action action, String origin) {
        String entry = edgeKey(page, action.id);
        return inReturnCooldown(entry) || (origin != null && inReturnCooldown(edgeKey(origin, entry)));
    }

    private static String returnOrigin(TransitionSample entry) {
        return entry.activityFrom.equals(entry.activityTo) ? entry.semanticFrom : entry.activityFrom;
    }

    private boolean inReturnCooldown(String key) {
        ReturnHistory history = returnHistory.get(key);
        return history != null && history.count >= 2 && navigationStep - history.lastStep < 64;
    }

    private void noteReturn(String key) {
        ReturnHistory previous = returnHistory.get(key);
        returnHistory.put(key, new ReturnHistory(previous == null ? 1 : 2, navigationStep));
    }

    private static final class ReturnHistory {
        final int count, lastStep;
        ReturnHistory(int count, int lastStep) { this.count = count; this.lastStep = lastStep; }
    }

    private boolean deferDirectEntry(SceneState state, Action action) {
        return deferAfterReturns(state.cycleId, action) || deferRepeatedEntry(state, action) || deferImmediateReturn(state, action);
    }

    private boolean deferImmediateReturn(SceneState source, Action action) {
        String key = returnFamilyKey(source, action);
        ReturnFamily history = key == null ? null : returnFamilies.get(key);
        if (history == null || !history.cooling(action.id, navigationStep)) return false;
        SceneState destination = scenes.get(history.scene);
        return destination != null && !destination.guideStep
                && frontierAction(history.scene, destination, null, true,
                    candidate -> !candidate.id.equals(history.exit) && !"back".equals(candidate.type)) == null;
    }

    private static String returnFamilyKey(SceneState source, Action action) {
        if (source == null || source.guideStep || !"tap".equals(action.type) || action.isOnboardingAdvance()
                || action.column != null || action.node == null) return null;
        String label = action.node.actionLabel().trim();
        if (label.isEmpty() && action.node.value("resource-id").isEmpty()) return null;
        // Duplicate siblings have coordinate suffixes for input. Use the original control identity
        // and the literal label for learning so row values are still distinguishable.
        return edgeKey(source.activity, edgeKey(action.duplicateGroup == null ? action.id : action.duplicateGroup, label));
    }

    private static final class ReturnFamily {
        final Map<String, String> landings = new HashMap<>();
        String scene, landing, firstSource, exit, firstLanding;
        int count, lastStep;
        boolean multipleSources, mixedLandings;

        void observe(String control, String destination) {
            if (firstLanding == null) firstLanding = destination;
            else if (!firstLanding.equals(destination)) mixedLandings = true;
            String prior = landings.putIfAbsent(control, destination);
            if (prior != null && !prior.equals(destination)) landings.put(control, "");
        }

        void note(TransitionSample entry, String exitAction, int step) {
            if (count == 0 || !entry.semanticTo.equals(landing) || step - lastStep >= 64) {
                count = 0;
                firstSource = entry.semanticFrom;
                multipleSources = false;
            }
            multipleSources |= !entry.semanticFrom.equals(firstSource);
            landing = entry.semanticTo;
            scene = entry.to;
            exit = exitAction;
            lastStep = step;
            count++;
        }

        boolean cooling(String control, int step) {
            if (count < 2 || !multipleSources) return false;
            String observed = landings.get(control);
            // Short sibling sampling delay, longer only for a control with a proven landing.
            return observed == null ? !mixedLandings && count >= 3 && step - lastStep < 12
                    : observed.equals(landing) && step - lastStep < 64;
        }
    }

    private boolean deferRepeatedEntry(SceneState state, Action action) {
        if (state.guideStep || action.duplicateGroup == null) return false;
        RepeatedEntry history = repeatedEntries.get(edgeKey(state.activity, action.duplicateGroup));
        String scene = history == null ? null : history.cooledLanding(action.id, navigationStep);
        SceneState destination = scenes.get(scene);
        return destination != null && frontierAction(scene, destination, null, true) == null;
    }

    // Only controls that needed disambiguation in a live hierarchy share this history.
    // Within a mixed family, only an observed, unambiguous control can inherit its landing's cooldown.
    private static final class RepeatedEntry {
        static final int COOLDOWN_STEPS = 12;
        static final int OBSERVED_CONTROL_STEPS = 64;
        final String landingSemantic;
        final Map<String, String> controlLandings = new HashMap<>();
        final Map<String, LandingExhaustions> exhaustions = new HashMap<>();
        boolean diverse;

        RepeatedEntry(String landingSemantic) { this.landingSemantic = landingSemantic; }

        void observe(String control, String landing) {
            if (!landing.equals(landingSemantic)) diverse = true;
            String previous = controlLandings.putIfAbsent(control, landing);
            if (previous != null && !previous.equals(landing)) controlLandings.put(control, "");
        }

        String cooledLanding(String control, int step) {
            LandingExhaustions history = exhaustions.get(diverse ? controlLandings.get(control) : landingSemantic);
            if (history == null || history.count < 3 || history.controls.size() < 2) return null;
            int window = diverse ? OBSERVED_CONTROL_STEPS : COOLDOWN_STEPS;
            Integer last = diverse ? history.controls.get(control) : Integer.valueOf(history.lastStep);
            return last != null && step - last < window ? history.scene : null;
        }

        String noteExhaustion(String control, String semantic, String scene, int step) {
            if (!semantic.equals(controlLandings.get(control))) return null;
            boolean wasCooling = cooledLanding(control, step) != null;
            LandingExhaustions history = exhaustions.computeIfAbsent(semantic, ignored -> new LandingExhaustions());
            int window = diverse ? OBSERVED_CONTROL_STEPS : COOLDOWN_STEPS;
            if (step - history.lastStep >= window) {
                history.count = 0;
                history.controls.clear();
            }
            history.count++;
            history.controls.put(control, step);
            history.lastStep = step;
            history.scene = scene;
            if (wasCooling || cooledLanding(control, step) == null) return null;
            return diverse ? "observed_control" : "uniform_family";
        }
    }

    private static final class LandingExhaustions {
        final Map<String, Integer> controls = new HashMap<>();
        int count, lastStep;
        String scene;
    }

    private void recordVisit(TransitionSample current, Action action, boolean newDestination) {
        navigationStep++;
        TransitionSample entry = entryVisit;
        ReturnFamily family = entryFamily;
        entryVisit = null;
        entryFamily = null;
        if (current.semanticFrom == null || current.semanticTo == null || current.activityFrom == null || current.activityTo == null) return;
        boolean tap = "tap".equals(action.type) && !action.isOnboardingAdvance();
        if (entry != null && entry.to.equals(current.from) && entry.semanticTo.equals(current.semanticFrom)) {
            boolean returned = entry.semanticFrom.equals(current.semanticTo) || (!newDestination
                    && !entry.activityFrom.equals(entry.activityTo) && entry.activityFrom.equals(current.activityTo));
            String entryKey = edgeKey(entry.semanticFrom, entry.action);
            String exitKey = edgeKey(returnOrigin(entry), edgeKey(entry.semanticTo, current.action));
            if (returned && (tap || "back".equals(action.type))) {
                if (family != null && !scenes.get(entry.to).guideStep) family.note(entry, action.id, navigationStep);
                noteReturn(entryKey);
                if (tap) noteReturn(exitKey);
                return;
            }
            if (family != null && entry.semanticTo.equals(family.landing)) family.count = 0;
            if (tap) returnHistory.remove(exitKey);
            if (newDestination && !returned) returnHistory.remove(entryKey);
        }
        if (tap && !current.semanticFrom.equals(current.semanticTo)) {
            entryVisit = current;
            String key = previousLocalCandidate ? returnFamilyKey(scenes.get(current.from), action) : null;
            if (key != null) {
                ReturnFamily observed = returnFamilies.computeIfAbsent(key, ignored -> new ReturnFamily());
                observed.observe(action.id, current.semanticTo);
                if (!current.activityFrom.equals(current.activityTo)) entryFamily = observed;
            }
        }
    }

    java.util.List<String[]> languageTaps(SceneState state) {
        if (state == null) return Collections.emptyList();
        if (state.languageTaps != null) return state.languageTaps;
        List<String[]> taps = new ArrayList<>();
        for (Action candidate : state.actions) {
            if (candidate.isScrollGesture() || "back".equals(candidate.type) || candidate.node == null) continue;
            taps.add(new String[] {candidate.node.actionLabel(), candidate.node.value("text"), candidate.node.value("resource-id")});
        }
        state.languageTaps = taps;
        return taps;
    }

    private static String optionLabel(Action action) {
        if (action.node == null || !"tap".equals(action.type)) return "";
        String text = action.node.value("text");
        if (!SafetyActionPolicy.isLanguageOptionLabel(text)) text = action.node.actionLabel();
        return SafetyActionPolicy.isLanguageOptionLabel(text) ? SafetyActionPolicy.normalizeLabel(text) : "";
    }

    private boolean explicitStartupPicker(SceneState state, String activity) {
        String name = SafetyActionPolicy.activitySimpleName(activity);
        boolean firstRun = name.contains("welcome") || name.contains("onboarding") || name.contains("setupwizard") || name.contains("introflow");
        if (!state.appLanguagePrompt && (!firstRun || state.otherPickerHeading)) return false;
        if (activity == null || name.contains("setting") || name.contains("launcher")) return false;
        int slash = activity.indexOf('/');
        if (SpecialHandler.isSystemSettings(slash < 0 ? activity : activity.substring(0, slash))) return false;
        if (!SafetyActionPolicy.isLanguagePickerPage(languageTaps(state))) return false;
        String first = "";
        for (Action action : state.actions) {
            String label = optionLabel(action);
            if (label.isEmpty()) continue;
            if (!first.isEmpty() && !first.equals(label)) return true;
            first = label;
        }
        return false;
    }

    private Action nextStartupPickerAction(SceneState state, String activity) {
        String accepted = startupLanguageAccepted.get(activity);
        if ((leftInitialLanguage && accepted == null) || "confirmed".equals(accepted)) return null;
        Action preferred = null, marked = null;
        for (Action action : state.actions) {
            String label = optionLabel(action);
            if (label.isEmpty()) continue;
            Node n = action.node;
            if ("true".equals(n.value("selected")) || "true".equals(n.value("checked"))) {
                if (marked != null) return null;
                marked = action;
            }
            if (preferred == null || n.top < preferred.node.top || n.top == preferred.node.top && n.left < preferred.node.left) {
                preferred = action;
            }
        }
        Action option = marked != null ? marked : preferred;
        if (option == null) return null;
        if (accepted == null && marked == null) return option;
        return accepted == null || accepted.equals(optionLabel(option)) ? startupLanguageConfirm(state) : null;
    }

    Action startupLanguageConfirm(SceneState state) {
        Action selected = null;
        int rank = 0;
        for (Action action : state.actions) {
            if (!"tap".equals(action.type) || action.node == null) continue;
            int next = 0;
            for (String value : new String[] {action.node.value("text"), action.node.actionLabel()}) {
                String label = SafetyActionPolicy.normalizeLabel(value);
                if (SafetyActionPolicy.isForwardLabel(label)) next = Math.max(next, 2);
                else if ("ok".equals(label) || "okay".equals(label) || "confirm".equals(label) || "done".equals(label) || "apply".equals(label) || "确定".equals(label) || "确认".equals(label) || "完成".equals(label)) next = Math.max(next, 1);
            }
            if (next > rank) {
                rank = next;
                selected = action;
            } else if (next != 0 && next == rank) {
                selected = null;
            }
        }
        return selected;
    }

    boolean startupConfirmUsable(SceneState state, Set<String> attempted, String scene, String cycleScene, String activity, Action action) {
        return startupConfirmStatus(state, attempted, scene, cycleScene, activity, action) == CandidateStatus.AVAILABLE;
    }

    private CandidateStatus startupConfirmStatus(SceneState state, Set<String> attempted, String scene, String cycleScene, String activity, Action action) {
        if (isBlocked(scene, cycleScene, action.id)) return CandidateStatus.BLOCKED;
        if (state.tried.contains(action.id) || attempted.contains(action.id)) return CandidateStatus.TRIED;
        return scheduler.eligible(activity, action) ? CandidateStatus.AVAILABLE : CandidateStatus.BUDGET;
    }

    boolean usable(SceneState state, Set<String> attempted, String scene, String cycleScene, String activity, Action action) {
        CandidateStatus status = candidateStatus(state, attempted, scene, cycleScene, activity, action);
        return status == CandidateStatus.AVAILABLE || status == CandidateStatus.TRIED && action.isOnboardingAdvance()
                && repeatableOnboarding.contains(onboardingKey(activity, state.semanticId, action));
    }

    private enum CandidateStatus { AVAILABLE, TRIED, BLOCKED, BUDGET, POLICY }

    private boolean policyAllows(SceneState state, String activity, Action action) {
        if (state.guideStep && OnboardingStep.isBackward(action)) return false;
        if ("tap".equals(action.type) && explicitStartupPicker(state, activity) && !OnboardingStep.isBackward(action))
            return action == nextStartupPickerAction(state, activity);
        String text = action.node == null ? "" : action.node.value("text");
        String description = action.node == null ? "" : action.node.actionLabel();
        String resource = action.node == null ? "" : action.node.value("resource-id");
        boolean scroll = action.isScrollGesture(), back = "back".equals(action.type);
        List<String[]> taps = languageTaps(state);
        return !SafetyActionPolicy.blocksLanguagePageAction(activity, action.type, scroll)
                && !SafetyActionPolicy.blocksLanguagePickerTap(taps, activity, text, description, resource, scroll, back)
                && !SafetyActionPolicy.blocksNamedLanguageResource(taps, activity, text, description, resource, scroll, back)
                && !SafetyActionPolicy.isLanguageChoice(activity, text, description)
                && (action.node == null || !SafetyActionPolicy.isLanguageChoice(activity, action.node.value("xtest-action-label"), ""));
    }

    private CandidateStatus candidateStatus(SceneState state, Set<String> attempted, String scene, String cycleScene, String activity, Action action) {
        if (!policyAllows(state, activity, action)) return CandidateStatus.POLICY;
        if (action.isOnboardingAdvance()) {
            if (blockedEdges.contains(edgeKey(scene, action.id))) return CandidateStatus.BLOCKED;
            return state.tried.contains(action.id) || onboardingTried.contains(onboardingKey(activity, state.semanticId, action))
                    ? CandidateStatus.TRIED : CandidateStatus.AVAILABLE;
        }
        if (isBlocked(scene, cycleScene, action.id)) return CandidateStatus.BLOCKED;
        CandidateStatus column = columnStatus(state, action);
        if (column != CandidateStatus.AVAILABLE) return column;
        if (action.isScrollGesture()) return state.attempts.getOrDefault(action.id, 0) < MAX_STABLE_SCROLL_ATTEMPTS
                ? CandidateStatus.AVAILABLE : CandidateStatus.BUDGET;
        if (state.tried.contains(action.id) || attempted.contains(action.id)
                || ("input".equals(action.type) && inputTried.contains(action.id))) return CandidateStatus.TRIED;
        return scheduler.eligible(activity, action) ? CandidateStatus.AVAILABLE : CandidateStatus.BUDGET;
    }

    private CandidateStatus columnStatus(SceneState state, Action action) {
        if (state.guideStep || action.column == null) return CandidateStatus.AVAILABLE;
        Set<String> samples = columnSamples.get(action.column);
        if (samples == null) return CandidateStatus.AVAILABLE;
        if (samples.size() >= MAX_VALUE_SAMPLES_PER_COLUMN) return CandidateStatus.BUDGET;
        return samples.contains(action.columnSample()) ? CandidateStatus.TRIED : CandidateStatus.AVAILABLE;
    }

    private String exhaustionEvidence(String scene, SceneState state) {
        int[] counts = new int[CandidateStatus.values().length];
        Set<String> attempted = semanticTried.getOrDefault(state.cycleId, Collections.emptySet());
        Action confirm = permittedStartupConfirm(state, attempted);
        for (Action action : state.actions) {
            CandidateStatus status = action == confirm ? startupConfirmStatus(state, attempted, scene, state.cycleId, state.activity, action)
                    : candidateStatus(state, attempted, scene, state.cycleId, state.activity, action);
            counts[status.ordinal()]++;
        }
        String frontier = ",\"knownFrontier\":false";
        for (Map.Entry<String, SceneState> entry : scenes.entrySet()) {
            Action remaining = frontierAction(entry.getKey(), entry.getValue(), null, true);
            if (remaining == null) continue;
            frontier = ",\"knownFrontier\":true,\"knownFrontierScene\":\"" + entry.getKey()
                    + "\",\"knownFrontierAction\":\"" + Guard.escape(remaining.id) + "\"";
            break;
        }
        return ",\"triedActions\":" + counts[CandidateStatus.TRIED.ordinal()] + ",\"blockedActions\":" + counts[CandidateStatus.BLOCKED.ordinal()]
                + ",\"budgetLimitedActions\":" + counts[CandidateStatus.BUDGET.ordinal()] + ",\"policyFilteredActions\":" + counts[CandidateStatus.POLICY.ordinal()]
                + frontier + ",\"confirmedProgressVersion\":" + confirmedProgressVersion();
    }

    void markExecuted(SceneState state, String cycleScene, String activity, Action action) {
        if (explicitStartupPicker(state, activity) && nextStartupPickerAction(state, activity) == action) {
            String option = optionLabel(action);
            startupLanguageAccepted.put(activity, option.isEmpty() ? "confirmed" : option);
            leftInitialLanguage = true;
        } else if (!state.guideStep && !action.isOnboardingAdvance()) {
            leftInitialLanguage = true;
            startupLanguageAccepted.clear();
        }
        if (!state.guideStep && action.column != null) {
            Set<String> samples = columnSamples.computeIfAbsent(action.column, ignored -> new HashSet<>());
            if (samples.size() < MAX_VALUE_SAMPLES_PER_COLUMN && samples.add(action.columnSample())) emit("picker_column_sampled", activity, ",\"column\":\"" + action.column +
                    "\",\"samples\":" + samples.size() + ",\"limit\":" + MAX_VALUE_SAMPLES_PER_COLUMN);
        }
        Set<String> attempted = semanticTried.computeIfAbsent(cycleScene, ignored -> new HashSet<>());
        int attempts = state.attempts.getOrDefault(action.id, 0) + 1;
        state.attempts.put(action.id, attempts);
        if (action.isScrollGesture()) {
            state.nonScrollSelections = 0;
            if (attempts >= MAX_STABLE_SCROLL_ATTEMPTS) state.tried.add(action.id);
        } else {
            state.nonScrollSelections++;
            state.tried.add(action.id);
            if (action.isOnboardingAdvance()) {
                String key = onboardingKey(activity, state.semanticId, action);
                onboardingTried.add(key);
                repeatableOnboarding.remove(key);
            } else {
                attempted.add(action.id);
            }
        }
        if ("input".equals(action.type)) inputTried.add(action.id);
        scheduler.recordExecuted(activity, action);
    }

    /**
     * A page can be observed as an ordinary page before a later successor proves
     * that the sequence is a guide. Move already consumed forward controls back
     * into the guide budget so the sequence can resume from its first page.
     */
    private void promoteGuideActions(SceneState state) {
        Set<String> attempted = semanticTried.get(state.cycleId);
        for (Action action : state.actions) {
            if (!action.isOnboardingAdvance()) continue;
            state.tried.remove(action.id);
            state.attempts.remove(action.id);
            if (attempted != null) attempted.remove(action.id);
        }
    }

    static boolean hasOnboardingAdvance(List<Action> actions) {
        for (Action action : actions) if (action.isOnboardingAdvance()) return true;
        return false;
    }

    static final class OnboardingStep {
        static boolean isBackward(Action action) {
            if ("back".equals(action.type) || "swipe_right".equals(action.type) || "scroll_backward".equals(action.type)) return true;
            if (action.node == null || !action.isNodePress()) return false;
            String label = SafetyActionPolicy.normalizeLabel(action.node.actionLabel());
            return Arrays.asList("back", "previous", "go back", "retour", "précédent", "précédente", "revenir",
                    "返回", "上一步", "上一页").contains(label);
        }

        static boolean onlyBack(List<Action> actions) {
            if (actions.isEmpty()) return false;
            for (Action action : actions) if (!isBackward(action)) return false;
            return true;
        }

        // Continue alone is ambiguous. Accept a successor after an observed forward tap.
        static boolean matches(List<Action> actions, boolean priorGuide, boolean reachedByAdvance) {
            boolean advance = false, back = false;
            int choices = 0, pickerRows = 0, numericRows = 0;
            for (Action action : actions) {
                if (isBackward(action)) back = true;
                else if ("tap".equals(action.type) && action.node.isOnboardingAdvance()) advance = true;
                else if ("tap".equals(action.type) && "true".equals(action.node.value("checkable"))) choices++;
                else if (priorGuide && "tap".equals(action.type) && "true".equals(action.node.value("xtest-scroll-item"))) {
                    pickerRows++;
                    if (action.node.actionLabel().trim().matches("\\p{Nd}+")) numericRows++;
                }
                else if (!action.isScrollGesture() && !"input".equals(action.type)) return false;
            }
            if (pickerRows > 0) return priorGuide && back && advance && numericRows >= 2;
            return advance && (priorGuide || reachedByAdvance && back)
                    || choices >= 2 && (priorGuide || back) || priorGuide && (back || actions.isEmpty());
        }
    }

    static String onboardingKey(String activity, String semanticScene, Action action) {
        return (activity == null ? "" : activity.toLowerCase(Locale.ROOT)) + "|" +
                (semanticScene == null ? "" : semanticScene) + "|" + action.id;
    }

    private static Set<String> pageCandidateKeys(List<Action> actions) {
        Set<String> keys = new HashSet<>();
        for (Action action : actions) if (action.node != null) keys.add(action.id);
        return keys;
    }

    boolean recordTransition(String scene, String semanticScene, String cycleScene, String viewportScene, boolean newScene, boolean globallyNewState, String activity) {
        if (previousScene == null || previousAction == null) return true;
        if (previousScene.equals(scene) && System.currentTimeMillis() - previousActionAt < 1200) return false;
        if (newScene && !"back".equals(previousAction.type) && !previousScene.equals(scene)) {
            parents.putIfAbsent(scene, previousScene);
        }
        Map<String, String> edges = transitions.get(previousScene);
        if (edges == null) {
            edges = new LinkedHashMap<>();
            transitions.put(previousScene, edges);
        }
        Map<String, EdgeStats> sourceStats = transitionStats.computeIfAbsent(previousScene, ignored -> new LinkedHashMap<>());
        EdgeStats stats = sourceStats.computeIfAbsent(previousAction.id, ignored -> new EdgeStats());
        stats.observe(scene);
        String old = edges.put(previousAction.id, stats.preferred());
        if (!scene.equals(old)) {
            emit("scene_transition", activity, ",\"from\":\"" + previousScene + "\",\"action\":\"" + Guard.escape(previousAction.id) + "\",\"to\":\"" + scene + "\"");
        }
        if (previousAction.isScrollGesture()) {
            boolean progressed = previousViewportScene != null && !previousViewportScene.equals(viewportScene);
            emit(progressed ? "scroll_progress" : "scroll_stall", activity, ",\"from\":\"" + previousScene + "\",\"to\":\"" + scene + "\",\"viewportFrom\":\"" + previousViewportScene + "\",\"viewportTo\":\"" + viewportScene + "\"");
        }
        if ("back".equals(previousAction.type)) {
            String expected = parents.get(previousScene);
            if (expected == null || !expected.equals(scene)) {
                blockEdge(previousScene, previousCycleScene, previousAction.id, "backtrack_mismatch", activity);
            }
        }
        TransitionSample sample = new TransitionSample(previousScene, previousCycleScene, previousActivity, previousAction.id, scene, cycleScene, activity);
        SceneState landed = scenes.get(scene);
        if (!navigationInterrupted && previousPageCandidates != null && Objects.equals(activity, previousActivity)
                && landed != null && !landed.paywall && !landed.guideStep && !hasOnboardingAdvance(landed.actions)) {
            Set<String> keys = pageCandidateKeys(landed.actions);
            int common = 0;
            for (String key : keys) if (previousPageCandidates.contains(key)) common++;
            int added = keys.size() - common;
            boolean newEdge = !Objects.equals(previousCycleScene, cycleScene) && !confirmedForwardEdges.contains(sample.exactKey());
            emit("page_progress", activity, ",\"number\":" + pageActionSequence + ",\"from\":\"" + Guard.escape(previousScene) + "\",\"to\":\"" + Guard.escape(scene)
                    + "\",\"pageProgress\":{\"common\":" + common + ",\"union\":" + (previousPageCandidates.size() + added)
                    + ",\"added\":" + added + ",\"newState\":" + globallyNewState + ",\"newEdge\":" + newEdge + "}");
        }
        previousPageCandidates = null;
        if (!navigationInterrupted) {
            if (previousLocalCandidate && (!previousAction.isScrollGesture() || !Objects.equals(previousViewportScene, viewportScene))) {
                scenes.get(previousScene).completedLocalActions.add(previousAction.id);
                String source = previousAction.isOnboardingAdvance() ? previousSemanticScene : previousCycleScene;
                confirmedActions.add(edgeKey(source, previousAction.id));
            }
            if (!"back".equals(previousAction.type) && !Objects.equals(previousCycleScene, cycleScene)
                    && (previousLocalCandidate || previousReplay != null && !scene.equals(previousReplay.expectedLanding))) {
                confirmedForwardEdges.add(sample.exactKey());
            }
            recordVisit(sample, previousAction, globallyNewState);
            landedRepeatedEntry = null;
            if (previousLocalCandidate && previousAction.duplicateGroup != null && !scenes.get(previousScene).guideStep) {
                String group = edgeKey(previousActivity, previousAction.duplicateGroup);
                RepeatedEntry history = repeatedEntries.computeIfAbsent(group, ignored -> new RepeatedEntry(semanticScene));
                history.observe(previousAction.id, semanticScene);
                if (entryVisit == sample && !globallyNewState) landedRepeatedEntry = history;
            }
            if (previousActivity != null && previousSemanticScene != null && semanticScene != null && activity != null) {
                emit("navigation_sample", activity, ",\"from\":\"" + Guard.escape(previousScene) + "\",\"to\":\"" + Guard.escape(scene)
                    + "\",\"fromActivity\":\"" + Guard.escape(previousActivity) + "\",\"fromSemantic\":\"" + Guard.escape(previousSemanticScene)
                    + "\",\"toSemantic\":\"" + Guard.escape(semanticScene) + "\",\"action\":\"" + Guard.escape(previousAction.id)
                    + "\",\"back\":" + "back".equals(previousAction.type) + ",\"knownPathReplay\":" + (previousReplay != null) + ",\"first\":" + firstNavigationSample);
                firstNavigationSample = false;
            } else {
                firstNavigationSample = true;
            }
        }
        if (!"input".equals(previousAction.type)) {
            scheduler.recordTransition(previousActivity, previousAction, globallyNewState, !Objects.equals(previousActivity, activity), previousSemanticScene != null && previousSemanticScene.equals(semanticScene));
            String semanticPair = sample.exactKey();
            // A renewed route was earned by a distinct completed destination action.
            // Count a mislanding or an interrupted replay against the normal loop limit.
            boolean productiveReplay = previousReplay != null && previousReplay.renewed && !navigationInterrupted && scene.equals(previousReplay.expectedLanding);
            if (productiveReplay) recentTransitions.clear();
            recentTransitions.addLast(sample);
            while (recentTransitions.size() > MAX_RECENT_TRANSITIONS) recentTransitions.removeFirst();
            int transitionCount = productiveReplay ? 1 : semanticTransitionCounts.getOrDefault(semanticPair, 0) + 1;
            semanticTransitionCounts.put(semanticPair, transitionCount);
            if (transitionCount >= REPEATED_TRANSITION_LIMIT) {
                blockEdge(previousScene, previousCycleScene, previousAction.id, "repeated_transition", activity);
            }
            int period = repeatedCyclePeriod();
            if (period > 0) {
                blockRepeatedCycle(period, activity);
                emit("cycle_detected", activity, ",\"period\":" + period + ",\"repetitions\":" + CYCLE_REPETITIONS + ",\"from\":\"" + previousScene + "\",\"action\":\"" + Guard.escape(previousAction.id) + "\",\"to\":\"" + scene + "\"");
            }
        }
        previousScene = null;
        previousSemanticScene = null;
        previousCycleScene = null;
        previousViewportScene = null;
        previousActivity = null;
        previousAction = null;
        previousReplay = null;
        previousLocalCandidate = false;
        return true;
    }

    void blockRepeatedCycle(int period, String activity) {
        List<TransitionSample> values = new ArrayList<>(recentTransitions);
        int start = Math.max(0, values.size() - period);
        for (int i = start; i < values.size(); i++) {
            TransitionSample sample = values.get(i);
            boolean exact = true;
            for (int repeat = 1; repeat < CYCLE_REPETITIONS; repeat++) {
                if (!sample.exactKey().equals(values.get(i - repeat * period).exactKey())) {
                    exact = false;
                    break;
                }
            }
            if (exact) blockEdge(sample.from, sample.semanticFrom, sample.action, "repeated_cycle", activity);
        }
    }

    int repeatedCyclePeriod() {
        List<TransitionSample> values = new ArrayList<>(recentTransitions);
        for (int period = 1; period <= MAX_CYCLE_PERIOD; period++) {
            int required = period * CYCLE_REPETITIONS;
            if (values.size() < required) continue;
            int start = values.size() - required;
            boolean same = true;
            for (int i = start + period; i < values.size(); i++) {
                if (!values.get(i).cycleKey().equals(values.get(i - period).cycleKey())) {
                    same = false;
                    break;
                }
            }
            if (same) return period;
        }
        return 0;
    }

    void blockEdge(String scene, String semanticScene, String action, String reason, String activity) {
        boolean added = blockedEdges.add(edgeKey(scene, action));
        added |= blockedSemanticEdges.add(edgeKey(semanticScene, action));
        if (added) emit("edge_blocked", activity, ",\"scene\":\"" + scene + "\",\"action\":\"" + Guard.escape(action) + "\",\"reason\":\"" + reason + "\"");
    }

    boolean isBlocked(String scene, String semanticScene, String action) {
        return blockedEdges.contains(edgeKey(scene, action)) || blockedSemanticEdges.contains(edgeKey(semanticScene, action));
    }

    static String edgeKey(String scene, String action) { return (scene == null ? "" : scene) + "|" + action; }

    RouteReplay findPath(String start) {
        RouteReplay preferred = findPath(start, false);
        return preferred == null && (!returnHistory.isEmpty() || !repeatedEntries.isEmpty()) ? findPath(start, true) : preferred;
    }

    private RouteReplay findPath(String start, boolean allowDeferred) {
        ArrayDeque<PathNode> queue = new ArrayDeque<>();
        Set<String> seen = new HashSet<>();
        Map<String, String> firstEdges = transitions.get(start);
        if (firstEdges == null) return null;
        SceneState startState = scenes.get(start);
        for (Map.Entry<String, String> edge : firstEdges.entrySet()) {
            Action first = startState.action(edge.getKey());
            if (replayAllowed(start, startState, first)
                    && (allowDeferred || !deferAfterReturns(startState.cycleId, first) && !deferImmediateReturn(startState, first))
                    && !start.equals(edge.getValue()) && seen.add(edgeKey(edge.getValue(), first.id)))
                queue.add(new PathNode(edge.getValue(), first, startState, null, sampledColumn(startState, first)));
        }
        while (!queue.isEmpty()) {
            PathNode current = queue.removeFirst();
            SceneState state = scenes.get(current.scene);
            if (state == null) continue;
            String origin = current.parent.activity.equals(state.activity) ? current.parent.cycleId : current.parent.activity;
            Action target = frontierAction(current.scene, state, origin, allowDeferred,
                    current.includesSampledColumn ? action -> columnGoalAvailable(current, state, action) : null);
            if (target != null) {
                String route = start + "|" + current.first.id + "|" + current.scene;
                int completed = state.completedLocalActions.size();
                Integer previous = routedAtCompletedCount.get(route);
                if (previous == null || completed > previous) {
                    routedAtCompletedCount.put(route, completed);
                    String firstColumn = sampledColumn(startState, current.first);
                    if (firstColumn != null) replayedColumnGoals.add(edgeKey(firstColumn, edgeKey(state.activity, target.id)));
                    return new RouteReplay(current.first, firstEdges.get(current.first.id), previous != null, current.scene, target.id);
                }
            }
            Map<String, String> edges = transitions.get(current.scene);
            if (edges == null) continue;
            for (Map.Entry<String, String> edge : edges.entrySet()) {
                Action traversed = state.action(edge.getKey());
                if (replayAllowed(current.scene, state, traversed)
                        && (allowDeferred || !deferAfterReturns(state.cycleId, traversed, origin) && !deferImmediateReturn(state, traversed))
                        && !start.equals(edge.getValue()) && seen.add(edgeKey(edge.getValue(), current.first.id))) {
                    queue.addLast(new PathNode(edge.getValue(), current.first, state, current, sampledColumn(state, traversed)));
                }
            }
        }
        return null;
    }

    private String sampledColumn(SceneState state, Action action) {
        return columnStatus(state, action) == CandidateStatus.AVAILABLE ? null : action.column;
    }

    private boolean columnGoalAvailable(PathNode path, SceneState state, Action target) {
        if (target.column != null) return false;
        String goal = edgeKey(state.activity, target.id);
        for (PathNode hop = path; hop != null && hop.includesSampledColumn; hop = hop.previous) {
            if (hop.column != null && replayedColumnGoals.contains(edgeKey(hop.column, goal))) return false;
        }
        return true;
    }

    private Action permittedStartupConfirm(SceneState state, Set<String> attempted) {
        if (explicitStartupPicker(state, state.activity)) {
            Action next = nextStartupPickerAction(state, state.activity);
            return next != null && optionLabel(next).isEmpty() ? next : null;
        }
        return null;
    }

    private boolean replayAllowed(String scene, SceneState state, Action action) {
        if (action == null || isBlocked(scene, state.cycleId, action.id) || "input".equals(action.type)) return false;
        if ("back".equals(action.type) && (state.paywall || observedTaskRoots.contains(edgeKey(state.activity, state.semanticId)))) return false;
        return policyAllows(state, state.activity, action)
                || action == permittedStartupConfirm(state, semanticTried.getOrDefault(state.cycleId, Collections.emptySet()));
    }

    private Action frontierAction(String scene, SceneState state, String origin, boolean allowDeferred) {
        return frontierAction(scene, state, origin, allowDeferred, null);
    }

    private Action frontierAction(String scene, SceneState state, String origin, boolean allowDeferred,
                                  java.util.function.Predicate<Action> goalAllowed) {
        Set<String> attempted = semanticTried.getOrDefault(state.cycleId, Collections.emptySet());
        Action confirm = permittedStartupConfirm(state, attempted);
        if (confirm != null && (goalAllowed == null || goalAllowed.test(confirm))
                && startupConfirmUsable(state, attempted, scene, state.cycleId, state.activity, confirm)
                && (allowDeferred || !deferAfterReturns(state.cycleId, confirm, origin))) return confirm;
        for (Action action : state.actions) {
            if ((goalAllowed == null || goalAllowed.test(action))
                    && candidateStatus(state, attempted, scene, state.cycleId, state.activity, action) == CandidateStatus.AVAILABLE
                    && (allowDeferred || !deferAfterReturns(state.cycleId, action, origin) && !deferRepeatedEntry(state, action)
                            && !deferImmediateReturn(state, action))) return action;
        }
        return null;
    }

    void execute(Action action, String activity, String scene, String hierarchy) throws Exception {
        execute(action, activity, scene, hierarchy, false);
    }

    private void execute(Action action, String activity, String scene, String hierarchy, boolean verifyForwardTap) throws Exception {
        if ("pinch".equals(action.type) || "rotate".equals(action.type)) {
            String body = "{\"token\":\"" + Guard.escape(config.controlToken) + "\",\"activity\":\"" + Guard.escape(activity) + "\",\"kind\":\"" + action.type + "\"}";
            input.confirmTouch(activity, hierarchy, null, -1, -1, -1, -1);
            input.requireInteractive();
            emit("advanced_gesture_requested", activity, ",\"scene\":\"" + scene + "\",\"gesture\":\"" + action.type + "\"");
            Guard.post("http://127.0.0.1:7912/v1/monkey/gesture", body);
            emit("advanced_gesture", activity, ",\"scene\":\"" + scene + "\",\"gesture\":\"" + action.type + "\"");
        } else if ("tap".equals(action.type) || "long".equals(action.type)) {
            if (action.node.pressOccluded()) throw new IOException("node has no exposed touch area");
            int x = action.node.pressX(), y = action.node.pressY();
            boolean longPress = "long".equals(action.type);
            String fresh = input.confirmTouch(activity, hierarchy, action.node, x, y, x, y);
            if (verifyForwardTap && !hierarchy.equals(fresh)) {
                SceneSnapshot observed = SceneSnapshot.parse(config, activity, fresh, false);
                if (!scene.equals(observed.id) || !SpecialHandler.classifyEvidence(config.packageName, activity, fresh).isEmpty()
                        || observed.actions.stream().noneMatch(a -> a.id.equals(action.id) && a.node.ordinaryForwardTap()
                            && a.node.pressX() == x && a.node.pressY() == y)) throw new ShellInput.TouchChanged();
            }
            if (longPress) input.longPress(x, y);
            else input.tap(x, y);
            emit(longPress ? "node_long_click" : "node_tap", activity, ",\"scene\":\"" + scene
                    + "\",\"node\":\"" + Guard.escape(action.node.key()) + "\",\"x\":" + x + ",\"y\":" + y);
        } else if (action.isScrollGesture()) {
            SafeTouchRegion safe = input.safeTouchRegion(hierarchy);
            if (safe == null) throw new IOException("display geometry unavailable for node scroll");
            boolean horizontal = action.type.startsWith("swipe_");
            boolean increasing = "scroll_backward".equals(action.type) || "swipe_right".equals(action.type);
            Node node = action.node;
            int[] path = safe.scrollPath(node.left, node.top, node.right, node.bottom, horizontal, increasing);
            if (path == null) throw new IOException("node has no scrollable span inside the display gesture margins");
            input.confirmTouch(activity, hierarchy, node, path[0], path[1], path[2], path[3]);
            input.swipe(path[0], path[1], path[2], path[3]);
            String direction = horizontal ? (increasing ? "right" : "left") : (increasing ? "backward" : "forward");
            emit("node_scroll", activity, ",\"scene\":\"" + scene + "\",\"direction\":\"" + direction + "\",\"node\":\"" + Guard.escape(node.key()) +
                    "\",\"startX\":" + path[0] + ",\"startY\":" + path[1] + ",\"endX\":" + path[2] + ",\"endY\":" + path[3]);
        } else if ("input".equals(action.type)) {
            int x = action.node.centerX(), y = action.node.centerY();
            input.confirmTouch(activity, hierarchy, action.node, x, y, x, y);
            input.tap(x, y);
            emit("input_focus_tap", activity, ",\"scene\":\"" + scene + "\",\"node\":\""
                    + Guard.escape(action.node.fieldKey()) + "\",\"x\":" + x + ",\"y\":" + y);
            Thread.sleep(100);
            input.confirmFieldFocus(activity, hierarchy, action.node);
            input.keyCombination("113", "29");
            Thread.sleep(100);
            input.key("KEYCODE_DEL");
            if (!action.text.isEmpty()) input.text(config.controlToken, action.text);
            emit("node_input", activity, ",\"scene\":\"" + scene + "\",\"node\":\"" + Guard.escape(action.node.fieldKey()) + "\",\"inputKind\":\"" + action.inputKind + "\",\"inputLength\":" + action.text.codePointCount(0, action.text.length()) + ",\"inputSeed\":" + config.seed);
            input.dismissVisibleKeyboard();
        } else {
            input.key("KEYCODE_BACK");
            emit("dfs_backtrack", activity, ",\"scene\":\"" + scene + "\"");
        }
    }

    void emit(String state, String activity, String extra) {
        if ("node_tap".equals(state) || "node_long_click".equals(state) || "input_focus_tap".equals(state)
                || "coordinate_action".equals(state)) extra += input.lastPointField();
        System.out.println("{\"state\":\"" + state + "\",\"package\":\"" + config.packageName + "\",\"activity\":\"" + Guard.escape(activity == null ? "" : activity) + "\"" + extra + ",\"time\":" + System.currentTimeMillis() + "}");
    }

    static List<String[]> inputProbes(long seed, String field, int casesPerField, int maxLength) throws Exception {
        String ascii = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789";
        String digits = "0123456789";
        String cjk = "测试边界中文输入验证内容样例";
        String symbols = "!@#$%^&*()_+-=[]{}:,.?/\\|";
        String emoji = "😀🚀✨🧪✅🌟🌈🎉";
        List<String[]> probes = new ArrayList<>();
        probes.add(new String[]{"ascii_short", generatedText(seed, field, "ascii_short", ascii, Math.min(8, maxLength))});
        probes.add(new String[]{"empty", ""});
        probes.add(new String[]{"whitespace", limitText("   ", maxLength)});
        probes.add(new String[]{"ascii_min", generatedText(seed, field, "ascii_min", ascii, Math.min(1, maxLength))});
        probes.add(new String[]{"ascii_boundary_minus_1", generatedText(seed, field, "ascii_boundary_minus_1", ascii, Math.min(31, maxLength))});
        probes.add(new String[]{"ascii_boundary", generatedText(seed, field, "ascii_boundary", ascii, Math.min(32, maxLength))});
        probes.add(new String[]{"ascii_boundary_plus_1", generatedText(seed, field, "ascii_boundary_plus_1", ascii, Math.min(33, maxLength))});
        probes.add(new String[]{"ascii_max", generatedText(seed, field, "ascii_max", ascii, maxLength)});
        probes.add(new String[]{"cjk", generatedText(seed, field, "cjk", cjk, Math.min(8, maxLength))});
        probes.add(new String[]{"symbols", generatedText(seed, field, "symbols", symbols, Math.min(12, maxLength))});
        probes.add(new String[]{"emoji", generatedText(seed, field, "emoji", emoji, Math.min(4, maxLength))});
        probes.add(new String[]{"mixed", limitText(generatedText(seed, field, "mixed_ascii", ascii, 5) + generatedText(seed, field, "mixed_cjk", cjk, 3) + generatedText(seed, field, "mixed_symbol", symbols, 3) + generatedText(seed, field, "mixed_emoji", emoji, 2), maxLength)});
        probes.add(new String[]{"numeric_zero", limitText("0", maxLength)});
        probes.add(new String[]{"numeric_negative", limitText("-" + generatedText(seed, field, "numeric_negative", digits, 6), maxLength)});
        probes.add(new String[]{"numeric_decimal", limitText(generatedText(seed, field, "numeric_decimal_a", digits, 3) + "." + generatedText(seed, field, "numeric_decimal_b", digits, 4), maxLength)});
        probes.add(new String[]{"email_valid", limitText(generatedText(seed, field, "email_valid", ascii, 8).toLowerCase(Locale.ROOT) + "@example.test", maxLength)});
        probes.add(new String[]{"email_invalid", limitText(generatedText(seed, field, "email_invalid", ascii, 6).toLowerCase(Locale.ROOT) + "..@", maxLength)});
        probes.add(new String[]{"leading_trailing_space", limitText("  " + generatedText(seed, field, "trim", ascii, 8) + "  ", maxLength)});
        return new ArrayList<>(probes.subList(0, Math.min(casesPerField, probes.size())));
    }

    static String generatedText(long seed, String field, String kind, String alphabet, int length) throws Exception {
        int[] values = alphabet.codePoints().toArray();
        StringBuilder result = new StringBuilder();
        for (int index = 0; index < length; index++) {
            byte[] sum = MessageDigest.getInstance("SHA-256").digest((seed + "|" + field + "|" + kind + "|" + index).getBytes(StandardCharsets.UTF_8));
            result.appendCodePoint(values[(sum[0] & 0xff) % values.length]);
        }
        return result.toString();
    }

    static String limitText(String value, int maxLength) {
        int count = value.codePointCount(0, value.length());
        return count <= maxLength ? value : value.substring(0, value.offsetByCodePoints(0, maxLength));
    }

    private static void verifyObservedReturns(Config config, SceneSnapshot parent, SceneSnapshot detail) {
        NodeExplorer explorer = new NodeExplorer(config, new ShellInput());
        Action open = parent.actions.get(0), exit = detail.actions.get(0), fresh = detail.actions.get(1);
        TransitionSample enter = new TransitionSample(parent.id, parent.cycleId, "source", open.id, detail.id, detail.cycleId, "target");
        TransitionSample leave = new TransitionSample(detail.id, detail.cycleId, "target", exit.id, parent.id, parent.cycleId, "source");
        for (int i = 0; i < 2; i++) {
            explorer.recordVisit(enter, open, i == 0);
            explorer.recordVisit(leave, exit, false);
        }
        if (!explorer.deferAfterReturns(parent.cycleId, open)) throw new AssertionError("repeated entry stayed preferred");
        explorer.recordVisit(enter, open, false);
        SceneState state = new SceneState(detail);
        if (explorer.nextUntried(state, detail.id, detail.semanticId, detail.cycleId, "target") != fresh)
            throw new AssertionError("a learned exit outranked a fresh detail action");
        state.tried.add(fresh.id);
        if (explorer.nextUntried(state, detail.id, detail.semanticId, detail.cycleId, "target") != exit)
            throw new AssertionError("the only available exit was lost");
        state.activity = "target";
        explorer.scenes.put(detail.id, state);
        SceneState goal = new SceneState(new SceneSnapshot("goal", 1, Collections.singletonList(fresh)));
        goal.activity = "source";
        explorer.scenes.put("goal", goal);
        Map<String, String> routes = new LinkedHashMap<>();
        routes.put(exit.id, "goal");
        routes.put(fresh.id, "goal");
        explorer.transitions.put(detail.id, routes);
        if (explorer.findPath(detail.id).first != fresh) throw new AssertionError("a learned return won the route to a fresh action");
        routes.remove(fresh.id);
        if (explorer.findPath(detail.id).first != exit) throw new AssertionError("the only route to a fresh action was lost");
        explorer.routedAtCompletedCount.clear();
        explorer.semanticTried.put(goal.cycleId, Collections.singleton(fresh.id));
        if (explorer.findPath(detail.id) != null) throw new AssertionError("graph routed to an exhausted semantic action");
        explorer.recordVisit(new TransitionSample(detail.id, detail.cycleId, "target", exit.id, "new", "new", "source"), exit, true);
        if (explorer.deferAfterReturns(parent.cycleId, open)) throw new AssertionError("a productive source variant was penalized");
        explorer.recordVisit(enter, open, false);
        explorer.interruptNavigation();
        if (explorer.entryVisit != null || !explorer.navigationInterrupted) throw new AssertionError("handoff retained an entry");
    }

    private static void verifyRepeatedEntries(Config config, String detailXml, String rowTag) throws Exception {
        String list = config.packageName + "/.List", detail = config.packageName + "/.Details";
        StringBuilder rows = new StringBuilder("<hierarchy>");
        for (int i = 0; i < 7; i++) {
            rows.append(rowTag).append("text=\"Card\" bounds=\"[0,").append(50 * i)
                    .append("][120,").append(50 * i + 40).append("]\"/>");
        }
        String listXml = rows + "</hierarchy>";
        String choicesXml = rows + rowTag + "text=\"Other\" bounds=\"[0,360][120,400]\"/></hierarchy>";
        NodeExplorer explorer = new NodeExplorer(config, new ShellInput() {
            @Override void tap(int x, int y) {}
        });
        SceneSnapshot landing = SceneSnapshot.parse(config, detail, detailXml, false);
        SceneState visited = new SceneState(landing);
        visited.tried.add(landing.actions.get(0).id);
        visited.tried.add("back");
        explorer.scenes.put(landing.id, visited);
        explorer.scheduler.observeState(detail + "|" + landing.semanticId);
        for (int i = 0; i < 3; i++) {
            if (explorer.act(list, false, listXml) != ActResult.EXECUTED || explorer.previousReplay != null
                    || explorer.act(detail, false, detailXml) != ActResult.EXHAUSTED)
                throw new AssertionError("expected direct sibling entry followed by local exhaustion");
            explorer.interruptNavigation();
        }
        NodeExplorer resumed = new NodeExplorer(config, explorer.input);
        resumed.inheritHistory(explorer);
        if (resumed.act(list, false, choicesXml) != ActResult.EXECUTED
                || !"Other".equals(resumed.previousAction.node.actionLabel()))
            throw new AssertionError("an exhausted sibling outranked an untested choice after refresh");
        resumed.interruptNavigation();
        if (resumed.act(list, false, listXml) != ActResult.EXECUTED || resumed.previousAction.duplicateGroup == null)
            throw new AssertionError("the only available sibling was lost");
        SceneState source = resumed.scenes.get(resumed.previousScene);
        Action sibling = resumed.previousAction;
        if (!resumed.deferRepeatedEntry(source, sibling)) throw new AssertionError("missing sibling cooldown");
        int step = resumed.navigationStep;
        resumed.navigationStep += RepeatedEntry.COOLDOWN_STEPS;
        if (resumed.deferRepeatedEntry(source, sibling)) throw new AssertionError("sibling cooldown never expired");
        resumed.navigationStep = step;
        visited.tried.remove(landing.actions.get(0).id);
        if (resumed.deferRepeatedEntry(source, sibling)) throw new AssertionError("a reopened frontier stayed deferred");
        visited.tried.add(landing.actions.get(0).id);
        if (resumed.act(detail, false, detailXml.replace("Item 12", "Settings")) != ActResult.EXECUTED
                || resumed.deferRepeatedEntry(source, sibling))
            throw new AssertionError("a distinct detail in the same Activity retained the shared penalty");
        RepeatedEntry mixed = resumed.repeatedEntries.get(edgeKey(source.activity, sibling.duplicateGroup));
        String depleted = mixed.controlLandings.entrySet().stream().filter(e -> landing.semanticId.equals(e.getValue()))
                .findFirst().get().getKey();
        if (mixed.cooledLanding(depleted, resumed.navigationStep) == null
                || mixed.cooledLanding("unobserved", resumed.navigationStep) != null)
            throw new AssertionError("mixed group lost observed depletion or penalized an untested sibling");
        mixed.observe("another", landing.semanticId);
        if (mixed.cooledLanding("another", resumed.navigationStep) != null
                || !"observed_control".equals(mixed.noteExhaustion("another", landing.semanticId, landing.id, resumed.navigationStep)))
            throw new AssertionError("a mixed entry needs its own exhausted arrival");
        mixed.observe(depleted, "distinct");
        if (mixed.cooledLanding(depleted, resumed.navigationStep) != null
                || mixed.cooledLanding("another", resumed.navigationStep + RepeatedEntry.OBSERVED_CONTROL_STEPS) != null)
            throw new AssertionError("an ambiguous control or expired sample retained its penalty");
    }

    private static void verifyReturnVariants(Config config, SceneSnapshot list, SceneSnapshot detail) {
        NodeExplorer explorer = new NodeExplorer(config, new ShellInput());
        Action row = list.actions.get(0), exit = detail.actions.get(0), aside = detail.actions.get(1);
        SceneState dest = new SceneState(detail);
        dest.activity = "detail";
        for (Action action : dest.actions) dest.tried.add(action.id);
        explorer.scenes.put(detail.id, dest);
        SceneState source = null;
        Action sibling = null;
        for (int i = 0; i < 4; i++) {
            sibling = row.withAnchor("position" + i);
            sibling.duplicateGroup = row.id;
            String id = "variant" + i;
            source = new SceneState(new SceneSnapshot(id, 2, Arrays.asList(sibling, aside)));
            source.activity = "list";
            explorer.scenes.put(id, source);
            explorer.previousLocalCandidate = true;
            explorer.recordVisit(new TransitionSample(id, id, "list", sibling.id, detail.id, detail.cycleId, "detail"), sibling, false);
            if (i == 0) explorer.interruptNavigation();
            explorer.previousLocalCandidate = false; // The graph can choose a known exit as its first hop.
            explorer.recordVisit(new TransitionSample(detail.id, detail.cycleId, "detail", exit.id,
                    id, id, "list"), exit, false);
            if (i == 2 && explorer.returnFamilies.get(returnFamilyKey(source, sibling)).count != 2)
                throw new AssertionError("an interrupted visit trained a return");
        }
        if (!explorer.deferImmediateReturn(source, sibling)
                || explorer.nextUntried(source, "next", "next", "next", "list") != aside)
            throw new AssertionError("a direct entry kept outranking fresh work after replayed exits");
        source.tried.add(aside.id);
        if (explorer.nextUntried(source, "next", "next", "next", "list") != sibling)
            throw new AssertionError("the only available entry was lost");
        Action untested = row.withAnchor("new-position");
        untested.duplicateGroup = row.id;
        if (!explorer.deferImmediateReturn(source, untested)) throw new AssertionError("sibling evidence was lost");
        explorer.navigationStep += 12;
        if (explorer.deferImmediateReturn(source, untested)) throw new AssertionError("new siblings did not get a fresh probe");
        dest.tried.remove(aside.id);
        if (explorer.deferImmediateReturn(source, sibling)) throw new AssertionError("new destination work remained deferred");
        dest.tried.add(aside.id);
        explorer.previousLocalCandidate = true;
        explorer.recordVisit(new TransitionSample("variant3", "variant3", "list", sibling.id, "other", "other", "list"), sibling, true);
        if (explorer.deferImmediateReturn(source, sibling)) throw new AssertionError("an observed mixed landing was deferred");
        explorer.navigationStep -= 12;
        if (explorer.deferImmediateReturn(source, untested)) throw new AssertionError("an untested mixed sibling lost its first probe");
    }

    private static String sampleFormXml(String title, int first, boolean save, String controlClass) {
        String node = "<node package=\"com.example.app\" enabled=\"true\" ";
        StringBuilder xml = new StringBuilder("<hierarchy>").append(node).append("bounds=\"[0,0][600,1000]\">")
                .append(node).append("text=\"").append(title).append("\" bounds=\"[0,10][600,60]\"/>");
        for (int col = 0; col < 2; col++) {
            int x = col * 200;
            xml.append(node).append("class=\"").append(controlClass).append("\" action-ids=\"4096,8192\" bounds=\"[")
                    .append(x).append(",100][").append(x + 180).append(",300]\">");
            for (int row = 0; row < 4; row++) {
                int y = 100 + row * 45;
                xml.append(node).append("clickable=\"true\" class=\"Button\" text=\"").append(first + row)
                        .append("\" bounds=\"[").append(x).append(",").append(y).append("][")
                        .append(x + 180).append(",").append(y + 45).append("]\"/>");
            }
            xml.append("</node>");
        }
        if (save) xml.append(node).append("clickable=\"true\" class=\"Button\" text=\"Save\" bounds=\"[0,800][600,900]\"/>");
        return xml.append("</node></hierarchy>").toString();
    }

    private static void verifyColumnSampling(Config config) throws Exception {
        String activity = config.packageName + "/.Form", range = "android.widget.SeekBar";
        NodeExplorer explorer = new NodeExplorer(config, new ShellInput() {
            @Override void tap(int x, int y) {}
        });
        for (int i = 0; i < 2 * MAX_VALUE_SAMPLES_PER_COLUMN; i++) {
            if (explorer.act(activity, false, sampleFormXml("Field", 10 * i, false, range)) != ActResult.EXECUTED
                    || explorer.previousAction.column == null || explorer.previousReplay != null || explorer.onboardingActivity != null)
                throw new AssertionError("ordinary range columns did not independently sample changing values");
        }
        if (explorer.columnSamples.size() != 2 || explorer.columnSamples.values().stream()
                .anyMatch(values -> values.size() != MAX_VALUE_SAMPLES_PER_COLUMN)) throw new AssertionError("incorrect column budget");
        String sourceId = explorer.previousScene;
        Action last = explorer.previousAction;
        SceneState old = explorer.scenes.get(sourceId);
        NodeExplorer resumed = new NodeExplorer(config, explorer.input);
        resumed.inheritRecoveryHistory(explorer);
        if (resumed.findPath(sourceId) != null
                || resumed.act(activity, false, sampleFormXml("Field", 100, true, range)) != ActResult.EXECUTED
                || !"Save".equals(resumed.previousAction.node.actionLabel()) || resumed.previousReplay != null)
            throw new AssertionError("a new value band or graph replay displaced the form exit");
        Action goal = resumed.previousAction;
        String goalScene = resumed.previousScene;
        SceneState destination = resumed.scenes.get(goalScene);
        destination.tried.remove(goal.id);
        resumed.semanticTried.get(destination.cycleId).remove(goal.id);
        resumed.transitions.put(sourceId, Collections.singletonMap(last.id, goalScene));
        RouteReplay earned = resumed.findPath(sourceId);
        if (earned == null || !earned.first.id.equals(last.id) || !earned.targetAction.equals(goal.id))
            throw new AssertionError("sampled range did not forward to a known reachable non-range goal");
        resumed.routedAtCompletedCount.clear(); // Physical variants must share the same column-to-goal budget.
        if (resumed.findPath(sourceId) != null) throw new AssertionError("sampled range replayed twice for the same goal");

        String singleRow = sampleFormXml("Field", 100, true, range)
                .replaceAll("<node [^>]*text=\"10[1-3]\"[^>]*/>", "");
        SceneSnapshot clipped = SceneSnapshot.parse(config, activity, singleRow, false, resumed.knownNumericColumns);
        int clippedRows = 0;
        for (Action action : clipped.actions) {
            if (!"100".equals(action.node.actionLabel())) continue;
            if (action.column == null || resumed.columnStatus(old, action) != CandidateStatus.BUDGET)
                throw new AssertionError("visible singleton row escaped its previously observed range budget");
            clippedRows++;
        }
        if (clippedRows != 2) throw new AssertionError("missing singleton controls");
        String footer = "<node package=\"com.example.app\" text=\"Section\" bounds=\"[0,600][600,650]\"/>";
        String inlineUnit = footer.replace("Section", "unit").replace("600][600,650", "150][600,170");
        String tail = singleRow.replace("</node></hierarchy>", footer + inlineUnit + "</node></hierarchy>");
        Set<String> known = new HashSet<>();
        String multi = sampleFormXml("Field", 100, true, range).replace("</node></hierarchy>", footer + inlineUnit + "</node></hierarchy>");
        SceneSnapshot.parse(config, activity, multi, false, known);
        SceneSnapshot same = SceneSnapshot.parse(config, activity, tail.replace("text=\"unit\"", "text=\"units\" selected=\"true\""), false, known);
        SceneSnapshot other = SceneSnapshot.parse(config, activity, tail.replace("Section", "Another section"), false, known);
        if (same.actions.stream().filter(action -> action.column != null).count() != 2 || other.actions.stream().anyMatch(action -> action.column != null))
            throw new AssertionError("form context lost the footer title or treated a selected unit as a new form");
        resumed.interruptNavigation();
        if (resumed.act(activity, false, sampleFormXml("Other field", 100, false, range)) != ActResult.EXECUTED
                || resumed.previousAction.column == null) throw new AssertionError("different form lost its column samples");
        for (String nonRange : Arrays.asList("android.widget.GridLayout", "android.widget.ListView")) {
            SceneSnapshot view = SceneSnapshot.parse(config, activity, sampleFormXml("Digits", 0, false, nonRange), false);
            if (view.actions.size() < 8 || view.actions.stream().anyMatch(action -> action.column != null))
                throw new AssertionError("ordinary digit buttons or scrolling results acquired a range budget");
        }
    }

    private static void verifyRouteProgress(Config config, String rootXml, String rowTag) throws Exception {
        String rootActivity = config.packageName + "/.Root", childActivity = config.packageName + "/.Child";
        StringBuilder xml = new StringBuilder("<hierarchy>");
        for (String label : Arrays.asList("Alpha", "Bravo", "Charlie", "Delta", "Echo", "Foxtrot")) {
            xml.append(rowTag).append("text=\"").append(label).append("\" bounds=\"[0,80][200,120]\"/>");
        }
        String childXml = xml.append("</hierarchy>").toString();
        SceneSnapshot root = SceneSnapshot.parse(config, rootActivity, rootXml, false);
        SceneSnapshot child = SceneSnapshot.parse(config, childActivity, childXml, false);
        if (child.actions.size() <= REPEATED_TRANSITION_LIMIT) throw new AssertionError("insufficient distinct child actions");
        for (String mode : Arrays.asList("completed", "interrupted", "failed")) {
            NodeExplorer explorer = new NodeExplorer(config, new ShellInput() {
                @Override void tap(int x, int y) throws Exception {
                    if ("failed".equals(mode) && y == 100) throw new IOException("test input failure");
                }
            });
            SceneState start = new SceneState(root), target = new SceneState(child);
            start.activity = rootActivity;
            target.activity = childActivity;
            explorer.scenes.put(root.id, start);
            explorer.scenes.put(child.id, target);
            Action open = root.actions.get(0);
            start.tried.add(open.id);
            explorer.transitions.computeIfAbsent(root.id, ignored -> new LinkedHashMap<>()).put(open.id, child.id);
            int count = "completed".equals(mode) ? child.actions.size() : 1;
            for (int i = 0; i < count; i++) {
                if (explorer.act(rootActivity, false, rootXml) != ActResult.EXECUTED || explorer.previousReplay == null)
                    throw new AssertionError("route to remaining child actions was lost at " + i);
                if (explorer.findPath(root.id) != null) throw new AssertionError("route reopened before a child action completed");
                ActResult childResult = explorer.act(childActivity, false, childXml);
                if (childResult != ("failed".equals(mode) ? ActResult.WAITING : ActResult.EXECUTED))
                    throw new AssertionError("unexpected child execution result: " + childResult);
                if ("interrupted".equals(mode)) explorer.interruptNavigation();
            }
            if (explorer.act(rootActivity, false, rootXml) != ActResult.EXHAUSTED)
                throw new AssertionError("route reopened after " + mode + " work");
            int expected = "completed".equals(mode) ? count : 0;
            if (target.completedLocalActions.size() != expected || !start.completedLocalActions.isEmpty())
                throw new AssertionError("incorrect local completion attribution: " + mode);
        }
    }

    private static void verifyGenerationFrontiers(Config config, String rootXml) throws Exception {
        String root = config.packageName + "/.Root", middle = config.packageName + "/.Middle", leaf = config.packageName + "/.Leaf";
        String middleXml = rootXml.replace("Item 12", "Forward");
        String childXml = rootXml.replace("Item 12", "1").replace("</node>", "<node text=\"2\" package=\"" + config.packageName
                + "\" class=\"Button\" clickable=\"true\" enabled=\"true\" checkable=\"false\" bounds=\"[1,22][20,40]\"/></node>");
        SceneSnapshot child = SceneSnapshot.parse(config, leaf, childXml, false);
        SceneSnapshot onlyTwo = SceneSnapshot.parse(config, leaf, rootXml.replace("Item 12", "2"), false);
        if (child.actions.size() != 2 || child.actions.stream().noneMatch(a -> a.id.equals(onlyTwo.actions.get(0).id)))
            throw new AssertionError("numeric controls lost their distinct stable identities");
        SceneSnapshot otherValues = SceneSnapshot.parse(config, leaf, childXml.replace("text=\"2\"", "text=\"3\""), false);
        if (child.id.equals(otherValues.id)) throw new AssertionError("same-layout pages overwrote a different set of controls");
        // Two verified first hops merge at one exhausted middle page before the frontier.
        NodeExplorer choices = new NodeExplorer(config, new ShellInput());
        SceneState twoEntries = new SceneState(child);
        SceneState through = new SceneState(new SceneSnapshot("through", 1, onlyTwo.actions));
        SceneState remaining = new SceneState(new SceneSnapshot("remaining", 1, onlyTwo.actions));
        choices.scenes.put("start", twoEntries);
        choices.scenes.put("through", through);
        choices.scenes.put("remaining", remaining);
        Map<String,String> alternatives = new LinkedHashMap<>();
        for (Action action : twoEntries.actions) {
            twoEntries.tried.add(action.id);
            alternatives.put(action.id, "through");
        }
        Action onward = through.actions.get(0);
        through.tried.add(onward.id);
        choices.transitions.put("start", alternatives);
        choices.transitions.put("through", Collections.singletonMap(onward.id, "remaining"));
        choices.transitions.put("remaining", Collections.singletonMap(onward.id, "through"));
        RouteReplay firstChoice = choices.findPath("start"), secondChoice = choices.findPath("start");
        if (firstChoice == null || secondChoice == null || firstChoice.first.id.equals(secondChoice.first.id)
                || !"remaining".equals(secondChoice.targetScene) || choices.findPath("start") != null)
            throw new AssertionError("a spent first hop hid a verified alternative or reopened an exhausted route");
        for (boolean recovery : new boolean[]{false, true}) {
            int[] tapY = {-1};
            ShellInput input = new ShellInput() {
                @Override void tap(int x, int y) { tapY[0] = y; }
                @Override void key(String key) { throw new AssertionError("unexpected DFS while testing a verified root"); }
            };
            NodeExplorer initial = new NodeExplorer(config, input);
            if (initial.act(root, false, rootXml) != ActResult.EXECUTED
                    || initial.act(middle, false, middleXml) != ActResult.EXECUTED
                    || initial.act(leaf, false, childXml) != ActResult.EXECUTED) throw new AssertionError("fixture failed to reach the leaf");
            long before = initial.confirmedProgressVersion();
            if (before == 0 || !initial.hasKnownFrontier()) throw new AssertionError("missing evidence for untried sibling");
            initial.interruptNavigation();
            NodeExplorer resumed = new NodeExplorer(config, input);
            if (recovery) resumed.inheritRecoveryHistory(initial);
            else resumed.inheritHistory(initial);
            if (resumed.confirmedProgressVersion() != before || !resumed.hasKnownFrontier()) throw new AssertionError("lost generation evidence");
            String shifted = rootXml.replace("[1,1][20,20]", "[1,40][20,60]");
            if (resumed.act(root, false, shifted) != ActResult.EXECUTED || tapY[0] != 50
                    || resumed.previousReplay == null || !resumed.previousReplay.targetScene.equals(child.id))
                throw new AssertionError("a verified path did not use the current bounds to reach an untried leaf");
            if (resumed.act(middle, false, middleXml) != ActResult.EXECUTED || resumed.previousReplay == null
                    || resumed.act(leaf, false, childXml) != ActResult.EXECUTED || resumed.previousReplay != null
                    || resumed.confirmedProgressVersion() != before) throw new AssertionError("known hops manufactured progress");
            if (resumed.act(root, false, shifted) != ActResult.EXHAUSTED || resumed.hasKnownFrontier()
                    || resumed.confirmedProgressVersion() <= before)
                throw new AssertionError("empty frontier was repeatedly reopened or leaf action went unconfirmed");
            SceneSnapshot rootSnapshot = SceneSnapshot.parse(config, root, shifted, false);
            resumed.parents.put(rootSnapshot.id, child.id);
            resumed.observedTaskRoots = Collections.singleton(edgeKey(root, rootSnapshot.semanticId));
            if (resumed.act(root, false, shifted) != ActResult.EXHAUSTED) throw new AssertionError("DFS backed out of a known root");
            NodeExplorer independent = new NodeExplorer(config, input);
            if (independent.hasKnownFrontier() || independent.confirmedProgressVersion() != 0
                    || independent.act(root, false, rootXml) != ActResult.EXECUTED || independent.previousReplay != null)
                throw new AssertionError("a separate run inherited a previous graph");
            independent.interruptNavigation();
            independent.act(leaf, false, childXml);
            if (!independent.transitions.isEmpty() || !independent.parents.isEmpty() || independent.confirmedProgressVersion() != 0)
                throw new AssertionError("an interrupted action acquired a landing or a reward");
        }
    }

    private static void verifyProtectedActions(Config config, String activity) throws Exception {
        String wrap = "<node package=\"" + config.packageName + "\" class=\"View\" clickable=\"true\" enabled=\"true\" bounds=\"%s\">"
            + "<node package=\"" + config.packageName + "\" text=\"%s\" enabled=\"true\" bounds=\"%s\"/></node>";
        String prefix = "<hierarchy><node package=\"" + config.packageName + "\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][500,600]\">";
        StringBuilder xml = new StringBuilder(prefix).append("<node package=\"" + config.packageName
                + "\" class=\"android.widget.TextView\" text=\"Langue de l’application\" bounds=\"[0,410][400,450]\"/>");
        String[] labels = {"Français", "Deutsch", "Continuer"};
        for (int i=0; i<labels.length; i++) {
            String bounds = "[0," + (i*100) + "][450," + (i*100+80) + "]";
            xml.append(String.format(wrap, bounds, labels[i], bounds));
        }
        SceneSnapshot language = SceneSnapshot.parse(config, activity, xml + "</node></hierarchy>", false);
        SceneState state = new SceneState(language);
        state.activity = activity;
        NodeExplorer explorer = new NodeExplorer(config, new ShellInput());
        Action preferred = explorer.nextUntried(state, language.id, language.semanticId, language.cycleId, activity);
        if (preferred == null || !"Français".equals(preferred.node.actionLabel())) throw new AssertionError("nested language picker failed to select its first visible option");
        explorer.markExecuted(state, state.cycleId, activity, preferred);
        Action confirm = explorer.nextUntried(state, language.id, language.semanticId, language.cycleId, activity);
        if (confirm == null || !"Continuer".equals(confirm.node.actionLabel())) throw new AssertionError("nested language picker lost its confirmation");
        explorer.markExecuted(state, state.cycleId, activity, confirm);
        if (explorer.frontierAction(language.id, state, null, true) != null) throw new AssertionError("nested alternate language became a frontier");
        String nested = prefix + String.format(wrap, "[0,0][450,80]", "Supprimer le compte", "[0,0][450,80]")
                + String.format(wrap, "[0,100][450,180]", "Delete Entry", "[0,100][450,180]")
                + String.format(wrap, "[0,200][450,280]", "Edit Entry", "[0,200][450,280]") + "</node></hierarchy>";
        SceneSnapshot safe = SceneSnapshot.parse(config, activity, nested, false);
        if (safe.destructiveNodes != 2 || safe.actions.size()!=1 || !"Edit Entry".equals(safe.actions.get(0).node.actionLabel()))
            throw new AssertionError("nested removal controls or the ordinary edit action were misclassified");
        String confirmXml = nested.replace("Delete Entry", "Cette action est irréversible.");
        int[] backs = {0};
        SpecialHandler handler = new SpecialHandler(config, new ShellInput() {
            @Override void key(String value) { if (!"KEYCODE_BACK".equals(value)) throw new AssertionError(value); backs[0]++; }
            @Override void tap(int x, int y) { throw new AssertionError("acted on an irreversible confirmation"); }
        });
        if (!"skip".equals(handler.handle(activity, confirmXml)) || !"skip".equals(handler.handle(activity, confirmXml))
                || !("stop:" + ExplorationRecovery.STALLED).equals(handler.handle(activity, confirmXml)) || backs[0] != 2)
            throw new AssertionError("irreversible confirmation was executed or retried indefinitely");
        handler.handle(activity, nested);
        if (!"skip".equals(handler.handle(config.packageName + "/.AccountDeletion", "<hierarchy/>")) || backs[0] != 3)
            throw new AssertionError("empty hierarchy on an account-removal screen enabled fallback");
        handler.handle(activity, nested);
        if (!"skip".equals(handler.handle(activity, confirmXml.replace("Supprimer le compte", "Confirm"))) || backs[0] != 4)
            throw new AssertionError("final confirmation lost its warning after the account title disappeared");
    }

    static void selfTest() throws Exception {
        verifyForwardOnlyGuide();
        Config config = new Config();
        config.packageName = "com.example.app";
        String first = "<hierarchy><node index=\"0\" package=\"com.example.app\" class=\"Root\" clickable=\"false\" enabled=\"true\" checkable=\"false\" bounds=\"[0,0][100,100]\"><node index=\"0\" text=\"Item 12\" package=\"com.example.app\" class=\"Button\" clickable=\"true\" enabled=\"true\" checkable=\"false\" bounds=\"[1,1][20,20]\"/></node></hierarchy>";
        String second = first.replace("index=\"0\"", "index=\"9\"").replace("Item 12", "Item 99").replace("[1,1][20,20]", "[2,2][21,21]");
        String onlyLong = first.replace("clickable=\"true\"", "clickable=\"false\" action-ids=\"32\" visible-bounds=\"[2,2][10,12]\"");
        SceneSnapshot declared = SceneSnapshot.parse(config, "com.example.app/.Main", onlyLong, false);
        if (declared.actions.size() != 1 || !"long".equals(declared.actions.get(0).type)
                || declared.actions.get(0).node.centerX() != 6 || declared.actions.get(0).node.centerY() != 7)
            throw new AssertionError("declared long press lost its clipped bounds");
        NodeExplorer missing = new NodeExplorer(config, new ShellInput());
        String foreign = first.replace(config.packageName, "other.app");
        if (missing.act("com.example.app/.Main", false, foreign) != ActResult.WAITING) throw new AssertionError("foreign window became a scene");
        missing.missingTargetSince -= 9000L;
        missing.missingTargetCaptures = 3;
        if (missing.act("com.example.app/.Main", false, foreign) != ActResult.TARGET_WINDOW_UNAVAILABLE || !missing.scenes.isEmpty())
            throw new AssertionError("missing target did not end independently of graph exhaustion");
        ByteArrayOutputStream windowEvents = new ByteArrayOutputStream();
        PrintStream previousOutput = System.out;
        try (PrintStream capture = new PrintStream(windowEvents, true, "UTF-8")) {
            System.setOut(capture);
            String activity = "com.example.app/.Main";
            NodeExplorer recovered = new NodeExplorer(config, new ShellInput());
            if (recovered.act(activity, false, foreign) != ActResult.WAITING) throw new AssertionError("expected first missing capture");
            recovered.missingTargetSince -= 1000L;
            String noActions = first.replace("clickable=\"true\"", "clickable=\"false\"");
            long hold = System.currentTimeMillis() + 8000L;
            recovered.act(activity, false, noActions, hold);
            recovered.act(activity, false, noActions, hold);
        } finally {
            System.setOut(previousOutput);
        }
        String recoveryLog = windowEvents.toString("UTF-8");
        Matcher recovery = Pattern.compile("\\\"state\\\":\\\"target_window_recovered\\\".*?\\\"elapsedMillis\\\":(\\d+)").matcher(recoveryLog);
        if (!recovery.find() || Long.parseLong(recovery.group(1)) < 1000L || recovery.find())
            throw new AssertionError("target recovery must emit exactly once with elapsed time: " + recoveryLog);
        SceneSnapshot a = SceneSnapshot.parse(config, "com.example.app/.Main", first, false);
        SceneSnapshot b = SceneSnapshot.parse(config, "com.example.app/.Main", second, false);
        if (!a.id.equals(b.id)) throw new AssertionError("volatile text or bounds changed the stable scene id");
        if (a.actions.size() != 1 || !a.actions.get(0).id.startsWith("tap|")) throw new AssertionError("unexpected deterministic actions");
        String row = "<node package=\"com.example.app\" class=\"android.widget.TextView\" resource-id=\"example:id/row\" clickable=\"true\" enabled=\"true\" ";
        String list = "<hierarchy><node package=\"com.example.app\" enabled=\"true\" bounds=\"[0,0][400,900]\">"
                + row + "text=\"Food\" bounds=\"[0,80][200,120]\"/>"
                + row + "text=\"Exercise\" bounds=\"[0,160][200,200]\"/></node></hierarchy>";
        String activity = "com.example.app/.List";
        verifyProtectedActions(config, activity);
        SceneSnapshot rows = SceneSnapshot.parse(config, activity, list, false);
        if (rows.actions.size() != 2 || rows.actions.get(0).id.equals(rows.actions.get(1).id))
            throw new AssertionError("different rows sharing a resource ID must remain reachable");
        verifyObservedReturns(config, a, rows);
        verifyReturnVariants(config, a, rows);
        verifyRepeatedEntries(config, first, row);
        verifyColumnSampling(config);
        verifyRouteProgress(config, first, row);
        SceneSnapshot single = SceneSnapshot.parse(config, activity, list.replace(row + "text=\"Exercise\" bounds=\"[0,160][200,200]\"/>", ""), false);
        boolean sameFood = false;
        for (Action action : rows.actions) {
            if ("Food".equals(action.node.actionLabel())) sameFood = action.id.equals(single.actions.get(0).id);
        }
        if (!sameFood) throw new AssertionError("row identity changed when a sibling left the viewport");
        SceneSnapshot moved = SceneSnapshot.parse(config, activity, list.replace("[0,80][200,120]", "[0,320][200,360]"), false);
        if (!rows.id.equals(moved.id)) throw new AssertionError("fixture must reuse a scene");
        final int[] lastTap = {-1};
        NodeExplorer relayout = new NodeExplorer(config, new ShellInput() {
            @Override void tap(int x, int y) { lastTap[0] = y; }
        });
        SceneState cached = new SceneState(rows);
        for (Action action : rows.actions) if ("Exercise".equals(action.node.actionLabel())) cached.tried.add(action.id);
        relayout.scenes.put(rows.id, cached);
        if (relayout.act(activity, false, list.replace("[0,80][200,120]", "[0,320][200,360]")) != ActResult.EXECUTED || lastTap[0] != 340)
            throw new AssertionError("cached scene clicked a stale or completed row: " + lastTap[0]);
        String scroller = "<hierarchy><node package=\"com.example.app\" class=\"android.widget.ScrollView\" enabled=\"true\" bounds=\"[0,0][400,800]\" action-ids=\"%s\"/></hierarchy>";
        SceneSnapshot backward = SceneSnapshot.parse(config, activity, String.format(scroller, "8192,16908344"), false);
        SceneSnapshot bidirectional = SceneSnapshot.parse(config, activity, String.format(scroller, "4096,8192"), false);
        if (backward.actions.size() != 1 || !"scroll_backward".equals(backward.actions.get(0).type) || bidirectional.actions.size() != 2)
            throw new AssertionError("declared vertical scroll directions were lost");
        int[] endpoints = {0, 0};
        new NodeExplorer(config, new ShellInput() {
            @Override void swipe(int x1,int y1,int x2,int y2) { endpoints[0] = y1; endpoints[1] = y2; }
        }).execute(backward.actions.get(0), activity, backward.id, "<hierarchy screen-width=\"400\" screen-height=\"800\"/>");
        if (endpoints[0] <= 1 || endpoints[1] >= 799 || endpoints[0] >= endpoints[1])
            throw new AssertionError("backward scroll escaped its safe span or reversed direction");
        String rootless = "<hierarchy><window window-id=\"3\" window-has-root=\"false\"/></hierarchy>";
        SceneSnapshot empty = SceneSnapshot.parse(config, activity, rootless, false);
        if (!empty.windows.contains("\"id\":\"3\"") || new NodeExplorer(config,new ShellInput()).act(activity,false,rootless) != ActResult.WAITING)
            throw new AssertionError("rootless window did not reach missing-window recovery");
        NodeExplorer explorer = new NodeExplorer(config, new ShellInput());
        SceneState source = new SceneState(a);
        source.tried.add(a.actions.get(0).id);
        explorer.scenes.put(a.id, source);
        explorer.scenes.put("target", new SceneState(new SceneSnapshot("target", 1, a.actions)));
        Map<String, String> edges = new LinkedHashMap<>();
        edges.put(a.actions.get(0).id, "target");
        explorer.transitions.put(a.id, edges);
        RouteReplay route = explorer.findPath(a.id);
        if (route == null || !route.first.id.equals(a.actions.get(0).id)) throw new AssertionError("known graph path was not selected");
        NodeExplorer cycles = new NodeExplorer(config, new ShellInput());
        for (int i = 0; i < 3; i++) {
            cycles.recentTransitions.add(new TransitionSample("physical-a-" + i, "semantic-a", "to-b", "physical-b-" + i, "semantic-b"));
            cycles.recentTransitions.add(new TransitionSample("physical-b-" + i, "semantic-b", "to-a", "physical-a-" + i, "semantic-a"));
        }
        if (cycles.repeatedCyclePeriod() != 2) throw new AssertionError("semantic two-state cycle was not detected across physical fingerprint churn");
        NodeExplorer activityCycles = new NodeExplorer(config, new ShellInput());
        for (int i = 0; i < 3; i++) {
            activityCycles.recentTransitions.add(new TransitionSample("main-" + i, "main-semantic-" + i, "pkg/.Main", "open-search", "search", "search-semantic", "pkg/.Search"));
            activityCycles.recentTransitions.add(new TransitionSample("search", "search-semantic", "pkg/.Search", "close-search", "main-" + i, "main-semantic-" + i, "pkg/.Main"));
        }
        if (activityCycles.repeatedCyclePeriod() != 2) throw new AssertionError("cross-activity cycle was hidden by content churn");
        activityCycles.blockRepeatedCycle(2, "pkg/.Main");
        if (!activityCycles.blockedEdges.isEmpty()) throw new AssertionError("a coarse activity loop blocked distinct semantic visits");
        cycles.blockRepeatedCycle(2, "pkg/.Main");
        if (!cycles.isBlocked("physical-a-3", "semantic-a", "to-b")) throw new AssertionError("a repeated exact edge was left open");
        verifyGenerationFrontiers(config, first);
        for (int expectedPeriod = 1; expectedPeriod <= 4; expectedPeriod++) {
            NodeExplorer longCycles = new NodeExplorer(config, new ShellInput());
            for (int repeat = 0; repeat < CYCLE_REPETITIONS; repeat++) {
                for (int position = 0; position < expectedPeriod; position++) longCycles.recentTransitions.add(new TransitionSample("physical-" + repeat + "-" + position, "semantic-" + position, "tap|item-" + position, "physical-" + repeat + "-" + ((position + 1) % expectedPeriod), "semantic-" + ((position + 1) % expectedPeriod)));
            }
            if (longCycles.repeatedCyclePeriod() != expectedPeriod) throw new AssertionError("cycle period " + expectedPeriod + " was not detected");
        }
        EdgeStats nondeterministic = new EdgeStats();
        nondeterministic.observe("destination-b"); nondeterministic.observe("destination-a"); nondeterministic.observe("destination-b");
        if (!"destination-b".equals(nondeterministic.preferred())) throw new AssertionError("multi-destination edge did not retain observations");
        Node financial = Node.parse("<node package=\"com.example.app\" class=\"Button\" text=\"Start trial\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][100,100]\"/>");
        if (financial == null || !financial.eligible(Collections.<String>emptyList())) throw new AssertionError("financial entry should remain explorable");
        String consent = "<node package=\"com.example.app\" class=\"Button\" text=\"Continue\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][100,100]\"/>";
        if (SpecialHandler.consentControls(consent, "com.example.app", Collections.<String>emptyList()).accept == null)
            throw new AssertionError("consent action was not recognized");
        String inputXML = "<hierarchy><node package=\"com.example.app\" class=\"android.widget.EditText\" resource-id=\"com.example.app:id/search\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" password=\"false\" bounds=\"[0,0][500,100]\"/></hierarchy>";
        SceneSnapshot inputScene = SceneSnapshot.parse(config, "com.example.app/.Search", inputXML, false);
        if (inputScene.actions.size() != DEFAULT_INPUT_CASES_PER_FIELD || !"input".equals(inputScene.actions.get(0).type) || !"ascii_short".equals(inputScene.actions.get(0).inputKind)) throw new AssertionError("editable field did not create the breadth-first input probe");
        SceneSnapshot shiftedInputScene = SceneSnapshot.parse(config, "com.example.app/.Search", inputXML.replace("[0,0][500,100]", "[0,300][500,400]"), false);
        if (!inputScene.actions.get(0).id.equals(shiftedInputScene.actions.get(0).id)) throw new AssertionError("viewport movement changed anchored input identity");
        String autoCompleteXML = inputXML.replace("android.widget.EditText", "android.widget.AutoCompleteTextView");
        SceneSnapshot autoCompleteScene = SceneSnapshot.parse(config, "com.example.app/.Search", autoCompleteXML, false);
        if (autoCompleteScene.actions.size() != DEFAULT_INPUT_CASES_PER_FIELD || !"input".equals(autoCompleteScene.actions.get(0).type)) throw new AssertionError("auto-complete field was not treated as editable");
        List<String[]> generated = inputProbes(42, "search-field", MAX_INPUT_CASES_PER_FIELD, DEFAULT_INPUT_MAX_LENGTH);
        List<String[]> repeated = inputProbes(42, "search-field", MAX_INPUT_CASES_PER_FIELD, DEFAULT_INPUT_MAX_LENGTH);
        List<String[]> changed = inputProbes(43, "search-field", MAX_INPUT_CASES_PER_FIELD, DEFAULT_INPUT_MAX_LENGTH);
        boolean seedChanged = false;
        Map<String,Integer> inputLengths = new HashMap<>();
        for (int i = 0; i < generated.size(); i++) {
            if (!generated.get(i)[1].equals(repeated.get(i)[1])) throw new AssertionError("same input seed was not reproducible");
            if (!generated.get(i)[1].equals(changed.get(i)[1])) seedChanged = true;
            inputLengths.put(generated.get(i)[0], generated.get(i)[1].codePointCount(0, generated.get(i)[1].length()));
        }
        if (!seedChanged || inputLengths.get("empty") != 0 || inputLengths.get("ascii_min") != 1 || inputLengths.get("ascii_boundary_minus_1") != 31 || inputLengths.get("ascii_boundary") != 32 || inputLengths.get("ascii_boundary_plus_1") != 33 || inputLengths.get("ascii_max") != 64) throw new AssertionError("generated input equivalence classes were incomplete");
        String passwordXML = inputXML.replace("search", "password").replace("password=\"false\"", "password=\"true\"");
        if (!SceneSnapshot.parse(config, "com.example.app/.Login", passwordXML, false).actions.isEmpty()) throw new AssertionError("password field was not filtered");
        String invalidXML = "<hierarchy><node package=\"com.example.app\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][500,500]\"><node package=\"com.example.app\" class=\"Button\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][0,0]\"/></node></hierarchy>";
        if (!SceneSnapshot.parse(config, "com.example.app/.Main", invalidXML, false).actions.isEmpty()) throw new AssertionError("zero-area node became an action");
        String onboardingXML = "<hierarchy><node package=\"com.example.app\" class=\"android.view.View\" scrollable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][500,1000]\">" +
                "<node package=\"com.example.app\" class=\"android.widget.TextView\" text=\"Page One\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[100,100][400,200]\"/>" +
                "<node package=\"com.example.app\" class=\"android.view.View\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[20,800][480,950]\">" +
                "<node package=\"com.example.app\" class=\"android.widget.TextView\" text=\"Continue\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[180,840][320,910]\"/></node></node></hierarchy>";
        SceneSnapshot onboardingContinue = SceneSnapshot.parse(config, "com.example.app/.Onboarding", onboardingXML, false);
        SceneSnapshot onboardingStarted = SceneSnapshot.parse(config, "com.example.app/.Onboarding", onboardingXML.replace("Continue", "Get Started"), false);
        String paywallXML = onboardingXML.replace("Page One", "Skip • First month US$0.99");
        int[] tapCount = {0};
        SpecialHandler paywall = new SpecialHandler(config, new ShellInput() {
            @Override void tap(int x, int y) { tapCount[0]++; }
            @Override void swipe(int x1, int y1, int x2, int y2) { throw new AssertionError("unexpected special swipe"); }
        });
        if (paywall.handle("com.example.app/.Main", paywallXML) != null || !paywall.paywallContext || !paywall.suppressRandom) {
            throw new AssertionError("a price with a billing period lost priority over Skip and Continue");
        }
        SceneSnapshot subscription = SceneSnapshot.parse(config, "com.example.app/.Main", paywallXML, paywall.paywallContext);
        if (hasOnboardingAdvance(subscription.actions) || subscription.actions.stream().anyMatch(action -> "swipe_left".equals(action.type))
                || subscription.actions.stream().noneMatch(action -> "tap".equals(action.type) && action.node.isOnboardingAdvance())) {
            throw new AssertionError("the paywall must keep ordinary taps without onboarding priority or horizontal fallback");
        }
        SceneSnapshot ordinary = SceneSnapshot.parse(config, "com.example.app/.Main", onboardingXML, false);
        if (hasOnboardingAdvance(ordinary.actions)) throw new AssertionError("Continue alone classified an ordinary page as onboarding");
        String dualActionXML = onboardingXML.replace("text=\"Page One\"", "clickable=\"true\" text=\"Skip\"");
        String premiumGuide = dualActionXML.replace("text=\"Skip\"", "text=\"Skip\" content-desc=\"Welcome to Premium features\"");
        if (!"skip".equals(paywall.handle("com.example.app/.Main", premiumGuide)) || tapCount[0] != 1 || paywall.paywallContext) {
            throw new AssertionError("a real Skip and Continue guide did not advance after leaving a subscription");
        }
        if (!"skip".equals(paywall.handle("com.example.app/com.google.android.gms.ads.AdActivity", dualActionXML))
                || tapCount[0] != 2 || !paywall.adActive || paywall.paywallContext) {
            throw new AssertionError("known ad with Skip and Continue did not execute the ad policy");
        }
        Action continueAction = null, leftSwipe = null;
        for (Action action : onboardingContinue.actions) {
            if (action.isOnboardingAdvance()) continueAction = action;
            if ("swipe_left".equals(action.type)) leftSwipe = action;
        }
        if (continueAction == null || leftSwipe == null || onboardingContinue.cycleId.equals(onboardingStarted.cycleId)) throw new AssertionError("onboarding actions did not retain descendant labels or horizontal fallback");
        NodeExplorer onboardingExplorer = new NodeExplorer(config, new ShellInput());
        SceneState onboardingState = new SceneState(onboardingContinue);
        if (onboardingExplorer.nextUntried(onboardingState, onboardingContinue.id, onboardingContinue.semanticId, onboardingContinue.cycleId, "com.example.app/.Onboarding") != continueAction) throw new AssertionError("onboarding advance action was not prioritized");
        String[] onboardingTitles = {"Page One", "Page Two", "Page Three", "Page Four", "Page Five"};
        SceneSnapshot[] onboardingPages = new SceneSnapshot[onboardingTitles.length];
        NodeExplorer multiPageOnboarding = new NodeExplorer(config, new ShellInput());
        String sharedCycle = null;
        for (int index = 0; index < onboardingTitles.length; index++) {
            onboardingPages[index] = SceneSnapshot.parse(config, "com.example.app/.Onboarding",
                    onboardingXML.replace("Page One", onboardingTitles[index]), false);
            if (sharedCycle == null) sharedCycle = onboardingPages[index].cycleId;
            if (!sharedCycle.equals(onboardingPages[index].cycleId)) throw new AssertionError("same-action onboarding pages did not reproduce a shared cycle identity");
            SceneState pageState = new SceneState(onboardingPages[index]);
            Action pageAdvance = multiPageOnboarding.nextUntried(pageState, onboardingPages[index].id,
                    onboardingPages[index].semanticId, onboardingPages[index].cycleId, "com.example.app/.Onboarding");
            if (pageAdvance == null || !pageAdvance.isOnboardingAdvance()) throw new AssertionError("same-label onboarding page was suppressed at index " + index);
            multiPageOnboarding.markExecuted(pageState, onboardingPages[index].cycleId, "com.example.app/.Onboarding", pageAdvance);
        }
        SceneState repeatedOnboardingPage = new SceneState(onboardingPages[2]);
        Action repeatedPageAction = multiPageOnboarding.nextUntried(repeatedOnboardingPage, onboardingPages[2].id,
                onboardingPages[2].semanticId, onboardingPages[2].cycleId, "com.example.app/.Onboarding");
        if (repeatedPageAction != null && repeatedPageAction.isOnboardingAdvance()) throw new AssertionError("same semantic onboarding page was clicked twice");
        NodeExplorer inheritedOnboarding = new NodeExplorer(config, new ShellInput());
        inheritedOnboarding.inheritHistory(multiPageOnboarding);
        SceneState inheritedPage = new SceneState(onboardingPages[2]);
        Action inheritedAction = inheritedOnboarding.nextUntried(inheritedPage, onboardingPages[2].id,
                onboardingPages[2].semanticId, onboardingPages[2].cycleId, "com.example.app/.Onboarding");
        if (inheritedAction != null && inheritedAction.isOnboardingAdvance()) throw new AssertionError("normal generation forgot completed onboarding page");
        NodeExplorer recoveredOnboarding = new NodeExplorer(config, new ShellInput());
        String guideActivity = "com.example.app/.Onboarding";
        SceneState finishedGuide = new SceneState(new SceneSnapshot("finished-guide", onboardingPages[0].semanticId,
                onboardingPages[0].cycleId, 1, Collections.singletonList(continueAction)));
        finishedGuide.activity = guideActivity;
        finishedGuide.tried.add(continueAction.id);
        multiPageOnboarding.scenes.put("finished-guide", finishedGuide);
        recoveredOnboarding.inheritRecoveryHistory(multiPageOnboarding);
        ExplorationRecovery completedRun = new ExplorationRecovery();
        completedRun.observeProgress(1);
        if (!"graph_exhausted".equals(completedRun.rootExhaustionState(true, recoveredOnboarding.hasKnownFrontier())))
            throw new AssertionError("a completed guide manufactured an unreachable graph frontier after relaunch");
        SceneState recoveredPage = new SceneState(onboardingPages[0]);
        Action recoveredAdvance = recoveredOnboarding.nextUntried(recoveredPage, onboardingPages[0].id,
                onboardingPages[0].semanticId, onboardingPages[0].cycleId, "com.example.app/.Onboarding");
        if (recoveredAdvance == null || !recoveredAdvance.isOnboardingAdvance()) throw new AssertionError("recovery generation did not release onboarding page budget");
        recoveredOnboarding.markExecuted(recoveredPage, onboardingPages[0].cycleId, guideActivity, recoveredAdvance);
        Action duplicate = recoveredOnboarding.nextUntried(recoveredPage, onboardingPages[0].id,
                onboardingPages[0].semanticId, onboardingPages[0].cycleId, guideActivity);
        if (duplicate != null && duplicate.isOnboardingAdvance()) throw new AssertionError("a live guide replayed twice after one launch");
        if (!hasOnboardingAdvance(onboardingState.actions)) throw new AssertionError("onboarding exhaustion guard lost scene classification");
        NodeExplorer exhaustedOnboarding = new NodeExplorer(config, new ShellInput());
        SceneState exhaustedPage = new SceneState(onboardingPages[0]);
        for (Action action : exhaustedPage.actions) {
            exhaustedPage.tried.add(action.id);
            if (action.isScrollGesture()) exhaustedPage.attempts.put(action.id, MAX_STABLE_SCROLL_ATTEMPTS);
        }
        exhaustedOnboarding.scenes.put(onboardingPages[0].id, exhaustedPage);
        if (exhaustedOnboarding.act("com.example.app/.Onboarding", false, onboardingXML) != ActResult.EXHAUSTED ||
                !exhaustedOnboarding.isOnboardingExhaustion()) throw new AssertionError("onboarding exhaustion did not request a preserve-in-place stop");
        String onboardingTransitionXML = "<hierarchy><node package=\"com.example.app\" class=\"android.widget.FrameLayout\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][500,1000]\"/></hierarchy>";
        NodeExplorer emptyPaywall = new NodeExplorer(config, new ShellInput());
        emptyPaywall.onboardingActivity = "com.example.app/.Main";
        emptyPaywall.parents.put(SceneSnapshot.parse(config, "com.example.app/.Main", onboardingTransitionXML, true).id, "previous");
        if (emptyPaywall.act("com.example.app/.Main", true, onboardingTransitionXML) != ActResult.EXHAUSTED
                || emptyPaywall.isOnboardingExhaustion() || emptyPaywall.onboardingActivity != null) {
            throw new AssertionError("paywall inherited onboarding transition waits or used an unverified parent backtrack");
        }
        String verifiedParentXML = "<hierarchy><node package=\"com.example.app\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][500,1000]\"><node package=\"com.example.app\" class=\"Button\" text=\"Open\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][500,100]\"/></node></hierarchy>";
        String verifiedChildXML = verifiedParentXML.replace("Open", "Details");
        SceneSnapshot verifiedParent = SceneSnapshot.parse(config, "com.example.app/.Main", verifiedParentXML, false);
        SceneSnapshot verifiedChild = SceneSnapshot.parse(config, "com.example.app/.Main", verifiedChildXML, true);
        final boolean[] backPressed = {false};
        NodeExplorer verifiedPaywall = new NodeExplorer(config, new ShellInput() {
            @Override void key(String code) { if ("KEYCODE_BACK".equals(code)) backPressed[0] = true; }
        });
        SceneState verifiedParentState = new SceneState(verifiedParent);
        verifiedParentState.activity = "com.example.app/.Main";
        verifiedPaywall.scenes.put(verifiedParent.id, verifiedParentState);
        SceneState verifiedChildState = new SceneState(verifiedChild);
        verifiedChildState.activity = "com.example.app/.Main";
        verifiedChildState.paywall = true;
        verifiedChildState.tried.add(verifiedChild.actions.get(0).id);
        verifiedPaywall.scenes.put(verifiedChild.id, verifiedChildState);
        verifiedPaywall.parents.put(verifiedChild.id, verifiedParent.id);
        if (verifiedPaywall.act("com.example.app/.Main", true, verifiedChildXML) != ActResult.EXECUTED
                || !backPressed[0] || verifiedPaywall.previousAction == null
                || !"back".equals(verifiedPaywall.previousAction.type)) {
            throw new AssertionError("a paywall with an observed parent did not retain its safe backtrack");
        }
        NodeExplorer onboardingTransition = new NodeExplorer(config, new ShellInput());
        onboardingTransition.onboardingActivity = "com.example.app/.Onboarding";
        if (onboardingTransition.act("com.example.app/.Onboarding", false, onboardingTransitionXML) != ActResult.WAITING)
            throw new AssertionError("onboarding transition frame did not wait");
        onboardingTransition.onboardingTransitionStartedAt = System.currentTimeMillis() - MAX_ONBOARDING_TRANSITION_WAIT_MILLIS - 1L;
        if (onboardingTransition.act("com.example.app/.Onboarding", false, onboardingTransitionXML) != ActResult.EXHAUSTED ||
                !onboardingTransition.isOnboardingExhaustion() ||
                !"transition_timeout".equals(onboardingTransition.onboardingExhaustionReason())) {
            throw new AssertionError("onboarding transition timeout did not stop in place");
        }
        String unsafeOnboardingXML = onboardingXML.replace("Continue", "Download now");
        for (Action action : SceneSnapshot.parse(config, "com.example.app/.Onboarding", unsafeOnboardingXML, false).actions) {
            if ("tap".equals(action.type)) throw new AssertionError("descendant action label bypassed the safety policy");
        }
        String surfaceXML = "<hierarchy><node package=\"com.example.app\" class=\"android.widget.FrameLayout\" enabled=\"true\" bounds=\"[0,0][500,500]\"><node package=\"com.example.app\" class=\"android.view.SurfaceView\" clickable=\"false\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][500,500]\"/></node></hierarchy>";
        SceneSnapshot surfaceScene = SceneSnapshot.parse(config, "com.example.app/.Unity", surfaceXML, false);
        if (!surfaceScene.renderSurface || !surfaceScene.actions.isEmpty()) throw new AssertionError("render-only SurfaceView scene was not recognized");
        if (new NodeExplorer(config, new ShellInput()).act("com.example.app/.Unity", false, surfaceXML) != ActResult.ERROR) throw new AssertionError("render-only SurfaceView scene did not request coordinate fallback");
        String opaqueUnityXML = "<hierarchy><node package=\"com.example.app\" class=\"android.widget.FrameLayout\" enabled=\"true\" bounds=\"[0,0][500,500]\"><node package=\"com.example.app\" class=\"android.view.View\" clickable=\"false\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][500,500]\"/></node></hierarchy>";
        if (new NodeExplorer(config, new ShellInput()).act("com.example.app/com.unity3d.player.UnityPlayerActivity", false, opaqueUnityXML) != ActResult.ERROR) throw new AssertionError("opaque Unity scene did not request coordinate fallback");
        if (new NodeExplorer(config, new ShellInput()).act("com.example.app/.StaticActivity", false, opaqueUnityXML) != ActResult.EXHAUSTED) throw new AssertionError("ordinary static scene incorrectly requested coordinate fallback");
        String unityMenuXML = "<hierarchy><node package=\"com.example.app\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][500,500]\">" +
                "<node package=\"com.example.app\" class=\"Button\" text=\"Play\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][100,100]\"/></node></hierarchy>";
        SceneSnapshot unityMenu = SceneSnapshot.parse(config, "com.example.app/com.unity3d.player.UnityPlayerActivity", unityMenuXML, false);
        NodeExplorer unityCycle = new NodeExplorer(config, new ShellInput());
        SceneState unityState = new SceneState(unityMenu);
        unityCycle.scenes.put(unityMenu.id, unityState);
        unityState.tried.add(unityMenu.actions.get(0).id);
        unityCycle.blockedSemanticEdges.add(edgeKey(unityMenu.semanticId, unityMenu.actions.get(0).id));
        unityCycle.lastExhaustedSemanticId = unityMenu.semanticId;
        if (unityCycle.recoverContinuousRenderExhaustion() != UnityExhaustionRecovery.RELEASE)
            throw new AssertionError("first unity exhaustion did not receive one replay");
        if (!unityState.tried.isEmpty() || unityCycle.blockedSemanticEdges.contains(edgeKey(unityMenu.semanticId, unityMenu.actions.get(0).id)))
            throw new AssertionError("unity replay did not reopen overlay actions");
        unityState.tried.add(unityMenu.actions.get(0).id);
        unityCycle.lastExhaustedSemanticId = unityMenu.semanticId;
        if (unityCycle.recoverContinuousRenderExhaustion() != UnityExhaustionRecovery.BACK)
            throw new AssertionError("second unity exhaustion did not request active Back recovery");
        NodeExplorer inheritedUnityCycle = new NodeExplorer(config, new ShellInput());
        inheritedUnityCycle.inheritHistory(unityCycle);
        inheritedUnityCycle.lastExhaustedSemanticId = unityMenu.semanticId;
        if (inheritedUnityCycle.recoverContinuousRenderExhaustion() != UnityExhaustionRecovery.FALLTHROUGH)
            throw new AssertionError("unity recovery budget did not survive generation replacement");
        if (new NodeExplorer(config, new ShellInput()).act("com.example.app/.Broken", false, null) != ActResult.OBSERVATION_ERROR) throw new AssertionError("invalid hierarchy incorrectly authorized coordinate fallback");
        String surfaceButtonXML = surfaceXML.replace("</node></hierarchy>", "<node package=\"com.example.app\" class=\"android.widget.Button\" text=\"Pause\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[10,10][100,80]\"/></node></hierarchy>");
        if (SceneSnapshot.parse(config, "com.example.app/.Unity", surfaceButtonXML, false).actions.size() != 1) throw new AssertionError("actionable overlay on a SurfaceView was discarded");
        String viewportA = "<hierarchy><node package=\"com.example.app\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][500,500]\"><node package=\"com.example.app\" class=\"TextView\" text=\"Alpha item\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,100][500,200]\"/></node></hierarchy>";
        String viewportB = viewportA.replace("Alpha item", "Beta item");
        if (SceneSnapshot.parse(config, "com.example.app/.Main", viewportA, false).viewportId.equals(SceneSnapshot.parse(config, "com.example.app/.Main", viewportB, false).viewportId)) throw new AssertionError("viewport content change was not detected");
        NodeExplorer fairness = new NodeExplorer(config, new ShellInput());
        List<Action> fairActions = Arrays.asList(new Action("tap", a.actions.get(0).node), new Action("scroll", a.actions.get(0).node));
        SceneState fairState = new SceneState(new SceneSnapshot("fair", "fair-semantic", "fair-cycle", 1, fairActions));
        fairState.nonScrollSelections = MAX_NON_SCROLL_BEFORE_SCROLL;
        Action fair = fairness.nextUntried(fairState, "fair", "fair-semantic", "fair-cycle", "com.example.app/.Main");
        if (fair == null || !"scroll".equals(fair.type)) throw new AssertionError("scroll fairness quota was not enforced");
        SceneState stableScroll = new SceneState(new SceneSnapshot("stable", "stable-semantic", "stable-cycle", 1, Collections.singletonList(new Action("scroll", a.actions.get(0).node))));
        for (int i = 0; i < MAX_STABLE_SCROLL_ATTEMPTS; i++) {
            Action selected = fairness.nextUntried(stableScroll, "stable", "stable-semantic", "stable-cycle", "com.example.app/.Main");
            if (selected == null) throw new AssertionError("stable scroll stopped before its bounded retry budget");
            fairness.markExecuted(stableScroll, "stable-cycle", "com.example.app/.Main", selected);
        }
        if (fairness.nextUntried(stableScroll, "stable", "stable-semantic", "stable-cycle", "com.example.app/.Main") != null) throw new AssertionError("stable scroll exceeded its bounded retry budget");
        NodeExplorer firstCycle = new NodeExplorer(config, new ShellInput());
        SceneState dynamicFirst = new SceneState(new SceneSnapshot("physical-a", "semantic-a", "shared-cycle", 1, Collections.singletonList(a.actions.get(0))));
        firstCycle.markExecuted(dynamicFirst, "shared-cycle", "com.example.app/.Main", a.actions.get(0));
        NodeExplorer restartedCycle = new NodeExplorer(config, new ShellInput());
        restartedCycle.inheritHistory(firstCycle);
        SceneState dynamicSecond = new SceneState(new SceneSnapshot("physical-b", "semantic-b", "changed-cycle", 1, Collections.singletonList(a.actions.get(0))));
        Action dynamicRetry = restartedCycle.nextUntried(dynamicSecond, "physical-b", "semantic-b", "changed-cycle", "com.example.app/.Main");
        if (dynamicRetry == null) throw new AssertionError("adaptive scheduler removed all probability after one attempt");
        restartedCycle.markExecuted(dynamicSecond, "changed-cycle", "com.example.app/.Main", dynamicRetry);
        SceneState dynamicThird = new SceneState(new SceneSnapshot("physical-c", "semantic-c", "third-cycle", 1, Collections.singletonList(a.actions.get(0))));
        restartedCycle.markExecuted(dynamicThird, "third-cycle", "com.example.app/.Main", a.actions.get(0));
        SceneState dynamicFourth = new SceneState(new SceneSnapshot("physical-d", "semantic-d", "fourth-cycle", 1, Collections.singletonList(a.actions.get(0))));
        if (restartedCycle.nextUntried(dynamicFourth, "physical-d", "semantic-d", "fourth-cycle", "com.example.app/.Main") != null) throw new AssertionError("bounded repeat guard allowed an Activity action indefinitely");
        restartedCycle.blockedSemanticEdges.add(edgeKey("blocked-cycle", "tap|danger"));
        restartedCycle.inputTried.add("input|sensitive-once");
        NodeExplorer recoveredCycle = new NodeExplorer(config, new ShellInput());
        recoveredCycle.inheritRecoveryHistory(restartedCycle);
        SceneState recoveredState = new SceneState(new SceneSnapshot("physical-recovered", "semantic-recovered", "recovered-cycle", 1, Collections.singletonList(a.actions.get(0))));
        if (recoveredCycle.nextUntried(recoveredState, "physical-recovered", "semantic-recovered", "recovered-cycle", "com.example.app/.Main") == null) throw new AssertionError("recovery generation did not refresh the direct-action budget");
        if (!recoveredCycle.blockedSemanticEdges.contains(edgeKey("blocked-cycle", "tap|danger")) || !recoveredCycle.inputTried.contains("input|sensitive-once")) throw new AssertionError("recovery generation discarded safety history");
        String breadthXML = "<hierarchy><node package=\"com.example.app\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][500,500]\">" +
                "<node package=\"com.example.app\" class=\"Button\" resource-id=\"com.example.app:id/enter_pointswall_ic\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[0,0][100,100]\"/>" +
                "<node package=\"com.example.app\" class=\"Button\" resource-id=\"com.example.app:id/search\" clickable=\"true\" enabled=\"true\" visible-to-user=\"true\" bounds=\"[100,0][200,100]\"/></node></hierarchy>";
        SceneSnapshot breadth = SceneSnapshot.parse(config, "com.example.app/.Main", breadthXML, false);
        if (breadth.actions.size() != 2) throw new AssertionError("adaptive candidates were unexpectedly filtered");
        NodeExplorer stochastic = new NodeExplorer(config, new ShellInput());
        SceneState breadthState = new SceneState(breadth);
        Action firstBreadth = stochastic.nextUntried(breadthState, breadth.id, breadth.semanticId, breadth.cycleId, "com.example.app/.Main");
        stochastic.markExecuted(breadthState, breadth.cycleId, "com.example.app/.Main", firstBreadth);
        Action secondBreadth = stochastic.nextUntried(breadthState, breadth.id, breadth.semanticId, breadth.cycleId, "com.example.app/.Main");
        if (secondBreadth == null || firstBreadth.id.equals(secondBreadth.id)) throw new AssertionError("seeded stochastic selection did not retain candidate diversity");
        SceneSnapshot paywallBreadth = SceneSnapshot.parse(config, "com.example.app/.Main", breadthXML, true);
        if (paywallBreadth.actions.size() != 2) throw new AssertionError("paywall context suppressed ordinary or monetization exploration actions");
        System.out.println("NodeExplorer self-test passed");
    }

    private static void verifyForwardOnlyGuide() {
        Config config = new Config();
        config.packageName = "sample.app";
        String activity = "sample.app/.Main";
        final List<Integer> taps = new ArrayList<>();
        NodeExplorer guide = new NodeExplorer(config, new ShellInput() {
            @Override void tap(int x, int y) { taps.add(y); }
            @Override void key(String code) { throw new AssertionError("unexpected guide key " + code); }
        });
        String start = "<hierarchy><node package=\"sample.app\" class=\"Root\" enabled=\"true\" bounds=\"[0,0][400,800]\">";
        String end = "</node></hierarchy>";
        String next = "<node package=\"sample.app\" class=\"Button\" enabled=\"true\" clickable=\"true\" text=\"Continuer\" bounds=\"[0,700][400,780]\"/>";
        String back = next.replace("Continuer", "Retour").replace("[0,700][400,780]", "[0,0][400,80]");
        String choice = next.replace("clickable=\"true\"", "clickable=\"true\" checkable=\"true\"").replace("Continuer", "Alpha")
                .replace("[0,700][400,780]", "[0,100][400,180]");
        if (guide.act(activity, false, start + next + end) != ActResult.EXECUTED || guide.onboardingActivity != null)
            throw new AssertionError("single forward button anchored an ordinary page as a guide");
        for (String controls : Arrays.asList(back + next, back + next.replace("Continuer", "Commencer"),
                back + choice + choice.replace("Alpha", "Beta").replace("[0,100][400,180]", "[0,200][400,280]"))) {
            if (guide.act(activity, false, start + controls + end) != ActResult.EXECUTED ||
                    !activity.equals(guide.onboardingActivity) || taps.get(taps.size() - 1) == 40)
                throw new AssertionError("structured guide went back instead of advancing");
        }
        // Controls nested in a short scroll container stay visible even when the
        // container itself is too small for Nova's scroll-gesture threshold.
        String wheel = "<node package=\"sample.app\" action-ids=\"4096,8192\" enabled=\"true\" bounds=\"[0,150][400,310]\">"
                + "<node package=\"sample.app\" action-ids=\"16\" enabled=\"true\" bounds=\"[0,160][400,200]\">"
                + "<node package=\"sample.app\" text=\"7\" bounds=\"[80,160][120,200]\"/></node>"
                + "<node package=\"sample.app\" action-ids=\"16\" enabled=\"true\" bounds=\"[0,200][400,240]\">"
                + "<node package=\"sample.app\" text=\"8\" bounds=\"[80,200][120,240]\"/></node>"
                + "<node package=\"sample.app\" action-ids=\"16\" enabled=\"true\" text=\"units\" bounds=\"[0,240][400,300]\"/></node>";
        String wheelPage = start + back + wheel + next.replace("Continuer", "Suivant") + end;
        for (String page : Arrays.asList(wheelPage, wheelPage.replace("text=\"7\"", "text=\"9\""))) {
            if (guide.act(activity, false, page) != ActResult.EXECUTED || !guide.previousAction.isOnboardingAdvance()
                    || taps.get(taps.size() - 1) != 740) throw new AssertionError("confirmed guide explored a wheel before advancing");
        }
        NodeExplorer ordinaryPicker = new NodeExplorer(config, new ShellInput() {
            @Override void tap(int x, int y) {}
        });
        if (ordinaryPicker.act(activity, false, wheelPage) != ActResult.EXECUTED || ordinaryPicker.onboardingActivity != null)
            throw new AssertionError("a standalone numeric picker acquired guide-only navigation");
        int completed = taps.size();
        if (guide.act(activity, false, start + back + end) != ActResult.WAITING)
            throw new AssertionError("a transient guide frame containing only Back did not wait");
        if (guide.act(activity, false, start + back + next.replace("Continuer", "Suivant") + end) != ActResult.EXECUTED ||
                taps.size() != completed + 1 || taps.get(completed) != 740)
            throw new AssertionError("forward control appearing after a wait was missed");
        if (guide.act(activity, false, start + back + end) != ActResult.WAITING)
            throw new AssertionError("second Back-only frame did not start its own wait");
        guide.onboardingTransitionStartedAt -= MAX_ONBOARDING_TRANSITION_WAIT_MILLIS + 1;
        if (guide.act(activity, false, start + back + end) != ActResult.EXHAUSTED ||
                !guide.isOnboardingExhaustion() || !"no_forward_action".equals(guide.onboardingExhaustionReason())
                || taps.size() != completed + 1)
            throw new AssertionError("guide timed out without reporting the missing forward action in place");

        // The first page can be ambiguous until its forward tap lands on a
        // structured successor. Once that evidence is present, revisit the
        // first page without losing its forward action.
        List<Integer> forwardOnlyTaps = new ArrayList<>();
        NodeExplorer forwardOnly = new NodeExplorer(config, new ShellInput() {
            @Override void tap(int x, int y) { forwardOnlyTaps.add(y); }
            @Override void key(String code) { throw new AssertionError("unexpected forward-only guide key " + code); }
        });
        String forwardOnlyStart = start + next + end;
        String forwardOnlyNext = start + back + next.replace("Continuer", "Suivant") + end;
        if (forwardOnly.act(activity, false, forwardOnlyStart) != ActResult.EXECUTED
                || forwardOnly.act(activity, false, forwardOnlyNext) != ActResult.EXECUTED
                || forwardOnly.act(activity, false, forwardOnlyStart) != ActResult.EXECUTED
                || forwardOnlyTaps.size() != 3) {
            throw new AssertionError("forward-only guide did not promote its first page after a successor");
        }
    }

    static final class SceneSnapshot {
        final String id;
        final String semanticId;
        final String cycleId;
        final String viewportId;
        final int nodeCount;
        String windows = "[]";
        Node visibleNode;
        boolean pinchCanvas;
        final int eligibleNodeCount;
        final int filteredNodeCount;
        int destructiveNodes;
        final int duplicateActionCount;
        final List<Action> actions;
        final boolean renderSurface;
        boolean appLanguagePrompt, otherPickerHeading;

        SceneSnapshot(String id, int nodeCount, List<Action> actions) {
            this(id, id, id, id, nodeCount, 0, 0, 0, actions, false);
        }

        SceneSnapshot(String id, String semanticId, String cycleId, int nodeCount, List<Action> actions) {
            this(id, semanticId, cycleId, cycleId, nodeCount, 0, 0, 0, actions, false);
        }

        SceneSnapshot(String id, String semanticId, String cycleId, String viewportId, int nodeCount, List<Action> actions) {
            this(id, semanticId, cycleId, viewportId, nodeCount, 0, 0, 0, actions, false);
        }

        SceneSnapshot(String id, String semanticId, String cycleId, String viewportId, int nodeCount, List<Action> actions, boolean renderSurface) {
            this(id, semanticId, cycleId, viewportId, nodeCount, 0, 0, 0, actions, renderSurface);
        }

        SceneSnapshot(String id, String semanticId, String cycleId, String viewportId, int nodeCount,
                      int eligibleNodeCount, int filteredNodeCount, int duplicateActionCount,
                      List<Action> actions, boolean renderSurface) {
            this.id = id;
            this.semanticId = semanticId;
            this.cycleId = cycleId;
            this.viewportId = viewportId;
            this.nodeCount = nodeCount;
            this.eligibleNodeCount = eligibleNodeCount;
            this.filteredNodeCount = filteredNodeCount;
            this.duplicateActionCount = duplicateActionCount;
            this.actions = actions;
            this.renderSurface = renderSurface;
        }

        static SceneSnapshot parse(Config config, String activity, String xml, boolean paywallContext) throws Exception {
            return parse(config, activity, xml, paywallContext, new HashSet<>());
        }

        static SceneSnapshot parse(Config config, String activity, String xml, boolean paywallContext, Set<String> knownColumns) throws Exception {
            xml = InteractiveWindows.forInput(xml);
            List<String> structure = new ArrayList<>(), semanticStructure = new ArrayList<>(), viewportStructure = new ArrayList<>();
            List<Node> allNodes = new ArrayList<>(), clicks = new ArrayList<>(), longClicks = new ArrayList<>(), inputs = new ArrayList<>(), scrolls = new ArrayList<>();
            Matcher tags = NODE_TAG.matcher(xml);
            BackdropTouch backdrop = new BackdropTouch();
            int depth = 0, nodeCount = 0, eligibleNodeCount = 0, filteredNodeCount = 0, destructiveNodes = 0, screenRight = 0, screenBottom = 0;
            int scrollAncestorDepth = -1;
            int columnDepth = -1;
            String column = "";
            int interactiveDepth = -1;
            Map<Integer, Integer> languageContainerAtDepth = new HashMap<>();
            Set<String> formLabels = new TreeSet<>();
            List<Node> rangeNodes = new ArrayList<>();
            Map<String, Integer> columnOrdinals = new HashMap<>();
            boolean renderSurface = false;
            List<String> windows = new ArrayList<>();
            while (tags.find()) {
                String tag = tags.group();
                if (tag.startsWith("</")) {
                    backdrop.close();
                    depth = Math.max(0, depth - 1);
                    Integer start = languageContainerAtDepth.remove(depth);
                    if (start != null) {
                        Node container = allNodes.get(start);
                        allNodes.set(start, container.withDescendantActionLabel(allNodes.subList(start + 1, allNodes.size())));
                    }
                    if (depth == scrollAncestorDepth) scrollAncestorDepth = -1;
                    if (depth == columnDepth) { columnDepth = -1; column = ""; }
                    if (depth == interactiveDepth) interactiveDepth = -1;
                    continue;
                }
                Node node = Node.parse(tag);
                boolean closes = tag.endsWith("/>");
                backdrop.open(node, tag, closes);
                if (depth == 0 && node != null && windows.size() < 32) windows.add(Node.windowSummary(node.values));
                if (node != null && config.packageName.equals(node.value("package"))) {
                    if (columnDepth < 0 && !closes && node.isRangeControl()) {
                        String identity = node.value("class") + "|" + node.value("resource-id");
                        column = identity + "|" + columnOrdinals.merge(identity, 1, Integer::sum);
                        columnDepth = depth;
                        rangeNodes.add(node);
                    }
                    if (columnDepth >= 0) node.values.put("xtest-range-column", column);
                    if (interactiveDepth < 0 && !closes && (node.editable() || "true".equals(node.value("clickable")) ||
                            "true".equals(node.value("checkable")))) interactiveDepth = depth;
                    if (interactiveDepth < 0 && columnDepth < 0 && !node.actionable() && node.validArea()
                            && !"true".equals(node.value("checkable"))) node.values.put("xtest-form-label", "true");
                    if (scrollAncestorDepth >= 0 && "true".equals(node.value("clickable")))
                        node.values.put("xtest-scroll-item", "true");
                    if (scrollAncestorDepth < 0 && !closes && "true".equals(node.value("scrollable")))
                        scrollAncestorDepth = depth;
                    if (!closes && !node.editable() && node.actionable() && node.actionLabel().trim().isEmpty()
                            && SafetyActionPolicy.hasLanguageResource(node.value("resource-id"))) {
                        languageContainerAtDepth.put(depth, allNodes.size());
                    }
                    allNodes.add(node);
                    nodeCount++;
                    renderSurface = renderSurface || node.isRenderSurface();
                    if (depth == 0) {
                        screenRight = Math.max(screenRight, node.right);
                        screenBottom = Math.max(screenBottom, node.bottom());
                    }
                    structure.add(depth + "|" + node.stableFields());
                    semanticStructure.add(node.semanticFields());
                    if (node.validArea() && (node.hasViewportAnchor() || "true".equals(node.value("scrollable")))) viewportStructure.add(node.viewportFields());
                }
                if (!closes) depth++;
            }
            for (Node node : allNodes) {
                if (!node.actionable()) continue;
                if (!node.eligible(config.blockedControls)) {
                    filteredNodeCount++;
                    if (node.removalControl()) destructiveNodes++;
                    continue;
                }
                eligibleNodeCount++;
                if (node.editable() && node.safeInput()) inputs.add(node);
                if (!node.editable() && "true".equals(node.value("clickable")) && !"android.webkit.WebView".equals(node.value("class"))) clicks.add(node);
                if (!node.editable() && "true".equals(node.value("long-clickable"))) longClicks.add(node);
                if ("true".equals(node.value("scrollable"))) scrolls.add(node);
            }
            if (!rangeNodes.isEmpty()) {
                for (Node node : allNodes) {
                    if (!"true".equals(node.value("xtest-form-label"))) continue;
                    String label = node.stableLabel();
                    if (label.isEmpty() || label.contains("#") || label.codePoints().noneMatch(Character::isLetter)) continue;
                    // A readout aligned beside the range often echoes the selected unit.
                    boolean inline = rangeNodes.stream().anyMatch(range -> node.centerY() >= range.top && node.centerY() <= range.bottom);
                    if (!inline) formLabels.add(node.value("resource-id") + "|" + label);
                }
                String form = digest(activity + "\n" + String.join("\n", formLabels));
                Map<String, String> scoped = new HashMap<>();
                for (Node node : allNodes) {
                    String raw = node.value("xtest-range-column");
                    if (raw.isEmpty()) continue;
                    if (!scoped.containsKey(raw)) scoped.put(raw, digest(form + "|" + raw));
                    node.values.put("xtest-range-column", scoped.get(raw));
                }
            }
            Map<String, Integer> resourceCounts = new HashMap<>();
            for (Node node : clicks) resourceCounts.merge(node.value("resource-id"), 1, Integer::sum);
            List<Node> contextualClicks = new ArrayList<>();
            for (Node node : clicks) {
                String resource = node.value("resource-id");
                Node contextual = node.actionLabel().isEmpty() || resource.isEmpty() || resourceCounts.get(resource) > 1
                        ? node.withDescendantActionLabel(allNodes) : node;
                if (contextual.eligible(config.blockedControls)) contextualClicks.add(contextual);
                else {
                    filteredNodeCount++;
                    if (contextual.removalControl()) destructiveNodes++;
                }
            }
            for (ListIterator<Node> iterator = longClicks.listIterator(); iterator.hasNext();) {
                Node node = iterator.next().withDescendantActionLabel(allNodes);
                if (node.eligible(config.blockedControls)) iterator.set(node);
                else iterator.remove();
            }
            clicks = contextualClicks;
            Comparator<Node> order = Comparator.comparingInt(Node::priority).reversed().thenComparing(Node::key);
            clicks.sort(order);
            longClicks.sort(order);
            inputs.sort(order);
            scrolls.sort(order);
            filterInvalidActions(clicks, screenRight, screenBottom);
            filterInvalidActions(longClicks, screenRight, screenBottom);
            filterInvalidActions(inputs, screenRight, screenBottom);
            filterInvalidActions(scrolls, screenRight, screenBottom);
            for (Iterator<Node> iterator = scrolls.iterator(); iterator.hasNext();) {
                Node node = iterator.next();
                if (!node.horizontalScroll() && (node.bottom() - node.top()) * 4 < screenBottom) iterator.remove();
            }
            List<Action> actions = new ArrayList<>();
            for (Node node : inputs) for (String[] probe : inputProbes(config.seed, node.fieldKey(), config.inputCasesPerField, config.inputMaxLength)) actions.add(Action.input(activity, node, probe[0], probe[1]));
            boolean onboarding = !paywallContext && hasOnboardingContext(activity, allNodes);
            for (Node node : clicks) actions.add(Action.tap(node, onboarding));
            for (Node node : longClicks) actions.add(new Action("long", node));
            for (Node node : scrolls) {
                if (!node.horizontalScroll() || node.hasAction(16908344) || node.hasAction(16908346)) {
                    boolean forward = node.hasAction(16908346) || (!node.horizontalScroll() && node.hasAction(4096));
                    boolean backward = node.hasAction(16908344) || (!node.horizontalScroll() && node.hasAction(8192));
                    if (forward || !backward) actions.add(new Action("scroll", node));
                    if (backward) actions.add(new Action("scroll_backward", node));
                }
                if (node.horizontalScroll()) actions.add(new Action(node.hasAction(16908345) && !node.hasAction(16908347) ? "swipe_right" : "swipe_left", node));
            }
            if (actions.isEmpty() && filteredNodeCount == 0 && !renderSurface) {
                for (Node node : allNodes) {
                    if (actions.size() >= 2) break;
                    if (node.probeEligible() && node.actionableBounds(screenRight, screenBottom) && node.eligible(config.blockedControls)) {
                        actions.add(new Action("tap", node));
                    }
                }
            }
            if (hasOnboardingAdvance(actions)) for (Node node : scrolls) actions.add(new Action("swipe_left", node));
            TouchExclusions exclusions = new TouchExclusions();
            if (config.blockedRegions.isEmpty() && config.blockedControls.isEmpty()) {
                exclusions.addVerificationRequests(allNodes);
                exclusions.addBillingControls(activity, allNodes);
            }
            else exclusions.update(config, activity, xml);
            actions.removeIf(action -> {
                Node node = action.node;
                if (node == null) return false;
                if (action.isNodePress() && node.pressOccluded()) return true;
                int x = action.isNodePress() ? node.pressX() : node.centerX();
                int y = action.isNodePress() ? node.pressY() : node.centerY();
                return exclusions.blocks(x, y, x, y);
            });
            knownColumns.addAll(numericColumns(actions));
            Map<String, Integer> counts = new HashMap<>();
            for (int i = 0; i < actions.size(); i++) {
                Action action = actions.get(i);
                String label = action.node.actionLabel().trim();
                if (action.isNodePress() && !label.isEmpty() && (!action.node.value("resource-id").isEmpty() || label.matches("\\p{Nd}+"))) {
                    // The identity stays stable as sibling rows leave the viewport.
                    action = action.withAnchor(digest(label));
                    actions.set(i, action);
                }
                String rangeColumn = action.node.value("xtest-range-column");
                if (knownColumns.contains(rangeColumn) && (isNumericRow(action) || action.isScrollGesture())) {
                    action = action.withAnchor(rangeColumn);
                    action.column = rangeColumn;
                    actions.set(i, action);
                }
                counts.merge(action.id, 1, Integer::sum);
            }
            Map<String, Action> uniqueActions = new LinkedHashMap<>();
            for (Action action : actions) {
                if (action.isNodePress() && counts.get(action.id) > 1) {
                    String group = action.id;
                    action = action.withAnchor(action.node.value("bounds"));
                    if ("tap".equals(action.type) && !action.isOnboardingAdvance()) action.duplicateGroup = group;
                }
                uniqueActions.putIfAbsent(action.id, action);
            }
            int duplicateActionCount = actions.size() - uniqueActions.size();
            actions = new ArrayList<>(uniqueActions.values());
            List<String> semanticActions = new ArrayList<>();
            for (Action action : actions) semanticActions.add(action.id);
            Collections.sort(semanticActions);
            Collections.sort(semanticStructure);
            Collections.sort(viewportStructure);
            String activityValue = activity == null ? "" : activity;
            String actionSignature = String.join("\n", semanticActions);
            SceneSnapshot snapshot = new SceneSnapshot(digest(activityValue + "\n" + String.join("\n", structure) + "\n" + actionSignature),
                    digest(activityValue + "\n" + String.join("\n", semanticStructure) + "\n" + actionSignature),
                    digest(activityValue + "\n" + actionSignature), digest(activityValue + "\n" + String.join("\n", viewportStructure)),
                    nodeCount, eligibleNodeCount, filteredNodeCount, duplicateActionCount, actions, renderSurface);
            snapshot.destructiveNodes = destructiveNodes;
            for (Node n : allNodes) {
                if (n.validArea() && !"false".equals(n.value("visible-to-user")) && !"true".equals(n.value("password")) &&
                        (SafetyActionPolicy.isAppLanguagePrompt(n.value("text")) || SafetyActionPolicy.isAppLanguagePrompt(n.value("content-desc")))) {
                    snapshot.appLanguagePrompt = true;
                }
                if (n.validArea() && !"false".equals(n.value("visible-to-user")) && !"true".equals(n.value("clickable"))
                        && n.value("class").toLowerCase(Locale.ROOT).endsWith("textview") && SafetyActionPolicy.unrelatedPickerHeading(n.actionLabel()))
                    snapshot.otherPickerHeading = true;
            }
            Matcher rootless = ROOTLESS_WINDOW.matcher(xml);
            while (windows.size() < 32 && rootless.find()) {
                windows.add(Node.windowSummary(Node.attributes(rootless.group())));
            }
            snapshot.windows = "[" + String.join(",", windows) + "]";
            if (config.advancedGestures) {
                int start = xml.indexOf("<hierarchy");
                int end = start < 0 ? -1 : xml.indexOf('>', start);
                int width = 0, height = 0;
                if (end >= 0) {
                    Matcher attrs = ATTRIBUTE.matcher(xml.substring(start,end));
                    while (attrs.find()) {
                        if ("screen-width".equals(attrs.group(1))) width = Integer.parseInt(attrs.group(2));
                        if ("screen-height".equals(attrs.group(1))) height = Integer.parseInt(attrs.group(2));
                    }
                }
                for (Node node : allNodes) {
                    if (!node.validArea() || !"true".equals(node.value("visible-to-user")) || AdScenePolicy.isEmbeddedNode(node)) continue;
                    snapshot.visibleNode = node;
                    String kind = node.value("class").toLowerCase(Locale.ROOT);
                    if (width > 0 && height > 0 && node.left <= 3*width/10 && node.right > 7*width/10 && node.top <= height/2 && node.bottom > height/2
                            && (kind.contains("imageview") || kind.contains("mapview") || kind.contains("pdfview") || kind.contains("documentview") || kind.contains("photoview") || kind.contains("zoomview"))) {
                        snapshot.pinchCanvas = true;
                        break;
                    }
                }
            }
            return snapshot;
        }

        private static boolean isNumericRow(Action action) {
            return action.isNodePress() && action.node.actionLabel().trim().matches("[-+−]?\\p{Nd}+(?:[.,]\\p{Nd}+)?");
        }

        private static Set<String> numericColumns(List<Action> actions) {
            Map<String, String> firstValues = new HashMap<>();
            Set<String> columns = new HashSet<>();
            for (Action action : actions) {
                String column = action.node.value("xtest-range-column");
                if (column.isEmpty() || !"tap".equals(action.type) || !isNumericRow(action)) continue;
                String value = action.node.actionLabel().trim();
                String first = firstValues.putIfAbsent(column, value);
                if (first != null && !first.equals(value)) columns.add(column);
            }
            return columns;
        }

        static void filterInvalidActions(List<Node> nodes, int screenRight, int screenBottom) {
            for (Iterator<Node> iterator = nodes.iterator(); iterator.hasNext();) if (!iterator.next().actionableBounds(screenRight, screenBottom)) iterator.remove();
        }

        static boolean hasOnboardingContext(String activity, List<Node> nodes) {
            if (SafetyActionPolicy.isLanguageSettingsActivity(activity)) return false;
            String name = SafetyActionPolicy.activitySimpleName(activity);
            if (name.contains("onboarding") || name.contains("welcome")) return true;
            int choices = 0;
            for (Node node : nodes) {
                if (!node.validArea() || "false".equals(node.value("visible-to-user"))) continue;
                String label = node.actionLabel().trim().toLowerCase(Locale.ROOT);
                if ("skip".equals(label) || "跳过".equals(label) || "get started".equals(label) || "开始使用".equals(label)
                        || "passer".equals(label) || "commencer".equals(label) || "bienvenue".equals(label)
                        || label.startsWith("bienvenue ") || "welcome".equals(label) || label.startsWith("welcome to ") || label.startsWith("欢迎使用")) return true;
                if ("true".equals(node.value("checkable")) && "true".equals(node.value("enabled"))
                        && "true".equals(node.value("clickable")) && ++choices >= 2) return true;
            }
            return false;
        }

        static String digest(String value) throws Exception {
            byte[] sum = MessageDigest.getInstance("SHA-256").digest(value.getBytes(StandardCharsets.UTF_8));
            StringBuilder result = new StringBuilder();
            for (int i = 0; i < 12; i++) {
                result.append(Character.forDigit((sum[i] & 0xff) >>> 4, 16));
                result.append(Character.forDigit(sum[i] & 0x0f, 16));
            }
            return result.toString();
        }
    }

    static final class SceneState {
        String activity = "";
        boolean paywall;
        boolean guideStep;
        boolean appLanguagePrompt, otherPickerHeading;
        List<Action> actions;
        List<String[]> languageTaps;
        String semanticId;
        String cycleId;
        final Set<String> tried = new HashSet<>();
        final Set<String> completedLocalActions = new HashSet<>();
        final Map<String,Integer> attempts = new HashMap<>();
        int nonScrollSelections;

        SceneState(SceneSnapshot snapshot) { refresh(snapshot); }
        void refresh(SceneSnapshot snapshot) {
            actions = snapshot.actions;
            appLanguagePrompt = snapshot.appLanguagePrompt;
            otherPickerHeading = snapshot.otherPickerHeading;
            languageTaps = null;
            semanticId = snapshot.semanticId;
            cycleId = snapshot.cycleId;
        }
        boolean hasUntried() { for (Action action : actions) if (!tried.contains(action.id)) return true; return false; }
        Action action(String id) { if ("back".equals(id)) return Action.back(); for (Action action : actions) if (action.id.equals(id)) return action; return null; }
    }

    static final class Action {
        final String type, id, inputKind, text;
        String duplicateGroup;
        String column;
        final Node node;
        final boolean onboardingAdvance;
        Action(String type, Node node) { this(type, node, "", "", type + "|" + node.key()); }
        Action(String type, Node node, String inputKind, String text, String id) {
            this(type, node, inputKind, text, id, false);
        }
        private Action(String type, Node node, String inputKind, String text, String id, boolean onboardingAdvance) {
            this.type = type;
            this.node = node;
            this.inputKind = inputKind;
            this.text = text;
            this.id = id;
            this.onboardingAdvance = onboardingAdvance;
        }
        static Action tap(Node node, boolean onboarding) {
            return new Action("tap", node, "", "", "tap|" + node.key(), onboarding && node.isOnboardingAdvance());
        }
        static Action input(String activity, Node node, String kind, String text) { return new Action("input", node, kind, text, "input|" + activity + "|" + kind + "|" + node.fieldKey()); }
        boolean isNodePress() { return "tap".equals(type) || "long".equals(type); }
        boolean isVisibleBack() {
            return "tap".equals(type) && node != null && SafetyActionPolicy.isBackControl(
                    node.value("text"), node.actionLabel(), node.value("resource-id"));
        }
        String columnSample() { return isScrollGesture() ? type : node.actionLabel().trim(); }
        Action withAnchor(String anchor) {
            Action action = new Action(type, node, inputKind, text, id + "|" + anchor, onboardingAdvance);
            action.column = column;
            return action;
        }
        boolean isScrollGesture() { return "scroll".equals(type) || "scroll_backward".equals(type) || "swipe_left".equals(type) || "swipe_right".equals(type); }
        boolean isOnboardingAdvance() { return onboardingAdvance; }
        static Action back() { return new Action("back", null, "", "", "back"); }
    }

    static final class RouteReplay {
        final Action first;
        final String expectedLanding, targetScene, targetAction;
        final boolean renewed;
        RouteReplay(Action first, String expectedLanding, boolean renewed, String targetScene, String targetAction) {
            this.first = first;
            this.expectedLanding = expectedLanding;
            this.renewed = renewed;
            this.targetScene = targetScene;
            this.targetAction = targetAction;
        }
    }

    static final class PathNode {
        final String scene;
        final Action first;
        final SceneState parent;
        final PathNode previous;
        final String column;
        final boolean includesSampledColumn;
        PathNode(String scene, Action first, SceneState parent, PathNode previous, String column) {
            this.scene = scene;
            this.first = first;
            this.parent = parent;
            this.previous = previous;
            this.column = column;
            includesSampledColumn = column != null || previous != null && previous.includesSampledColumn;
        }
    }

    static final class EdgeStats {
        final Map<String, Integer> destinations = new LinkedHashMap<>();
        void observe(String destination) { destinations.put(destination, destinations.getOrDefault(destination, 0) + 1); }
        String preferred() {
            String selected = null;
            int best = -1;
            for (Map.Entry<String, Integer> entry : destinations.entrySet()) {
                if (entry.getValue() > best || (entry.getValue() == best && (selected == null || entry.getKey().compareTo(selected) < 0))) {
                    selected = entry.getKey();
                    best = entry.getValue();
                }
            }
            return selected;
        }
    }

    static final class TransitionSample {
        final String from, semanticFrom, activityFrom, action, to, semanticTo, activityTo;
        TransitionSample(String from, String semanticFrom, String action, String to, String semanticTo) {
            this(from, semanticFrom, "", action, to, semanticTo, "");
        }
        TransitionSample(String from, String semanticFrom, String activityFrom, String action, String to, String semanticTo, String activityTo) {
            this.from = from; this.semanticFrom = semanticFrom; this.activityFrom = activityFrom; this.action = action; this.to = to; this.semanticTo = semanticTo; this.activityTo = activityTo;
        }
        String cycleKey() {
            // Detect an observed cross-activity round trip even when dynamic content changes.
            // Inside one activity, different semantic pages and different controls are distinct.
            if (!activityFrom.isEmpty() && !activityTo.isEmpty() && !activityFrom.equals(activityTo))
                return activityFrom + "|" + action + "|" + activityTo;
            return exactKey();
        }
        String exactKey() { return semanticFrom + "|" + action + "|" + semanticTo; }
    }

    static final class Node {
        final Map<String,String> values; final int left,top,right,bottom;
        int[] exposedPress; // null keeps the center, empty means entirely occluded.
        Node(Map<String,String> values,int left,int top,int right,int bottom){this.values=values;this.left=left;this.top=top;this.right=right;this.bottom=bottom;}
        static Map<String,String> attributes(String raw) {
            Map<String,String> values = new HashMap<>();
            Matcher attrs = ATTRIBUTE.matcher(raw);
            while (attrs.find()) values.put(attrs.group(1), attrs.group(2));
            return values;
        }
        static String controlEvidence(Map<String,String> attributes) {
            String entry = SafetyActionPolicy.resourceEntry(attributes.get("resource-id"));
            return (attributes.getOrDefault("text", "") + " " + attributes.getOrDefault("content-desc", "")
                    + (entry.isEmpty() ? "" : " :id/" + entry)).trim().toLowerCase(Locale.ROOT);
        }
        String controlEvidence() { return controlEvidence(values); }
        static Node parse(String raw) { return parse(raw, true); }
        static Node parse(String raw, boolean visible) {
            Map<String,String> values = attributes(raw);
            String encoded = visible ? values.getOrDefault("visible-bounds", values.get("bounds")) : values.get("bounds");
            if (encoded == null) return null;
            Matcher bounds = BOUNDS.matcher(encoded);
            if (!bounds.matches()) return null;
            Node node = new Node(values, Integer.parseInt(bounds.group(1)), Integer.parseInt(bounds.group(2)), Integer.parseInt(bounds.group(3)), Integer.parseInt(bounds.group(4)));
            if (node.hasAction(16)) values.put("clickable", "true");
            if (node.hasAction(32)) values.put("long-clickable", "true");
            if (node.hasAction(2097152)) values.put("editable", "true");
            if (node.horizontalScroll() || node.hasAction(4096) || node.hasAction(8192) || node.hasAction(16908344) || node.hasAction(16908346)) values.put("scrollable", "true");
            return node;
        }
        static String windowSummary(Map<String,String> values) {
            return "{\"package\":\"" + Guard.escape(values.getOrDefault("package",""))
                + "\",\"id\":\"" + Guard.escape(values.getOrDefault("window-id",""))
                + "\",\"type\":\"" + Guard.escape(values.getOrDefault("window-type",""))
                + "\",\"active\":\"" + Guard.escape(values.getOrDefault("window-active",""))
                + "\",\"focused\":\"" + Guard.escape(values.getOrDefault("window-focused",""))
                + "\",\"hasRoot\":\"" + Guard.escape(values.getOrDefault("window-has-root","")) + "\"}";
        }
        boolean hasAction(int id) { return ("," + value("action-ids") + ",").contains("," + id + ","); }
        boolean isRangeControl() {
            String type = value("class");
            return hasAction(16908349) || type.endsWith(".SeekBar") || type.endsWith(".NumberPicker");
        }
        boolean horizontalScroll() { return hasAction(16908345) || hasAction(16908347) || value("class").contains("HorizontalScroll") || value("class").contains("ViewPager"); }
        boolean probeEligible() {
            return !actionable() && "true".equals(value("visible-to-user")) && safeInput() && !actionLabel().trim().isEmpty()
                && ("true".equals(value("focusable")) || value("class").endsWith("Button") || (!value("resource-id").isEmpty() && !value("content-desc").isEmpty()));
        }
        String value(String key){String value=values.get(key);return value==null?"":value;}
        boolean removalControl() {
            return SafetyActionPolicy.removalControl(value("text") + " " + value("xtest-action-label"), value("content-desc"), value("resource-id"));
        }
        String key(){String resource=value("resource-id"),type=value("class"),label="";if(type.endsWith("Button")&&value("text").length()<10)label=value("text");else if(resource.isEmpty())label=actionLabel();String position=resource.isEmpty()&&label.isEmpty()?value("bounds"):"";return resource+"|"+type+"|"+value("clickable")+"|"+value("enabled")+"|"+value("checkable")+"|"+DIGITS.matcher(label).replaceAll("#")+"|"+position;}
        String stableFields(){return value("resource-id")+"|"+value("class")+"|"+value("clickable")+"|"+value("enabled")+"|"+value("checkable")+"|"+value("scrollable")+"|"+stableLabel()+"|"+(top/512);}
        String semanticFields(){return value("resource-id")+"|"+value("class")+"|"+value("clickable")+"|"+value("scrollable")+"|"+stableLabel();}
        String stableLabel(){String label=editable()?(!value("content-desc").isEmpty()?value("content-desc"):value("resource-id")):(!value("content-desc").isEmpty()?value("content-desc"):value("text"));return DIGITS.matcher(label.toLowerCase(Locale.ROOT).trim()).replaceAll("#");}
        String viewportFields(){return value("resource-id")+"|"+value("class")+"|"+stableLabel()+"|"+(top/256)+"|"+(bottom/256);}
        boolean hasViewportAnchor(){return !value("resource-id").isEmpty()||!stableLabel().isEmpty();}
        boolean validArea(){return right>left&&bottom>top;}
        boolean actionable(){return editable() || "true".equals(value("clickable")) || "true".equals(value("long-clickable")) || "true".equals(value("scrollable"));}
        boolean actionableBounds(int screenRight,int screenBottom){if(!validArea()||screenRight<=0||screenBottom<=0)return false;int x=(left+right)/2,y=(top+bottom)/2;return left<screenRight&&top<screenBottom&&right>0&&bottom>0&&x>=0&&x<screenRight&&y>=0&&y<screenBottom;}
        boolean eligible(List<String> blockedControls){if(!"true".equals(value("enabled"))||"false".equals(value("visible-to-user"))||"true".equals(value("password"))||AdScenePolicy.isEmbeddedNode(this)||SafetyActionPolicy.blocksGenericAction(value("text")+" "+value("xtest-action-label"),value("content-desc"),value("resource-id"))||SafetyActionPolicy.blocksLanguageSwitch(value("text")+" "+value("xtest-action-label"),value("content-desc"),value("resource-id")))return false;String candidate=(value("text")+" "+value("content-desc")+" "+value("resource-id")+" "+value("xtest-action-label")).toLowerCase(Locale.ROOT);for(String blocked:blockedControls)if(candidate.contains(blocked.toLowerCase(Locale.ROOT)))return false;return true;}
        boolean editable(){String type=value("class").toLowerCase(Locale.ROOT);return "true".equals(value("editable"))||type.contains("edittext")||type.contains("autocompletetextview");}
        boolean isRenderSurface(){String type=value("class").toLowerCase(Locale.ROOT);return type.endsWith("surfaceview")||type.endsWith("glsurfaceview")||type.endsWith("textureview");}
        boolean safeInput() {
            String evidence = (controlEvidence() + "|" + value("hint")).toLowerCase(Locale.ROOT);
            if (VERIFICATION_FIELD.matcher(evidence).find()) return false;
            if (SENSITIVE_INPUTS.containsIn(evidence)) return false;
            return !"true".equals(value("password"));
        }
        String actionLabel(){String label=!value("content-desc").isEmpty()?value("content-desc"):value("text");return !label.isEmpty()?label:value("xtest-action-label");}
        boolean isForwardControl() {
            return SafetyActionPolicy.isForwardLabel(actionLabel());
        }
        boolean ordinaryForwardTap() {
            if (!"true".equals(value("clickable")) || "true".equals(value("checkable")) || "true".equals(value("selected")) || editable() || isRangeControl()
                    || exposedPress != null || !safeInput()) return false;
            String text = value("text"), description = value("content-desc");
            if (!(text + description).codePoints().anyMatch(Character::isLetter) || verificationRequest()) return false;
            return !SpecialHandler.sensitiveForwardTap(this);
        }
        boolean verificationRequest() {
            return SafetyActionPolicy.verificationRequest(value("text")) || SafetyActionPolicy.verificationRequest(actionLabel());
        }
        boolean isOnboardingAdvance() { return isForwardControl(); }
        Node withDescendantActionLabel(List<Node> nodes){
            Node selected=null;long selectedArea=Long.MAX_VALUE;
            for(Node candidate:nodes){
                if(candidate==this||candidate.left<left||candidate.top<top||candidate.right>right||candidate.bottom>bottom)continue;
                String label=!candidate.value("content-desc").isEmpty()?candidate.value("content-desc"):candidate.value("text");
                if(label.trim().isEmpty())continue;
                if (SafetyActionPolicy.accountRemovalIntent(label)) {
                    return withLabel(label);
                }
                if (!actionLabel().isEmpty() || !candidate.validArea() || "false".equals(candidate.value("visible-to-user"))) continue;
                long area=(long)(candidate.right-candidate.left)*(candidate.bottom-candidate.top);
                if(area<selectedArea){selected=candidate;selectedArea=area;}
            }
            if(selected==null)return this;
            return withLabel(!selected.value("content-desc").isEmpty()?selected.value("content-desc"):selected.value("text"));
        }
        Node withLabel(String label) {
            Map<String,String> contextual = new HashMap<>(values);
            contextual.put("xtest-action-label", label);
            Node copy = new Node(contextual, left, top, right, bottom);
            copy.exposedPress = exposedPress;
            return copy;
        }
        boolean pressOccluded() { return exposedPress != null && exposedPress.length == 0; }
        int pressX() { return exposedPress == null ? centerX() : exposedPress[0]; }
        int pressY() { return exposedPress == null ? centerY() : exposedPress[1]; }
        String fieldKey(){String anchor=!value("resource-id").isEmpty()?value("resource-id"):value("content-desc");return !anchor.isEmpty()?value("resource-id")+"|"+value("content-desc")+"|"+value("class")+"|"+anchor.toLowerCase(Locale.ROOT).trim():value("class")+"|"+left+","+top;}
        int priority(){int value=0;if(!value("resource-id").isEmpty())value+=4;if(!value("text").isEmpty()||!value("content-desc").isEmpty())value+=2;return value;}
        int centerX(){return Math.max(left,(left+right)/2);}int centerY(){return Math.max(top,(top+bottom)/2);}int top(){return top;}int bottom(){return bottom;}
    }
}
