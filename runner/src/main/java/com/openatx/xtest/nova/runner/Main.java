package com.openatx.xtest.nova.runner;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.*;

public final class Main {
    private static final long EXHAUSTED_RESTART_MIN_DELAY_MILLIS = 1000L;
    private static final long EXHAUSTED_RESTART_MAX_DELAY_MILLIS = 1500L;
    private static final Set<String> HANDOFF_LABELS = LexiconConfig.current().sceneSet("handoffLabels");
    public static void main(String[] args) throws Exception {
        if (args.length == 1 && "--self-test".equals(args[0])) {
            LexiconConfig.selfTest();
            longRunSelfTest();
            NodeExplorer.selfTest();
            AdScenePolicy.selfTest();
            SafetyActionPolicy.selfTest();
            RenderSceneProbe.selfTest();
            SafeTouchRegion.selfTest();
            CoordinateFallbackController.selfTest();
            CoordinateActionEvidence.selfTest();
            HierarchyFailurePolicy.selfTest();
            GenerationPingPongGuard.selfTest();
            RenderContextQuarantine.selfTest();
            TouchExclusions.selfTest();
            ShellInput.selfTest();
            return;
        }
        if (args.length == 1 && "--self-test-sleep".equals(args[0])) {
            Thread.sleep(30000);
            return;
        }
        Config config = Config.parse(args);
        File stop = new File(config.stopFile);
        if (stop.exists() && !stop.delete()) throw new IOException("Cannot clear stop marker");
        Random random = new Random(config.seed);
        ShellInput input = new ShellInput();
        input.stopOnScreenOff = config.stopOnScreenOff;
        if (config.stopOnScreenOff && input.screenIsOff()) {
            log("screen_off", config, 0);
            return;
        }
        try {
            input.wakeAndDismissKeyguard();
            input.launchApp(config.packageName);
        } catch (ShellInput.ScreenOff stopped) {
            log("screen_off", config, 0);
            return;
        }
        Guard guard = new Guard(config, input);
        input.incidentGuard = guard;
        SpecialHandler specialHandler = new SpecialHandler(config, input);
        ExplorationRecovery recovery = specialHandler.recovery;
        NodeExplorer explorer = new NodeExplorer(config, input);
        CoordinateFallbackController fallbackController = new CoordinateFallbackController(config.renderFallbackMode);
        CoordinateActionEvidence coordinateEvidence = new CoordinateActionEvidence(config.packageName);
        HierarchyFailurePolicy hierarchyFailurePolicy = new HierarchyFailurePolicy();
        GenerationPingPongGuard generationPingPongGuard = new GenerationPingPongGuard();
        RenderContextQuarantine renderContextQuarantine = new RenderContextQuarantine();
        long end = System.currentTimeMillis() + config.durationSeconds * 1000L;
        input.touchObservation = (activity, observed) -> {
            String xml = NodeExplorer.dumpHierarchy("http://127.0.0.1:7912/v1/hierarchy/raw", end, stop);
            if (xml == null || !activity.equals(Guard.currentActivity(input))
                    || !withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) return null;
            if (!xml.equals(observed)) input.exclusions.update(config, activity, xml);
            return xml;
        };
        long initialSettleUntil = System.currentTimeMillis() + 8000L;
        int observedLaunch = recovery.launchGeneration;
        long handoffQuietUntil = 0L;
        String handoffQuietActivity = "";
        long count = 0;
        NodeExplorer.GestureBudget gestures = new NodeExplorer.GestureBudget();
        long cycleStartedAtProgress = 0;
        int explorationCycle = 1;
        int noProgressCycles = 0;
        boolean cycleHadHierarchyExecution = false;
        String finishState = "completed";
        log("started", config, count);
        try {
        while (!input.screenOffObserved && withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) {
            NodeExplorer currentLaunch = explorerAfterLaunch(explorer, recovery, observedLaunch);
            if (currentLaunch != explorer) {
                explorer = currentLaunch;
                observedLaunch = recovery.launchGeneration;
                initialSettleUntil = System.currentTimeMillis() + 8000L;
                cycleStartedAtProgress = recovery.confirmedProgress;
                cycleHadHierarchyExecution = false;
            }
            long nextActivityCheck = guard.nextActivity;
            String decision = guard.check();
            if (guard.nextActivity != nextActivityCheck && decision == null)
                specialHandler.observeAdForeground(guard.activity);
            emitCoordinateOutcome(explorer, fallbackController, renderContextQuarantine,
                    coordinateEvidence.observeActivity(guard.activity, CoordinateActionEvidence.elapsedRealtimeMillis()));
            if (decision != null) {
                explorer.interruptNavigation();
                if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                Thread.sleep(config.throttleMillis); continue;
            }
            GenerationPingPongGuard.Decision activePingPong = generationPingPongGuard.onLoop(
                    guard.activity, CoordinateActionEvidence.elapsedRealtimeMillis());
            if (activePingPong != null && activePingPong.blocked) {
                emitGenerationPingPong(explorer, guard.activity, activePingPong);
                Thread.sleep(Math.min(1500L, Math.max((long)config.throttleMillis, activePingPong.remainingMillis)));
                continue;
            }
            if (activePingPong != null && activePingPong.softRefresh) {
                explorer = softGenerationRefresh(explorer, guard.activity, explorationCycle, count, generationPingPongGuard.isConfirmed());
                explorationCycle++;
                cycleStartedAtProgress = recovery.confirmedProgress;
                cycleHadHierarchyExecution = false;
                specialHandler = SpecialHandler.succeeding(specialHandler, config, input);
                continue;
            }
            decision = specialHandler.preflight(guard.activity);
            if (decision != null) {
                explorer.interruptNavigation();
                if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                Thread.sleep(config.throttleMillis); continue;
            }
            String observedHierarchy = "";
            NodeExplorer.ActResult explorationResult;
            try {
                long acquisitionStarted = System.nanoTime();
                NodeExplorer.Observation observation;
                try {
                    observation = explorer.observe(guard.activity, end, stop);
                } finally {
                    long elapsedMillis = (System.nanoTime() - acquisitionStarted) / 1_000_000L;
                    if (elapsedMillis > 10_000L && guard.activity != null && guard.activity.startsWith(config.packageName + "/")) {
                        explorer.emit("slow_observation", guard.activity, ",\"elapsedMillis\":" + elapsedMillis);
                    }
                }
                if (observation == null) {
                    if (!withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) break;
                    Thread.sleep(config.throttleMillis);
                    continue;
                }
                if (!withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) break;
                observedHierarchy = observation.hierarchy;
                specialHandler.observeAdForeground(observation.activity);
                emitCoordinateOutcome(explorer, fallbackController, renderContextQuarantine,
                        coordinateEvidence.observeHierarchy(observation.activity, observation.hierarchy,
                                CoordinateActionEvidence.elapsedRealtimeMillis()));
                input.exclusions.update(config,observation.activity,observation.hierarchy);
                String handoff = handoffRecovery(observation.activity, observedHierarchy, handoffQuietActivity, System.currentTimeMillis(), handoffQuietUntil);
                if (!handoff.isEmpty()) {
                    explorer.interruptNavigation();
                    if ("back".equals(handoff)) {
                        handoffQuietActivity = observation.activity;
                        handoffQuietUntil = System.currentTimeMillis() + 60_000L;
                        input.key("KEYCODE_BACK");
                    }
                    Thread.sleep(config.throttleMillis);
                    continue;
                }
                decision = specialHandler.handle(observation.activity, observation.hierarchy);
                if (decision != null) {
                    explorer.interruptNavigation();
                    hierarchyFailurePolicy.reset();
                    if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                    Thread.sleep(config.throttleMillis); continue;
                }
                explorer.observedTaskRoots = recovery.taskRoots;
                explorationResult = explorer.act(observation.activity, specialHandler.paywallContext, observation.hierarchy, initialSettleUntil, true, gestures, count);
                recovery.observeProgress(explorer.confirmedProgressVersion());
                if (!isEntryActivity(observation.activity, config.packageName) || explorationResult == NodeExplorer.ActResult.EXECUTED)
                    recovery.leaveEntry();
                specialHandler.observeAfterExhaustionBack(explorer.observedSemanticId, explorationResult == NodeExplorer.ActResult.EXECUTED);
                if (explorationResult == NodeExplorer.ActResult.EXECUTED && explorer.previousAction != null
                        && "back".equals(explorer.previousAction.type))
                    specialHandler.noteExhaustionBack(observation.activity, explorer.observedSemanticId);
                if (explorationResult != NodeExplorer.ActResult.OBSERVATION_ERROR) hierarchyFailurePolicy.reset();
            } catch (Guard.BridgeDisconnected disconnected) {
                finishState = Guard.BRIDGE_DISCONNECTED;
                break;
            } catch (Exception error) {
                if (!withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) break;
                explorer.emit("hierarchy_fallback", guard.activity, ",\"error\":\"" + Guard.escape(String.valueOf(error.getMessage())) + "\"");
                explorationResult = NodeExplorer.ActResult.OBSERVATION_ERROR;
            }
            if (explorationResult == NodeExplorer.ActResult.TARGET_WINDOW_UNAVAILABLE) {
                finishState = "target_window_unavailable";
                break;
            }
            if (explorationResult == NodeExplorer.ActResult.EXHAUSTED || explorationResult == NodeExplorer.ActResult.OBSERVATION_ERROR ||
                    explorationResult == NodeExplorer.ActResult.ERROR) explorer.interruptNavigation();
            if (explorationResult == NodeExplorer.ActResult.OBSERVATION_ERROR) {
                long retryMillis = config.throttleMillis;
                boolean knownAd = config.packageName.equals(SpecialHandler.activityPackage(guard.activity)) && AdScenePolicy.isKnownActivity(guard.activity);
                explorer.emit("coordinate_fallback_suppressed", guard.activity,
                        ",\"reason\":\"hierarchy_unavailable\",\"knownAdActivity\":" + knownAd +
                        ",\"renderSignal\":\"none\"");
                if (knownAd) {
                    decision = specialHandler.handle(guard.activity, "");
                    if (decision != null && decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                } else {
                    HierarchyFailurePolicy.Action action = hierarchyFailurePolicy.fail(input, config.packageName, guard.activity,
                            recovery.isTaskRoot(guard.activity, explorer.observedSemanticId));
                    if (!withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) break;
                    explorer.emit("hierarchy_failure_recovery", guard.activity,
                            ",\"attempt\":" + hierarchyFailurePolicy.attempts() + ",\"action\":\"" + action.name().toLowerCase(Locale.ROOT) + "\"");
                    if (action == HierarchyFailurePolicy.Action.STOP) { finishState = "hierarchy_fallback_exhausted"; break; }
                    if (action == HierarchyFailurePolicy.Action.BACK) {
                        input.key("KEYCODE_BACK");
                        count++;
                    } else if (action == HierarchyFailurePolicy.Action.RELAUNCH) {
                        decision = specialHandler.relaunchTarget(guard.activity, "hierarchy", "hierarchy|unavailable", "hierarchy_unavailable");
                        if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                    }
                    retryMillis = Math.max(retryMillis, hierarchyFailurePolicy.retryMillis());
                }
                Thread.sleep(Math.min(retryMillis, Math.max(0L, end - System.currentTimeMillis())));
                continue;
            }
            if (explorationResult == NodeExplorer.ActResult.EXHAUSTED) {
                long exhaustedAt = CoordinateActionEvidence.elapsedRealtimeMillis();
                if (explorer.isOnboardingExhaustion()) {
                    explorer.emit("onboarding_exhaustion_guard", guard.activity,
                            ",\"reason\":\"" + explorer.onboardingExhaustionReason() + "\",\"recovery\":\"stop\"");
                    finishState = "onboarding_exhausted";
                    break;
                }
                boolean unityContinuousExhaustion = fallbackController.mode() == CoordinateFallbackController.Mode.CONTINUOUS
                        && RenderSceneProbe.isUnityHost(guard.activity)
                        && explorer.canReleaseContinuousRenderExhaustion();
                if (unityContinuousExhaustion) {
                    NodeExplorer.UnityExhaustionRecovery renderRecovery = explorer.recoverContinuousRenderExhaustion();
                    if (renderRecovery == NodeExplorer.UnityExhaustionRecovery.RELEASE) {
                        explorer.emit("unity_cycle_released", guard.activity,
                                ",\"reason\":\"hierarchy_exhausted_continuous\",\"renderFallbackMode\":\"continuous\"");
                        Thread.sleep(config.throttleMillis);
                        continue;
                    }
                    if (renderRecovery == NodeExplorer.UnityExhaustionRecovery.BACK) {
                        input.key("KEYCODE_BACK");
                        fallbackController.reset();
                        explorer.emit("unity_cycle_recovered", guard.activity,
                                ",\"reason\":\"repeated_hierarchy_exhaustion\",\"action\":\"back\"");
                        count++;
                        Thread.sleep(config.throttleMillis);
                        continue;
                    }
                }
                boolean recentCoordinateTarget = isGenerationPingPongCandidate(
                        fallbackController.mode(),
                        coordinateEvidence.hasRecentTargetResult(
                                exhaustedAt, GenerationPingPongGuard.RECENT_RESULT_WINDOW_MILLIS),
                        cycleHadHierarchyExecution);
                GenerationPingPongGuard.Decision pingPong = generationPingPongGuard.onExhausted(
                        guard.activity, recentCoordinateTarget, exhaustedAt);
                if (pingPong.blocked) {
                    emitGenerationPingPong(explorer, guard.activity, pingPong);
                    long waitMillis = Math.min(1500L, Math.max((long)config.throttleMillis, pingPong.remainingMillis));
                    Thread.sleep(waitMillis);
                    continue;
                }
                long entryRemaining = isEntryActivity(guard.activity, config.packageName)
                        ? recovery.entryWaitRemaining(exhaustedAt) : -1L;
                if (entryRemaining >= 0L) {
                    if (entryRemaining > 0L) {
                        explorer.emit("entry_wait", guard.activity, ",\"remainingMillis\":" + entryRemaining +
                                ",\"launchGeneration\":" + recovery.launchGeneration);
                        Thread.sleep(config.throttleMillis);
                        continue;
                    }
                    if (!withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) break;
                    decision = specialHandler.relaunchTarget(guard.activity, "exploration", "entry-idle", "entry_activity_idle");
                    if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                    explorationCycle++;
                    specialHandler = SpecialHandler.succeeding(specialHandler, config, input);
                    explorer.emit("exploration_cycle_restarted", guard.activity,
                            ",\"cycle\":" + explorationCycle + ",\"events\":" + count +
                            ",\"coldStartsWithoutProgress\":" + recovery.coldStartsWithoutProgress + ",\"historyMode\":\"entry\"");
                    continue;
                }
                boolean madeProgress = recovery.confirmedProgress > cycleStartedAtProgress;
                noProgressCycles = madeProgress ? 0 : noProgressCycles + 1;
                long restartDelay = exhaustedRestartDelayMillis(noProgressCycles, config.throttleMillis);
                boolean pingPongConfirmed = generationPingPongGuard.isConfirmed();
                boolean hardRecovery = pingPong.hardRecovery ||
                        pingPongConfirmed && generationPingPongGuard.shouldHardRecovery(exhaustedAt);
                boolean taskRoot = recovery.isTaskRoot(guard.activity, explorer.observedSemanticId);
                boolean knownFrontier = explorer.hasKnownFrontier();
                explorer.emit("exploration_cycle_exhausted", guard.activity,
                        ",\"cycle\":" + explorationCycle + ",\"events\":" + count +
                        ",\"madeProgress\":" + madeProgress + ",\"restartDelayMillis\":" + restartDelay +
                        ",\"confirmedProgress\":" + recovery.confirmedProgress + ",\"verifiedTaskRoot\":" + taskRoot +
                        ",\"knownFrontier\":" + knownFrontier +
                        ",\"pingPongConfirmed\":" + pingPongConfirmed + ",\"hardRecovery\":" + hardRecovery);
                String terminal = recovery.rootExhaustionState(taskRoot, knownFrontier);
                if (!terminal.isEmpty()) { finishState = terminal; break; }
                if (pingPongConfirmed && !hardRecovery) {
                    Thread.sleep(Math.min(restartDelay, (long)config.throttleMillis));
                    explorer = softGenerationRefresh(explorer, guard.activity, explorationCycle, count, true);
                    explorationCycle++;
                    cycleStartedAtProgress = recovery.confirmedProgress;
                    cycleHadHierarchyExecution = false;
                    specialHandler = SpecialHandler.succeeding(specialHandler, config, input);
                    continue;
                }
                if (System.currentTimeMillis() + restartDelay >= end || stop.exists()) break;
                Thread.sleep(restartDelay);
                if (!withinExecutionBudget(System.currentTimeMillis(), end, stop.exists())) break;
                boolean recoveryGeneration = hardRecovery || taskRoot || noProgressCycles >= 2;
                boolean exhaustionLeftByBack = false;
                if (recoveryGeneration) {
                    String relaunchReason = taskRoot ? "root_frontier_unreachable"
                            : hardRecovery ? "pingpong_confirmed_stall" : "consecutive_no_progress_cycles";
                    decision = specialHandler.relaunchTarget(guard.activity, "exploration", "cycle-no-progress", relaunchReason);
                    if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                    renderContextQuarantine.clearOnHardRecovery();
                } else {
                    exhaustionLeftByBack = true;
                    input.key("KEYCODE_BACK");
                    Thread.sleep(Math.max(300, config.throttleMillis));
                    input.wakeAndDismissKeyguard();
                }
                explorationCycle++;
                cycleStartedAtProgress = recovery.confirmedProgress;
                cycleHadHierarchyExecution = false;
                specialHandler = SpecialHandler.succeeding(specialHandler, config, input);
                if (exhaustionLeftByBack) specialHandler.noteExhaustionBack(guard.activity, explorer.observedSemanticId);
                if (exhaustionLeftByBack) {
                    NodeExplorer nextExplorer = new NodeExplorer(config, input);
                    nextExplorer.inheritHistory(explorer);
                    explorer = nextExplorer;
                    initialSettleUntil = 0L;
                }
                explorer.emit("exploration_cycle_restarted", guard.activity,
                        ",\"cycle\":" + explorationCycle + ",\"events\":" + count +
                        ",\"consecutiveNoProgressCycles\":" + noProgressCycles +
                        ",\"historyMode\":\"" + (recoveryGeneration ? "recovery" : "inherit") + "\"" +
                        (hardRecovery ? ",\"reason\":\"pingpong_confirmed_stall\"" : ""));
                continue;
            }
            if (explorationResult == NodeExplorer.ActResult.ERROR) {
                RenderSceneProbe.Signal renderSignal = explorer.renderSignal();
                SafeTouchRegion safeTouchRegion = input.safeTouchRegion(observedHierarchy);
                if (safeTouchRegion == null) {
                    explorer.emit("coordinate_fallback_suppressed", guard.activity, ",\"reason\":\"display_geometry_unavailable\"");
                    Thread.sleep(config.throttleMillis);
                    continue;
                }
                CoordinateFallbackController.Attempt fallback = fallbackController.begin(renderSignal);
                explorer.emit("fallback_action", guard.activity,
                        ",\"attempt\":" + fallback.number + ",\"limit\":" + CoordinateFallbackController.MAX_BOUNDED_ATTEMPTS +
                        ",\"renderSignal\":\"" + renderSignal.wireName + "\",\"renderFallbackMode\":\"" + fallbackController.mode().wireName() +
                        "\",\"continuousRender\":" + fallback.continuous + ",\"feedbackDowngraded\":" + fallback.downgraded);
                if (!fallback.allowed) {
                    decision = specialHandler.relaunchTarget(guard.activity, "hierarchy", "hierarchy|fallback", "fallback_attempts_exhausted");
                    if (decision.startsWith("stop:")) { finishState = decision.substring(5); break; }
                    NodeExplorer nextExplorer = new NodeExplorer(config, input);
                    nextExplorer.inheritHistory(explorer);
                    explorer = nextExplorer;
                    fallbackController.reset();
                    Thread.sleep(Math.max(300, config.throttleMillis));
                    continue;
                }
                if (specialHandler.suppressRandom) {
                    input.key("KEYCODE_BACK");
                    specialHandler.emit("special_back", guard.activity, "paywall", "explore", "");
                    count++;
                    Thread.sleep(config.throttleMillis);
                    continue;
                }
                String renderContextKey = guard.activity + "|" + renderSignal.wireName;
                long coordinateElapsed = CoordinateActionEvidence.elapsedRealtimeMillis();
                CoordinateFallbackController.Gesture gesture = fallbackController.choose(random, safeTouchRegion, fallback.continuous,
                        guard.activity, renderSignal);
                if (gesture.type == CoordinateFallbackController.GestureType.TAP &&
                        !renderContextQuarantine.allowsTap(renderContextKey, coordinateElapsed)) {
                    explorer.emit("render_context_quarantine", guard.activity,
                            ",\"contextKey\":\"" + Guard.escape(renderContextKey) + "\",\"gesture\":\"tap_blocked\"" +
                            ",\"level\":\"" + renderContextQuarantine.status(renderContextKey, coordinateElapsed).level.name().toLowerCase(Locale.ROOT) + "\"");
                    gesture = new CoordinateFallbackController.Gesture(CoordinateFallbackController.GestureType.BACK);
                } else if (gesture.type == CoordinateFallbackController.GestureType.SWIPE &&
                        !renderContextQuarantine.allowsSwipe(renderContextKey, coordinateElapsed)) {
                    gesture = new CoordinateFallbackController.Gesture(CoordinateFallbackController.GestureType.BACK);
                }
                if (gesture.type!=CoordinateFallbackController.GestureType.BACK) {
                    int[] points=gesture.coordinates;
                    int endX=points.length==2?points[0]:points[2], endY=points.length==2?points[1]:points[3];
                    try {
                        input.confirmTouch(guard.activity, observedHierarchy, null, points[0],points[1],endX,endY);
                    } catch (ShellInput.TouchChanged changed) {
                        explorer.emit("coordinate_fallback_suppressed", guard.activity, ",\"reason\":\"window_touch_unconfirmed\"");
                        Thread.sleep(config.throttleMillis);
                        continue;
                    }
                    if (input.exclusions.blocks(points[0],points[1],endX,endY)) {
                        explorer.emit("coordinate_fallback_suppressed",guard.activity,",\"reason\":\"blocked_control\"");
                        Thread.sleep(config.throttleMillis);
                        continue;
                    }
                }
                long coordinateStartedAt = coordinateElapsed;
                if (gesture.type == CoordinateFallbackController.GestureType.TAP) {
                    input.tap(gesture.coordinates[0], gesture.coordinates[1]);
                    emit(explorer, coordinateEvidence.begin(gesture, safeTouchRegion, guard.activity, renderSignal,
                            fallbackController.mode(), coordinateStartedAt));
                } else if (gesture.type == CoordinateFallbackController.GestureType.SWIPE) {
                    input.swipe(gesture.coordinates[0], gesture.coordinates[1], gesture.coordinates[2], gesture.coordinates[3]);
                    emit(explorer, coordinateEvidence.begin(gesture, safeTouchRegion, guard.activity, renderSignal,
                            fallbackController.mode(), coordinateStartedAt));
                } else {
                    input.key("KEYCODE_BACK");
                    explorer.emit("fallback_back", guard.activity, ",\"renderSignal\":\"" + renderSignal.wireName + "\"");
                }
                count++;
            } else if (explorationResult == NodeExplorer.ActResult.EXECUTED) {
                fallbackController.reset();
                cycleHadHierarchyExecution = true;
                generationPingPongGuard.noteExplorationProgress(explorer.lastSemanticScene(),
                        CoordinateActionEvidence.elapsedRealtimeMillis());
                count++;
            }
            Thread.sleep(config.throttleMillis);
        }
        } catch (ShellInput.ScreenOff stopped) {
            finishState = "screen_off";
        }
        emit(explorer, coordinateEvidence.finish(guard.activity, CoordinateActionEvidence.elapsedRealtimeMillis()));
        log(input.screenOffObserved ? "screen_off" : (stop.exists() ? "stopped" : finishState), config, count);
    }

    private static void emit(NodeExplorer explorer, CoordinateActionEvidence.Event event) {
        if (event != null) explorer.emit(event.state, event.activity, event.extra);
    }

    private static void emit(NodeExplorer explorer, List<CoordinateActionEvidence.Event> events) {
        if (events == null) return;
        for (CoordinateActionEvidence.Event event : events) emit(explorer, event);
    }

    private static void emitCoordinateOutcome(NodeExplorer explorer, CoordinateFallbackController controller,
                                              RenderContextQuarantine quarantine, CoordinateActionEvidence.Event event) {
        emit(explorer, event);
        CoordinateFallbackController.Feedback feedback = controller.observe(event);
        if (feedback == null) return;
        if ("external".equals(event.outcome) && !feedback.contextKey.isEmpty()) {
            RenderContextQuarantine.Status status = quarantine.onExternal(feedback.contextKey,
                    CoordinateActionEvidence.elapsedRealtimeMillis());
            explorer.emit("render_context_quarantine", event.activity,
                    ",\"contextKey\":\"" + Guard.escape(feedback.contextKey) + "\",\"level\":\"" +
                            status.level.name().toLowerCase(Locale.ROOT) + "\",\"externalResults\":" + feedback.externalResults +
                            ",\"tapBlockedUntilMillis\":" + status.tapBlockedUntilMillis);
        }
        if (feedback.zoneNewlyBlocked) {
            explorer.emit("coordinate_zone_blocked", event.activity,
                    ",\"zone\":\"" + Guard.escape(feedback.zone) + "\",\"contextKey\":\"" + Guard.escape(feedback.contextKey) +
                    "\",\"reason\":\"external_transition\"" +
                    ",\"externalResults\":" + feedback.externalResults);
        }
        if (feedback.downgradedNow) {
            explorer.emit("render_fallback_downgraded", event.activity,
                    ",\"from\":\"continuous\",\"to\":\"bounded\",\"reason\":\"external_transition_limit\"" +
                    ",\"externalResults\":" + feedback.externalResults +
                    ",\"limit\":" + CoordinateFallbackController.MAX_EXTERNAL_BEFORE_DOWNGRADE);
        }
    }

    private static NodeExplorer softGenerationRefresh(NodeExplorer explorer, String activity, int cycle, long events,
                                                      boolean pingPongConfirmed) {
        NodeExplorer nextExplorer = new NodeExplorer(explorer.config, explorer.input);
        nextExplorer.inheritSoftRefresh(explorer, explorer.lastSemanticScene());
        nextExplorer.emit("exploration_cycle_refreshed", activity,
                ",\"cycle\":" + (cycle + 1) + ",\"events\":" + events +
                ",\"historyMode\":\"soft\",\"pingPongConfirmed\":" + pingPongConfirmed);
        return nextExplorer;
    }

    private static void emitGenerationPingPong(NodeExplorer explorer, String activity,
                                                GenerationPingPongGuard.Decision decision) {
        if (!decision.report) return;
        explorer.emit(decision.entered ? "generation_pingpong_blocked" : "generation_pingpong_wait",
                activity, ",\"streak\":" + decision.streak + ",\"level\":" + decision.level +
                        ",\"holdMillis\":" + decision.holdMillis +
                        ",\"remainingMillis\":" + decision.remainingMillis +
                        ",\"reason\":\"coordinate_target_immediate_exhaustion\"");
    }

    static long exhaustedRestartDelayMillis(int consecutiveNoProgressCycles, int throttleMillis) {
        long multiplier = Math.max(1, consecutiveNoProgressCycles);
        long delay = Math.max(EXHAUSTED_RESTART_MIN_DELAY_MILLIS, (long)Math.max(1, throttleMillis) * multiplier);
        return Math.min(EXHAUSTED_RESTART_MAX_DELAY_MILLIS, delay);
    }

    static boolean isGenerationPingPongCandidate(CoordinateFallbackController.Mode mode,
                                                   boolean hasRecentCoordinateTarget,
                                                   boolean cycleHadHierarchyExecution) {
        return mode == CoordinateFallbackController.Mode.CONTINUOUS
                && hasRecentCoordinateTarget
                && !cycleHadHierarchyExecution;
    }

    static boolean withinExecutionBudget(long nowMillis, long deadlineMillis, boolean stopRequested) {
        return !stopRequested && nowMillis < deadlineMillis;
    }

    static boolean systemHandoff(String activity) {
        String pkg = SpecialHandler.activityPackage(activity);
        String name = SafetyActionPolicy.activitySimpleName(activity);
        return ("android".equals(pkg) || "com.android.intentresolver".equals(pkg) || "com.google.android.intentresolver".equals(pkg))
                && ("chooseractivity".equals(name) || "resolveractivity".equals(name));
    }

    static boolean isHandoffActivity(String activity, String xml) {
        if (systemHandoff(activity)) return true;
        String name = SafetyActionPolicy.activitySimpleName(activity);
        if (!(name.endsWith("shareactivity") || name.endsWith("sharesheetactivity") || name.endsWith("chooseractivity")
                || name.endsWith("resolveractivity") || name.endsWith("sendintentactivity"))) return false;
        String pkg = SpecialHandler.activityPackage(activity);
        Matcher tags = NodeExplorer.NODE_TAG.matcher(InteractiveWindows.forInput(xml));
        while (tags.find()) {
            if (tags.group().startsWith("</")) continue;
            Map<String,String> attrs = NodeExplorer.Node.attributes(tags.group());
            if (!pkg.equals(attrs.get("package")) || "false".equals(attrs.get("visible-to-user"))) continue;
            for (String field : new String[]{"text","content-desc"}) {
                String label = attrs.getOrDefault(field,"").trim().toLowerCase(Locale.ROOT);
                if (HANDOFF_LABELS.contains(label)) return true;
            }
        }
        return false;
    }

    static String handoffRecovery(String activity, String xml, String quietActivity, long now, long quietUntil) {
        if (!isHandoffActivity(activity, xml)) return "";
        if (activity.equals(quietActivity) && now < quietUntil) return "wait";
        return "back";
    }

    static boolean isEntryActivity(String activity, String targetPackage) {
        if (activity == null || targetPackage == null || targetPackage.isEmpty() || !activity.startsWith(targetPackage + "/")) return false;
        String name = SafetyActionPolicy.activitySimpleName(activity);
        if (name.contains("launcher")) return false;
        return name.contains("splash") || name.contains("startup") || name.contains("launch")
                || name.contains("loading") || name.contains("routing");
    }

    static void longRunSelfTest() throws Exception {
        verifyRecoveryBudget();
        SpecialHandler exhausted = new SpecialHandler(null, null);
        exhausted.noteExhaustionBack("activity", "first");
        exhausted.observeAfterExhaustionBack("first", false);
        if (!exhausted.exhaustionBackPending) throw new AssertionError("a stationary page lost its pending return");
        exhausted.observeAfterExhaustionBack("second", false);
        if (exhausted.exhaustionBackPending) throw new AssertionError("a new page kept a previous return");
        String controller = "com.android.permissioncontroller";
        String grant = controller + "/.permission.ui.GrantPermissionsActivity";
        String details = "com.miui.securitycenter/com.miui.appmanager.ApplicationsDetailsActivity";
        if (!"external_package".equals(SpecialHandler.classifyEvidence("test.target", details, "Permissions App info Allow notifications")))
            throw new AssertionError("a controller's application-details page was classified as a permission request");
        if (!"permission".equals(SpecialHandler.classifyEvidence("test.target", grant, "")) ||
                !"permission".equals(SpecialHandler.classifyEvidence("test.target", controller + "/.Dialog",
                        ":id/permission_allow_foreground_only_button :id/permission_deny_button")))
            throw new AssertionError("a runtime permission request lost its handling");
        String button = "<node enabled=\"true\" clickable=\"true\" bounds=\"[0,0][150,100]\" ";
        NodeExplorer.Node deny = NodeExplorer.Node.parse(button + "text=\"Don't allow\"/>");
        NodeExplorer.Node denyChinese = NodeExplorer.Node.parse(button + "text=\"不允许\"/>");
        NodeExplorer.Node allow = NodeExplorer.Node.parse(button + "text=\"允许\"/>");
        NodeExplorer.Node localized = NodeExplorer.Node.parse(button + "text=\"Autoriser\" resource-id=\"android:id/permission_allow_button\"/>");
        if (SpecialHandler.findPermissionAllow(Arrays.asList(deny, denyChinese)) != null ||
                SpecialHandler.findPermissionAllow(Arrays.asList(deny, denyChinese, allow)) != allow ||
                SpecialHandler.findPermissionAllow(Arrays.asList(allow, localized)) != localized)
            throw new AssertionError("permission choice must match explicit grants across languages");
        if (!isEntryActivity("com.example/.RoutingActivity", "com.example")
                || !isEntryActivity("com.example/.SplashActivity", "com.example")
                || !isEntryActivity("com.example/.LaunchActivity", "com.example"))
            throw new AssertionError("route and splash pages must wait before relaunch");
        if (isEntryActivity("com.android.launcher/.Launcher", "com.example")
                || isEntryActivity("com.example/.MainActivity", "com.example")
                || isEntryActivity("com.example/.LauncherActivity", "com.example")
                || isEntryActivity("com.example.launch/.MainActivity", "com.example.launch")
                || isEntryActivity("com.example/.startup.ui.VipPaywallActivity", "com.example")
                || isEntryActivity("com.example/com.google.android.gms.ads.AdActivity", "com.example"))
            throw new AssertionError("home, ordinary, and ad playback pages must not use the entry hold");
        if (!SpecialHandler.keepsExhaustionBack("com.example/.MainActivity", "com.example/.MainActivity", 1_000L, 9_000L)
                || !SpecialHandler.keepsExhaustionBack("com.example/.MainActivity", "", 1_000L, 9_000L)
                || SpecialHandler.keepsExhaustionBack("com.example/.MainActivity", "com.example/.ListActivity", 1_000L, 9_000L)
                || SpecialHandler.keepsExhaustionBack("com.example/.MainActivity", "com.example/.MainActivity", 9_000L, 9_000L))
            throw new AssertionError("an exhaustion return kept the cold start after the page stayed or changed");
        String[] systemLaunchers = {
                "com.android.launcher/com.android.launcher.Launcher",
                "com.android.launcher3/com.android.launcher3.uioverrides.QuickstepLauncher",
                "com.google.android.apps.nexuslauncher/com.google.android.apps.nexuslauncher.NexusLauncherActivity",
                "com.sec.android.app.launcher/com.sec.android.app.launcher.activities.LauncherActivity",
                "com.miui.home/com.miui.home.launcher.Launcher",
                "com.mi.android.globallauncher/com.miui.home.launcher.Launcher",
                "com.huawei.android.launcher/com.huawei.android.launcher.unihome.UniHomeLauncher",
                "com.hihonor.android.launcher/com.hihonor.android.launcher.unihome.UniHomeLauncher",
                "com.oppo.launcher/com.oppo.launcher.Launcher",
                "net.oneplus.launcher/net.oneplus.launcher.Launcher",
                "com.bbk.launcher2/com.bbk.launcher2.Launcher",
                "com.vivo.launcher/com.vivo.launcher.Launcher",
                "com.transsion.hilauncher/com.android.launcher3.Launcher",
                "com.transsion.XOSLauncher/com.android.launcher3.Launcher",
                "com.transsion.itel.launcher/com.android.launcher3.Launcher",
                "com.motorola.launcher3/com.motorola.launcher3.Launcher",
                "com.nothing.launcher/com.nothing.launcher.Launcher",
                "com.lge.launcher3/com.lge.launcher3.Launcher",
                "com.asus.launcher/com.asus.launcher.Launcher",
                "com.sonymobile.home/com.sonymobile.home.HomeActivity",
                "com.sonyericsson.home/com.sonyericsson.home.HomeActivity",
                "com.htc.launcher/com.htc.launcher.Launcher",
                "com.meizu.flyme.launcher/com.meizu.flyme.launcher.Launcher",
                "cn.nubia.launcher/cn.nubia.launcher.Launcher",
                "com.zte.mifavor.launcher/com.zte.mifavor.launcher.Launcher",
                "com.zui.launcher/com.zui.launcher.Launcher",
                "com.lenovo.launcher/com.lenovo.launcher.Launcher",
                "com.smartisanos.launcher/com.smartisanos.launcher.Launcher",
                "com.blackshark.launcher/com.blackshark.launcher.Launcher",
                "com.example/.LauncherActivity",
                "com.example/.QuickstepLauncher",
                "com.example/.HomeActivity"
        };
        for (String surface : systemLaunchers) {
            int slash = surface.indexOf('/');
            String pkg = slash > 0 ? surface.substring(0, slash) : surface;
            if (!SpecialHandler.isLauncherSurface(pkg, surface))
                throw new AssertionError("system launcher was not recognized: " + surface);
        }
        for (String pkg : SpecialHandler.SYSTEM_LAUNCHER_PACKAGES) {
            if (!SpecialHandler.isLauncherSurface(pkg, pkg + "/.Launcher"))
                throw new AssertionError("system launcher package was not recognized: " + pkg);
        }
        String[] ordinarySurfaces = {
                "com.example/.MainActivity",
                "com.example.share/.ListActivity",
                "com.example.launcher.settings/.MainActivity",
                "com.example.launcherhelper/.MainActivity",
                "com.example/.MyLauncherActivity",
                "com.example/.ChooserActivityLauncher"
        };
        for (String surface : ordinarySurfaces) {
            int slash = surface.indexOf('/');
            String pkg = slash > 0 ? surface.substring(0, slash) : surface;
            if (SpecialHandler.isLauncherSurface(pkg, surface))
                throw new AssertionError("launcher recognition leaked onto an ordinary page: " + surface);
        }
        if (!SpecialHandler.coldStartAfterExhaustionBack(true, true)
                || SpecialHandler.coldStartAfterExhaustionBack(false, true)
                || SpecialHandler.coldStartAfterExhaustionBack(true, false))
            throw new AssertionError("leaving an exhausted page for the launcher resumed the same task");
        String shareSheet = "<node package=\"com.example\" visible-to-user=\"true\" text=\"Share with\"/>";
        if (!isHandoffActivity("com.example/.ShareActivity", shareSheet)
                || !isHandoffActivity("android/com.android.internal.app.ChooserActivity", "")
                || isHandoffActivity("com.example/.SharedPreferencesEditorActivity", shareSheet)
                || isHandoffActivity("com.example/.ShareActivity", shareSheet.replace("true","false"))
                || isHandoffActivity("com.example.share/.MainActivity", shareSheet)
                || isHandoffActivity("com.example/com.google.android.gms.ads.AdActivity", shareSheet))
            throw new AssertionError("handoff recognition leaked onto ordinary or ad playback pages");
        if (!"".equals(handoffRecovery("com.example/.ChooserActivityLauncher", "", "", 1_000L, 0L))
                || !"back".equals(handoffRecovery("com.example/.ShareActivity", shareSheet, "", 1_000L, 0L))
                || !"wait".equals(handoffRecovery("com.example/.ShareActivity", shareSheet, "com.example/.ShareActivity", 1_010L, 61_000L))
                || !"back".equals(handoffRecovery("com.example/.ShareActivity", shareSheet, "com.example/.ShareActivity", 62_000L, 61_000L)))
            throw new AssertionError("handoff cooldown bounced or relaunched");
        AdaptiveScheduler scheduler = new AdaptiveScheduler(1);
        NodeExplorer.Node node = NodeExplorer.Node.parse("<node text=\"Refresh\" class=\"android.widget.ImageView\" resource-id=\"com.example:id/refresh\" enabled=\"true\" visible-to-user=\"true\" password=\"false\" clickable=\"true\" bounds=\"[0,0][10,10]\" />");
        NodeExplorer.Action refresh = new NodeExplorer.Action("tap", node);
        NodeExplorer.Action other = new NodeExplorer.Action("tap", node, "", "", "tap|other");
        for (int attempt = 0; attempt < AdaptiveScheduler.MAX_DIRECT_ATTEMPTS_PER_ACTIVITY; attempt++) {
            if (!scheduler.eligible("com.example/.ListActivity", refresh)) throw new AssertionError("stable action was exhausted before its attempt budget");
            scheduler.recordExecuted("com.example/.ListActivity", refresh);
        }
        if (scheduler.eligible("com.example/.ListActivity", refresh)) throw new AssertionError("the same action became eligible again on a new scene");
        if (!scheduler.eligible("com.example/.ListActivity", other)) throw new AssertionError("a different action was blocked with the cooled action");
        if (!withinExecutionBudget(999L, 1000L, false)
                || withinExecutionBudget(1000L, 1000L, false)
                || withinExecutionBudget(999L, 1000L, true))
            throw new AssertionError("execution crossed its time or stop budget");
        if (exhaustedRestartDelayMillis(0, 300) != 1000L) throw new AssertionError("minimum exhausted restart delay");
        if (exhaustedRestartDelayMillis(4, 300) != 1200L) throw new AssertionError("progressive exhausted restart delay");
        if (exhaustedRestartDelayMillis(100, 300) != 1500L) throw new AssertionError("maximum exhausted restart delay");
        if (!isGenerationPingPongCandidate(CoordinateFallbackController.Mode.CONTINUOUS, true, false))
            throw new AssertionError("continuous coordinate exhaustion was not eligible for generation guard");
        if (isGenerationPingPongCandidate(CoordinateFallbackController.Mode.BOUNDED, true, false)
                || isGenerationPingPongCandidate(CoordinateFallbackController.Mode.OFF, true, false)
                || isGenerationPingPongCandidate(CoordinateFallbackController.Mode.CONTINUOUS, false, false)
                || isGenerationPingPongCandidate(CoordinateFallbackController.Mode.CONTINUOUS, true, true))
            throw new AssertionError("generation guard leaked outside continuous coordinate-only exhaustion");
        Config config = new Config();
        config.packageName = "com.example.app";
        SpecialHandler handler = new SpecialHandler(config, new ShellInput());
        handler.attempts.put("external|com.android.vending", 3);
        handler.preflight("com.example.app/.MainActivity");
        if (handler.attempts.containsKey("external|com.android.vending")) throw new AssertionError("external recovery budget was not reset");
        String unavailableAd = handler.handle("com.example.app/com.google.android.gms.ads.AdActivity", "");
        if (!"skip".equals(unavailableAd) || !handler.suppressRandom)
            throw new AssertionError("unavailable ad hierarchy did not suppress random input");
        if (!SpecialHandler.containsAny(" order info pay now card ", SpecialHandler.TARGET_PURCHASE_CONFIRMATION_MARKERS)) throw new AssertionError("target-owned final purchase confirmation was not recognized");
        config.activityMode = "blocklist";
        config.activities.add(".TemporaryActivity");
        config.blockedControls.add("skip-me");
        Config nextRun = new Config();
        if (!"none".equals(nextRun.activityMode) || !nextRun.activities.isEmpty() || !nextRun.blockedControls.isEmpty())
            throw new AssertionError("advanced rules leaked into a later Runner session");
        NodeExplorer.Node candidate = NodeExplorer.Node.parse("<node text=\"skip-me\" enabled=\"true\" visible-to-user=\"true\" password=\"false\" bounds=\"[0,0][100,100]\" />");
        if (candidate == null || candidate.eligible(config.blockedControls) || !candidate.eligible(Collections.<String>emptyList()))
            throw new AssertionError("control skip rule was not scoped to the matching candidate");
        if (SpecialHandler.adAttemptKey(7, "com.example/.Ad", "close_ready").equals(SpecialHandler.adAttemptKey(7, "com.example/.Ad", "confirm_exit")))
            throw new AssertionError("ad phases shared a retry budget");
        handler.adEncounter = 7;
        handler.adActive = true;
        handler.attempts.put(SpecialHandler.adAttemptKey(7, "com.example/.Ad", "confirm_exit"), 3);
        handler.attemptAt.put(SpecialHandler.adAttemptKey(7, "com.example/.Ad", "confirm_exit"), 1L);
        handler.adWaitStarted.put("com.example/.Ad", 1L);
        handler.resetAdRecoveryState();
        if (handler.adActive || !handler.attempts.isEmpty() || !handler.attemptAt.isEmpty() || !handler.adWaitStarted.isEmpty())
            throw new AssertionError("ad recovery state was not reset after relaunch");
    }

    private static NodeExplorer explorerAfterLaunch(NodeExplorer previous, ExplorationRecovery recovery, int observedLaunch) {
        if (observedLaunch == recovery.launchGeneration) return previous;
        NodeExplorer next = new NodeExplorer(previous.config, previous.input);
        next.inheritRecoveryHistory(previous);
        next.emit("cold_start_budget_refreshed", "", ",\"launchGeneration\":" + recovery.launchGeneration
                + ",\"coldStartsWithoutProgress\":" + recovery.coldStartsWithoutProgress
                + ",\"confirmedProgress\":" + recovery.confirmedProgress);
        return next;
    }

    private static void verifyRecoveryBudget() throws Exception {
        Config config = new Config();
        config.packageName = "sample.target";
        String root = "sample.target/.Main";
        String entry = "sample.target/.Splash";
        String launcher = "com.android.launcher3/.Launcher";
        int[] coldStarts = {0};
        ShellInput input = new ShellInput() {
            @Override void wakeAndDismissKeyguard() {}
            @Override void run(String... command) {
                if (!Arrays.equals(command, new String[]{"am", "force-stop", config.packageName}))
                    throw new AssertionError("unexpected recovery command: " + Arrays.toString(command));
                coldStarts[0]++;
            }
            @Override String launchApp(String target, boolean resetTask) { return entry; }
        };
        SpecialHandler handler = new SpecialHandler(config, input);
        ExplorationRecovery recovery = handler.recovery;
        if (recovery.entryWaitRemaining(1_000L) != 30_000L || recovery.entryWaitRemaining(20_000L) != 11_000L)
            throw new AssertionError("polling extended the same launch's entry wait");
        recovery.leaveEntry();
        if (recovery.entryWaitRemaining(100_000L) >= 0L)
            throw new AssertionError("ordinary navigation reopened the launch wait");

        NodeExplorer explorer = new NodeExplorer(config, input);
        NodeExplorer.Action tap = new NodeExplorer.Action("tap", null, "", "", "test-control");
        int observedLaunch = recovery.launchGeneration;
        for (int i = 0; i < AdaptiveScheduler.MAX_DIRECT_ATTEMPTS_PER_ACTIVITY; i++)
            explorer.scheduler.recordExecuted(root, tap);
        explorer.blockedEdges.add("blocked-edge");
        if (explorer.scheduler.eligible(root, tap)) throw new AssertionError("expected exhausted direct action");
        handler.noteExhaustionBack(root, "semantic-root");
        handler = SpecialHandler.succeeding(handler, config, input);
        if (!"skip".equals(handler.preflight(launcher)) || coldStarts[0] != 1 ||
                !recovery.isTaskRoot(root, "semantic-root") || recovery.isTaskRoot(root, "detail"))
            throw new AssertionError("exhaustion BACK did not verify its source root on launcher landing");
        if (recovery.entryWaitRemaining(100_000L) != 30_000L || recovery.entryWaitRemaining(130_000L) != 0L)
            throw new AssertionError("the recovered launch did not get its full wait");
        explorer = explorerAfterLaunch(explorer, recovery, observedLaunch);
        observedLaunch = recovery.launchGeneration;
        if (!explorer.scheduler.eligible(root, tap) || !explorer.blockedEdges.contains("blocked-edge"))
            throw new AssertionError("launcher recovery did not renew ordinary attempts and retain blocked edges");
        explorer.scheduler.recordExecuted(root, tap);
        if (explorerAfterLaunch(explorer, recovery, observedLaunch) != explorer || explorer.scheduler.attempts(root, tap) != 1)
            throw new AssertionError("launcher recovery renewed attempts twice");
        if (!"skip".equals(handler.relaunchTarget(entry, "exploration", "entry-idle", "entry_activity_idle")) ||
                recovery.entryWaitRemaining(132_000L) != 30_000L)
            throw new AssertionError("two launches of the same entry shared a deadline");
        explorer = explorerAfterLaunch(explorer, recovery, observedLaunch);
        if (explorer.scheduler.attempts(root, tap) != 0 || explorerAfterLaunch(explorer, recovery, recovery.launchGeneration) != explorer)
            throw new AssertionError("explicit entry relaunch did not renew attempts exactly once");

        // Mix launcher callbacks and idle entry requests as in the terminal no-action run.
        for (int i = 2; i < 55; i++) {
            handler = SpecialHandler.succeeding(handler, config, input);
            handler.preflight(root);
            recovery.observeProgress(0);
            String decision;
            if (i % 3 == 0) {
                decision = handler.relaunchTarget(entry, "exploration", "entry-idle", "entry_activity_idle");
            } else {
                handler.noteExhaustionBack(root, "semantic-root");
                decision = handler.preflight(launcher);
            }
            if (!("stop:" + ExplorationRecovery.STALLED).equals(decision))
                throw new AssertionError("an empty recovery generation reopened the cold-start budget");
        }
        if (coldStarts[0] != 2 || !ExplorationRecovery.STALLED.equals(recovery.rootExhaustionState(true, false)))
            throw new AssertionError("empty exploration continued or reported verified coverage");
        recovery.observeProgress(1);
        if (!"graph_exhausted".equals(recovery.rootExhaustionState(true, false)) ||
                !recovery.rootExhaustionState(true, true).isEmpty() || !recovery.rootExhaustionState(false, false).isEmpty())
            throw new AssertionError("local exhaustion concealed another frontier");
        handler.relaunchTarget(root, "exploration", "cycle-stall", "root_frontier_unreachable");
        recovery.observeProgress(1);
        if (coldStarts[0] != 3 || recovery.coldStartsWithoutProgress != 1)
            throw new AssertionError("only fresh evidence should renew the cold-start budget");
    }

    private static void log(String state, Config config, long count) {
        String frontier = "graph_exhausted".equals(state) ? ",\"frontierVerified\":true" : "";
        System.out.println("{\"state\":\""+state+"\",\"windowRecoveryVersion\":1,\"navigationVersion\":1,\"requestId\":\""+Guard.escape(config.requestId)+"\",\"package\":\""+config.packageName+"\",\"seed\":"+config.seed+",\"events\":"+count+frontier+",\"time\":"+System.currentTimeMillis()+"}");
    }
}
