package com.openatx.xtest.nova.runner;

import java.util.HashSet;
import java.util.Set;

/** Recovery evidence shared by all explorer and special-handler generations of one run. */
final class ExplorationRecovery {
    static final int MAX_COLD_STARTS_WITHOUT_PROGRESS = 2;
    static final long ENTRY_WAIT_MILLIS = 30_000L;
    static final String STALLED = "exploration_stalled";
    final Set<String> taskRoots = new HashSet<>();
    long confirmedProgress;
    int coldStartsWithoutProgress;
    int launchGeneration = 1;
    private boolean entryOpen = true;
    private long entryDeadline = -1L;

    void observeProgress(long version) {
        if (version <= confirmedProgress) return;
        confirmedProgress = version;
        coldStartsWithoutProgress = 0;
    }

    boolean reserveColdStart() {
        if (coldStartsWithoutProgress >= MAX_COLD_STARTS_WITHOUT_PROGRESS) return false;
        coldStartsWithoutProgress++;
        return true;
    }

    void launched() {
        launchGeneration++;
        entryOpen = true;
        entryDeadline = -1L;
    }

    void leaveEntry() { entryOpen = false; }

    /** -1 means ordinary exploration, zero means this specific launch reached its deadline. */
    long entryWaitRemaining(long now) {
        if (!entryOpen) return -1L;
        if (entryDeadline < 0L) entryDeadline = now + ENTRY_WAIT_MILLIS;
        return Math.max(0L, entryDeadline - now);
    }

    void recordTaskRoot(String activity, String semantic) {
        if (!activity.isEmpty() && !semantic.isEmpty()) taskRoots.add(NodeExplorer.edgeKey(activity, semantic));
    }

    boolean isTaskRoot(String activity, String semantic) {
        return taskRoots.contains(NodeExplorer.edgeKey(activity, semantic));
    }

    String rootExhaustionState(boolean verifiedTaskRoot, boolean knownFrontier) {
        if (!verifiedTaskRoot || knownFrontier) return "";
        return confirmedProgress > 0 ? "graph_exhausted" : STALLED;
    }
}
