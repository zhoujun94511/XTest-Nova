"""Count consecutive double-backdrop returns and executed replacements in a Nova Go archive.

An exposure is an executed ordinary entry tap or its recorded replacement.
--max-exposures N compares the first N exposures per entry across archives.
Window counts use the entry's dispatch time relative to the session start.
"""

import argparse
from bisect import bisect_left
from collections import Counter, defaultdict
from datetime import datetime
import json
from pathlib import Path


def timestamp(value):
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def ordinary_tap(action):
    return (action.get("type") == "tap" and not any(action.get(key)
            for key in ("recovery", "backtrack", "specialKind", "policy")))


def signature(action):
    label = " ".join((action.get("text") or action.get("description") or "").lower().split())
    return action.get("class", ""), action.get("resourceId", ""), label


def backdrop_point(action):
    if not ordinary_tap(action) or not action.get("id") or not action.get("class") or any(
            action.get(key) for key in ("text", "description")):
        return None
    bounds = action.get("bounds", {})
    if not all(k in bounds for k in ("Left", "Top", "Right", "Bottom")):
        return None
    left, top, right, bottom = (bounds[k] for k in ("Left", "Top", "Right", "Bottom"))
    x, y = action.get("x"), action.get("y")
    if x is None or y is None or not (left <= x < right and top <= y < bottom):
        return None
    return x == (left + right) // 2 and y == (top + bottom) // 2


def measure(steps, graph, receipts, state, max_exposures=None, window_seconds=1800):
    nodes = {s["fingerprint"]: (s.get("activity"), s.get("semantic")) for s in graph["states"]}
    journal = {r["stepId"]: r for r in receipts}
    if len(journal) != len(receipts) or len({s["stepId"] for s in steps}) != len(steps):
        raise ValueError("duplicate step or receipt identity in archive")
    breaks = sorted(timestamp(e["requestedAt"]) for e in state.get("recoveryActions", []) + state.get("relaunches", [])
                    if e.get("requestedAt") and e.get("status") != "skipped_budget")
    started = timestamp(state["startedAt"])

    def executed(s):
        r = journal.get(s["stepId"], {})
        return (r.get("status") == "executed" and s.get("observationId") and s.get("from")
                and r.get("observationId") == s["observationId"] and r.get("sourceFingerprint") == s["from"])

    def double_close(triple):
        if len(triple) != 3:
            return False
        a, b, c = triple
        # A stale observation can reserve a step number without sending input.
        # Missing, failed or executed attempts must still break the input chain.
        for before, after in ((a, b), (b, c)):
            owner, marker, _ = before["stepId"].rpartition(":step-")
            gap = after["number"] - before["number"] - 1
            if (not marker or not after["stepId"].startswith(owner + marker) or gap < 0 or gap > len(journal)
                    or any(journal.get(f"{owner}:step-{i:06d}", {}).get("status") != "rejected"
                           for i in range(before["number"] + 1, after["number"]))):
                return False
        for s in triple:
            if (not executed(s) or s.get("interruption") or not s.get("destination")
                    or journal[s["stepId"]].get("settledFingerprint") != s["destination"]):
                return False
        points = [nodes.get(s.get(k)) for s in triple for k in ("from", "destination")]
        if (not all(p and all(p) for p in points) or len({p[0] for p in points}) != 1
                or points[1] != points[2] or points[3] != points[4]
                or points[0] == points[1] or points[2] == points[3] or points[5] in (points[2], points[4])):
            return False
        first, second = b["action"], c["action"]
        if not (backdrop_point(first) is True and backdrop_point(second) is False
                and first["id"] == second["id"] and first["class"] == second["class"] and first["bounds"] == second["bounds"]
                and b.get("workEvidence") == c.get("workEvidence") == "repeated"):
            return False
        # Go ordinary node presses use a non-central point only for a verified exposed backdrop.
        lo = bisect_left(breaks, timestamp(a.get("dispatchedAt") or a["at"]))
        return lo == len(breaks) or breaks[lo] > timestamp(journal[c["stepId"]]["finishedAt"])

    groups = defaultdict(lambda: {"executedEntries": 0, "replacements": 0, "doubleCloses": 0, "doubleClosesAfterRejection": 0,
                                  "windows": defaultdict(Counter)})
    seen_controls = defaultdict(set)
    unresolved = 0
    for i, s in enumerate(steps):
        if not executed(s):
            continue
        activity, _ = nodes.get(s["from"], (None, None))
        if not activity:
            continue
        action = s["action"]
        events = []
        displaced = s.get("displacedPanelEntry")
        if displaced and displaced.get("actionId") != action["id"] and displaced.get("destinationSemantic"):
            keys = seen_controls[activity, displaced["actionId"]]
            if len(keys) == 1:
                events.append((next(iter(keys)), "replacements", False))
            else:
                unresolved += 1
        cls, resource, label = signature(action)
        if ordinary_tap(action) and (resource or label) and s.get("knownPathReplay") is False:
            key = (activity, cls, resource, label)
            seen_controls[activity, action["id"]].add(key)
            events.append((key, "executedEntries", double_close(steps[i:i+3])))
        for key, kind, closed in events:
            group = groups[key]
            if max_exposures is not None and group["executedEntries"] + group["replacements"] >= max_exposures:
                continue
            window = int((timestamp(s.get("dispatchedAt") or s["at"]) - started).total_seconds() // window_seconds)
            group[kind] += 1
            group["doubleCloses"] += int(closed)
            group["doubleClosesAfterRejection"] += int(closed and steps[i+2]["number"] != s["number"] + 2)
            bucket = group["windows"][window]
            bucket["exposures"] += 1
            bucket["doubleCloses"] += int(closed)
            bucket["replacements"] += int(kind == "replacements")

    rows = []
    for (activity, cls, resource, label), g in groups.items():
        n = g["executedEntries"] + g["replacements"]
        rows.append(dict(activity=activity, controlClass=cls, resourceId=resource, label=label, exposures=n,
                         doubleCloseRate=g["doubleCloses"]/n, replacementRate=g["replacements"]/n, **g))
    rows.sort(key=lambda x: (-x["doubleCloses"], -x["replacements"], -x["exposures"], x["activity"], x["label"]))
    return {"windowSeconds": window_seconds, "maxExposuresPerEntry": max_exposures,
            "unresolvedReplacementSignatures": unresolved, "entries": rows}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument("--max-exposures", type=int)
    parser.add_argument("--window-seconds", type=int, default=1800)
    args = parser.parse_args()
    if args.window_seconds <= 0 or (args.max_exposures is not None and args.max_exposures <= 0):
        parser.error("window length and exposure limit must be positive")
    data = [json.loads((args.archive / (f + ".json")).read_text(encoding="utf-8-sig"))
            for f in ("steps", "graph", "receipts", "state")]
    print(json.dumps(measure(*data, args.max_exposures, args.window_seconds)))


if __name__ == "__main__":
    main()
