"""Score one cohort of Nova Go archives from normal launcher starts.

Pass the fixture launcher and fault Activity as full package/class components,
the expected crash stack marker, and one archive directory per seed.
"""
import argparse
import hashlib
import json
import re
import sys
from datetime import datetime
from pathlib import Path, PurePosixPath


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def timestamp(raw):
    return datetime.fromisoformat(raw.replace("Z", "+00:00"))


def full_name(component):
    package, name = component.split("/", 1)
    return package + "/" + (package + name if name.startswith(".") else name)


def read_evidence(directory):
    evidence = read_json(directory / "evidence.json")
    if evidence["schemaVersion"] != "xtest-nova-evidence/v1" or evidence.get("errors"):
        raise ValueError("invalid evidence index")
    state = read_json(directory / "state.json")
    if evidence["identity"] != state["identity"] or evidence["package"] != state["package"]:
        raise ValueError("mismatched archive identity")
    files = set()
    for item in evidence["items"]:
        relative = PurePosixPath(item["path"]).relative_to(state["artifactDir"])
        path = (directory / relative).resolve()
        if not path.is_relative_to(directory.resolve()) or relative in files:
            raise ValueError("invalid or duplicate evidence path")
        if path.stat().st_size != item["sizeBytes"] or hashlib.sha256(path.read_bytes()).hexdigest() != item["sha256"].lower():
            raise ValueError(f"evidence hash/size mismatch in {relative}")
        files.add(relative)
    for name in ("state.json", "graph.json", "receipts.json", "steps.json"):
        if PurePosixPath(name) not in files:
            raise ValueError(f"missing indexed {name}")
    return state, files


def score(directory, launcher, target, marker, kind, require_conditions):
    state, files = read_evidence(directory)
    config = state["config"]
    if state["running"] or not state.get("endedAt") or not config["execute"]:
        raise ValueError("session must be completed with inputs enabled")
    if config.get("activityMode", "none") != "none" or config.get("rules") or config.get("activities"):
        raise ValueError("directed exploration settings")
    device = None
    path = directory / "conditions.json"
    if require_conditions or path.is_file():
        recorded = read_json(path)
        if (recorded["requestId"] != state["requestId"] or recorded["versionCode"] != config.get("versionCode")
                or recorded["seed"] != config["seed"] or recorded["budgetSeconds"] != config["durationSeconds"]
                or full_name(recorded["launcher"]) != launcher):
            raise ValueError("run conditions differ from session evidence")
        if require_conditions or "deviceBuild" in recorded:
            device = {k: recorded[k] for k in ("serial", "deviceBuild", "fixtureSha256", "agentSha256", "startMode", "activityMemory")}
            if (device["startMode"] != "force_stop_main_launcher" or not device["serial"] or not device["deviceBuild"]
                    or not all(re.fullmatch("[0-9a-fA-F]{64}", device[k]) for k in ("fixtureSha256", "agentSha256"))):
                raise ValueError("incomplete run conditions")
    if state["package"] != launcher.split("/")[0] or state["package"] != target.split("/")[0] or launcher == target:
        raise ValueError("fixture checkpoints must describe separate target activities")
    graph = read_json(directory / "graph.json")
    activities = {s["fingerprint"]: s["activity"] for s in graph["states"] if s.get("activity")}
    receipts = {r["stepId"]: r for r in read_json(directory / "receipts.json")}
    steps = read_json(directory / "steps.json")
    # Only input edges observed in chronological order establish reachability.
    # Recovery landings and directly launched fault pages do not establish depth.
    if not steps or activities.get(steps[0]["from"]) != launcher:
        raise ValueError("first action did not originate on the launcher")
    depths = {launcher: 0}
    at_target = {}
    arrived = None
    for step in steps:
        r = receipts.get(step["stepId"], {})
        source = activities.get(step["from"])
        if (r.get("status") != "executed" or not step.get("observationId")
                or r.get("observationId") != step["observationId"] or r.get("sourceFingerprint") != step["from"]):
            continue
        if source == target and target in depths:
            at_target[step["stepId"]] = (step, r)
        dest = activities.get(step.get("destination"))
        if source not in depths or not dest or step.get("interruption") or step.get("action", {}).get("recovery"):
            continue
        if not dest.startswith(state["package"] + "/") or not step.get("destination") or r.get("settledFingerprint") != step["destination"]:
            continue
        depth = depths[source] + int(dest != source)
        depths[dest] = min(depths.get(dest, depth), depth)
        if dest == target and arrived is None:
            arrived = {"step": step["number"], "activityDepth": depth}
    hits = []
    events = {(e.get("stepId"), e.get("at")) for e in state.get("incidents", {}).get("navigationInterruptions", []) if e["kind"] == kind}
    start = timestamp(state["startedAt"])
    for manifest in sorted(f for f in files if f.name == "incident.json"):
        inc = read_json(directory / manifest)
        tap = inc.get("inFlightTap") or inc.get("lastTap") or {}
        key = tap.get("stepId")
        at = inc.get("time")
        if inc["kind"] != kind or not inc.get("fingerprint") or key not in at_target or (key, at) not in events:
            continue
        step, receipt = at_target[key]
        if (step.get("action", {}).get("type") != "tap" or full_name(tap["activity"]) != target
                or step.get("interruption", {}).get("at") != at or receipt.get("interruptedBy") != kind):
            continue
        seen_at = timestamp(at)
        if not timestamp(receipt["acceptedAt"]) <= seen_at <= timestamp(state["endedAt"]):
            continue
        log = manifest.parent / inc["log"]
        if log not in files:
            continue
        detail = (directory / log).read_text(encoding="utf-8", errors="replace")
        if kind == "java_crash":
            detail = detail.partition("Long Msg: ")[2].partition("\n\n")[0]
        if marker not in detail:
            continue
        hits.append({"step": step["number"], "signature": inc["fingerprint"], "seconds": round((seen_at-start).total_seconds(), 3)})
    hits.sort(key=lambda item: item["seconds"])
    return {"run": state["requestId"], "seed": config["seed"], "package": state["package"], "versionCode": config.get("versionCode"), "conditions": device,
            "budgetSeconds": config["durationSeconds"], "intervalMillis": config["intervalMillis"], "stopReason": state["stopReason"],
            "steps": len(steps), "firstArrival": arrived, "firstFault": hits[0] if hits else None,
            "outcome": "fault_detected" if hits else "reached_without_matching_fault" if arrived else "not_reached"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--launcher", required=True)
    parser.add_argument("--target", required=True)
    parser.add_argument("--marker", required=True)
    parser.add_argument("--kind", choices=("java_crash", "native_crash", "anr"), default="java_crash")
    parser.add_argument("--min-detected", type=int, default=1)
    parser.add_argument("--require-conditions", action="store_true",
                        help="require host-recorded device build, APK and Agent hashes and launcher start per run")
    parser.add_argument("archives", type=Path, nargs="+")
    args = parser.parse_args()
    if not args.marker.strip() or not 0 <= args.min_detected <= len(args.archives):
        parser.error("invalid stack marker or detection threshold")
    runs = [score(d, full_name(args.launcher), full_name(args.target), args.marker, args.kind, args.require_conditions) for d in args.archives]
    if (len({(r["versionCode"], r["budgetSeconds"], r["intervalMillis"], json.dumps(r["conditions"], sort_keys=True)) for r in runs}) != 1
            or len({r["seed"] for r in runs}) != len(runs)):
        parser.error("use distinct seeds of the same fixture version and budget per cohort")
    detected = sum(r["firstFault"] is not None for r in runs)
    print(json.dumps({"runs": runs, "reached": sum(r["firstArrival"] is not None for r in runs),
                      "detected": detected, "total": len(runs), "passed": detected >= args.min_detected}, indent=2))
    return int(detected < args.min_detected)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (KeyError, ValueError, OSError) as error:
        sys.exit(f"Invalid discovery evidence: {error}")
