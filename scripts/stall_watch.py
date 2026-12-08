# -*- coding: utf-8 -*-
"""Watch running exploration sessions and leave a stalled page.

The rules are about page role and motion, not any one application:
same foreground for a stretch with no new events, the same action repeating,
two pages alternating, an entry page that never becomes usable, or a
share/chooser/resolver handoff. Ad playback stays with the exploration ad handling
and is not treated as a stall. Recovery is one Back. That activity then stays quiet for 60 seconds, including
if the app opens it again. The quiet period does not relaunch and does not
block other controls, so a small app is not left with no path and a restart
loop. Entry pages are not force-stopped in a tight loop.
"""
import argparse
import json
import subprocess
import sys
import time
import urllib.request
from collections import deque
from pathlib import Path

ENTRY_MARKERS = ("splash", "startup", "launch", "loading", "routing")
HANDOFF_MARKERS = ("share", "chooser", "resolver", "sendintent")
AD_MARKERS = (
    "adactivity", ".ads.", "/ads.", "openadsdk", "adunit", "gms.ads", "facebook.ads",
    "applovin", "unity3d.services.ads", "ironsource", "inmobi.ads", "mbridge",
    "vungle.ads", "chartboost", "sigmob", "bigo.ads", "openalliance.ad",
    "systemadsolution", "kwad.sdk", "mobads", "anythink", "tradplus", "fyber",
    "smaato", "moloco", "yandex.mobile.ads", "bytedance.sdk", "qq.e.ads",
)
SAME_PAGE_SEC = 45
TINY_REPEAT = 8
PINGPONG_FLIPS = 4
HANDOFF_SEC = 8
ENTRY_IDLE_SEC = 30
BACK_COOLDOWN_SEC = 20
RELAUNCH_COOLDOWN_SEC = 60
SURFACE_COOLDOWN_SEC = 60


def is_entry(activity):
    value = (activity or "").lower()
    return any(marker in value for marker in ENTRY_MARKERS)


def is_home(activity):
    value = (activity or "").lower()
    return "launcher" in value or value.endswith(".home")


def is_ad_playback(activity):
    value = (activity or "").lower()
    return any(marker in value for marker in AD_MARKERS)


def is_handoff(activity):
    value = (activity or "").lower()
    return any(marker in value for marker in HANDOFF_MARKERS)


def action_identity(action):
    if not isinstance(action, dict):
        return ""
    return "|".join([
        str(action.get("type") or ""),
        str(action.get("resourceId") or ""),
        str(action.get("text") or action.get("description") or ""),
    ])


def classify(now, sample, previous):
    """Return a stall class, or an empty string when the page is still moving."""
    if not sample.get("activity"):
        return ""
    if previous is None:
        return ""
    activity = sample["activity"]
    if is_ad_playback(activity):
        return ""
    dwell = now - sample.get("activity_since", now)
    progress = sample.get("progress", 0) - sample.get("progress_at_activity", sample.get("progress", 0))
    if is_handoff(activity) and dwell >= HANDOFF_SEC:
        return "handoff"
    if is_home(activity):
        return "home" if dwell >= HANDOFF_SEC else ""
    if is_entry(activity) and progress <= 0 and dwell >= ENTRY_IDLE_SEC:
        return "entry_idle"
    if sample.get("pingpong") and dwell >= HANDOFF_SEC and not any(is_ad_playback(item) for item in sample.get("recent") or []):
        return "pingpong"
    if activity == previous.get("activity") and sample.get("progress",
                                                           0) > 0 >= progress and dwell >= SAME_PAGE_SEC and not is_entry(activity):
        return "same_page"
    if sample.get("repeat", 0) >= TINY_REPEAT and dwell >= BACK_COOLDOWN_SEC:
        return "tiny_change"
    return ""


def self_test():
    now = 1000.0
    base = {"activity": "com.example/.ListActivity", "progress": 3, "activity_since": now - 50, "progress_at_activity": 3, "repeat": 1, "pingpong": False}
    previous = dict(base)
    if classify(now, base, previous) != "same_page":
        raise SystemExit("same page was not detected")
    idle = dict(base, progress=0, progress_at_activity=0)
    if classify(now, idle, previous) != "":
        raise SystemExit("a session that has not acted yet was treated as stuck")
    moving = dict(base, progress=9)
    if classify(now, moving, previous) != "":
        raise SystemExit("a page that is still producing events was treated as stuck")
    handoff = dict(base, activity="com.example/.ShareActivity", activity_since=now - 9, progress_at_activity=3)
    if classify(now, handoff, previous) != "handoff":
        raise SystemExit("handoff surface was not detected")
    entry = dict(base, activity="com.example/.RoutingActivity", activity_since=now - 31, progress=3, progress_at_activity=3)
    if classify(now, entry, previous) != "entry_idle":
        raise SystemExit("idle entry page was not detected")
    fresh_entry = dict(entry, activity_since=now - 5)
    if classify(now, fresh_entry, previous) != "":
        raise SystemExit("a fresh entry page was interrupted")
    ping = dict(base, pingpong=True, activity_since=now - 10, progress=8)
    if classify(now, ping, previous) != "pingpong":
        raise SystemExit("two-page alternation was not detected")
    tiny = dict(base, progress=20, repeat=8, activity_since=now - 25)
    if classify(now, tiny, previous) != "tiny_change":
        raise SystemExit("repeated tiny changes were not detected")
    ad = dict(base, activity="com.example/com.google.android.gms.ads.AdActivity")
    if classify(now, ad, previous) != "":
        raise SystemExit("ad playback was treated as stuck")
    print("stall_watch self-test passed")


def adb(serial, *args, timeout=25):
    return subprocess.run(["adb", "-s", serial, *args], capture_output=True, text=True, timeout=timeout, encoding="utf-8", errors="replace")


def foreground(serial):
    result = adb(serial, "shell", "dumpsys activity activities")
    for line in (result.stdout or "").splitlines():
        if "topResumedActivity=" in line or "mResumedActivity=" in line:
            marker = "topResumedActivity=" if "topResumedActivity=" in line else "mResumedActivity="
            tail = line.split(marker, 1)[1]
            for token in tail.split():
                if "/" in token and "." in token:
                    return token.strip("{}")
    return ""


def go_snapshot(port):
    if not port:
        return None
    try:
        with urllib.request.urlopen("http://127.0.0.1:%d/v1/monkey/runs/current" % port, timeout=8) as response:
            state = json.load(response)
    except Exception:
        return None
    if not state.get("running"):
        return None
    action = state.get("lastAction") or {}
    progress = state.get("steps")
    if progress is None:
        progress = state.get("events") or 0
    return {"progress": int(progress), "identity": action_identity(action), "requestId": state.get("requestId") or ""}


def java_snapshot(serial):
    listed = adb(serial, "shell", "wc -l /data/local/tmp/xtest-eval-java.jsonl")
    progress = 0
    for token in (listed.stdout or "").split():
        if token.isdigit():
            progress = int(token)
            break
    result = adb(serial, "shell", "tail -n 40 /data/local/tmp/xtest-eval-java.jsonl")
    processes = adb(serial, "shell", "ps -A")
    activity = ""
    identity = ""
    request_id = ""
    process_text = processes.stdout or ""
    running = "runner.Main" in process_text or ("app_process" in process_text and "xtest-nova-agent" in process_text)
    for line in (result.stdout or "").splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        state = event.get("state") or ""
        if state == "started":
            request_id = event.get("requestId") or request_id
        if state in ("completed", "stopped", "onboarding_exhausted", "low_battery"):
            running = False
        if state in ("node_tap", "node_long_click", "node_scroll", "node_input", "dfs_backtrack"):
            identity = state + "|" + str(event.get("node") or "")
        if event.get("activity"):
            activity = event.get("activity")
    if not running:
        return None
    return {"progress": progress, "identity": identity, "activity": activity, "requestId": request_id}


def pingpong(history):
    activities = [item[1] for item in history if item[1]]
    if len(activities) < PINGPONG_FLIPS + 1:
        return False
    recent = activities[-(PINGPONG_FLIPS + 1):]
    pair = {recent[0], recent[1]}
    if len(pair) != 2 or "" in pair:
        return False
    return all(recent[index] != recent[index - 1] and recent[index] in pair for index in range(1, len(recent)))


class DeviceWatch:
    def __init__(self, serial, port, package):
        self.serial = serial
        self.port = port
        self.package = package
        self.activity = ""
        self.activity_since = time.time()
        self.progress_at_activity = 0
        self.identity = ""
        self.repeat = 0
        self.history = deque(maxlen=8)
        self.back_until = 0.0
        self.relaunch_until = 0.0
        self.backed_activity = ""
        self.cooled = {}

    def sample(self):
        go_state = go_snapshot(self.port)
        java_state = None if go_state else java_snapshot(self.serial)
        engine = go_state or java_state
        activity = foreground(self.serial)
        if java_state and java_state.get("activity"):
            activity = java_state["activity"]
        now = time.time()
        if activity != self.activity:
            self.activity = activity
            self.activity_since = now
            self.progress_at_activity = engine.get("progress", 0) if engine else 0
            self.repeat = 0
            self.identity = ""
        if engine:
            identity = engine.get("identity") or ""
            progress = engine.get("progress", 0)
            if progress < self.progress_at_activity:
                self.progress_at_activity = progress
                self.activity_since = now
                self.repeat = 0
            if identity and identity == self.identity:
                self.repeat += 1
            else:
                self.identity = identity
                self.repeat = 1 if identity else 0
        else:
            progress = self.progress_at_activity
        self.history.append((now, activity))
        return {
            "running": engine is not None,
            "activity": activity,
            "progress": progress,
            "activity_since": self.activity_since,
            "progress_at_activity": self.progress_at_activity,
            "repeat": self.repeat,
            "pingpong": pingpong(self.history),
            "recent": [item[1] for item in self.history],
            "requestId": (engine or {}).get("requestId") or "",
        }

    def recover(self, kind):
        now = time.time()
        activity = self.activity
        if activity and now < self.cooled.get(activity, 0):
            return ""
        if kind == "home":
            if now < self.relaunch_until:
                return ""
            self.relaunch_until = now + BACK_COOLDOWN_SEC
            adb(self.serial, "shell", "monkey", "-p", self.package, "-c", "android.intent.category.LAUNCHER", "1")
            return "launch"
        if kind == "entry_idle":
            if now < self.relaunch_until:
                return ""
            self._cool(activity, now)
            self.relaunch_until = now + RELAUNCH_COOLDOWN_SEC
            adb(self.serial, "shell", "am", "force-stop", self.package)
            adb(self.serial, "shell", "monkey", "-p", self.package, "-c", "android.intent.category.LAUNCHER", "1")
            return "relaunch"
        if now < self.back_until:
            return ""
        self._cool(activity, now)
        self.back_until = now + BACK_COOLDOWN_SEC
        self.backed_activity = activity
        adb(self.serial, "shell", "input", "keyevent", "BACK")
        return "back"

    def _cool(self, activity, now):
        if not activity:
            return
        self.cooled[activity] = now + SURFACE_COOLDOWN_SEC


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--package", default="")
    parser.add_argument("--device", action="append", default=[], help="serial=localPort, repeat for each phone")
    parser.add_argument("--interval", type=float, default=8)
    parser.add_argument("--log", default="")
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        self_test()
        return
    if not args.package:
        raise SystemExit("pass --package")
    if not args.device:
        raise SystemExit("pass at least one --device serial=port")
    watches = []
    for item in args.device:
        serial, _, port = item.partition("=")
        watches.append(DeviceWatch(serial, int(port or "0"), args.package))
    log_path = Path(args.log) if args.log else Path(__file__).resolve().parents[1] / ".gocache" / "shots" / "stall-watch.jsonl"
    log_path.parent.mkdir(parents=True, exist_ok=True)
    print("WATCH_START", args.package, ",".join(args.device), flush=True)
    while True:
        for watch in watches:
            sample = watch.sample()
            if not sample["running"]:
                continue
            kind = classify(time.time(), sample, sample)
            action = ""
            if kind:
                action = watch.recover(kind)
            if kind and action:
                record = {"time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "serial": watch.serial, "class": kind, "action": action, "activity": sample["activity"], "progress": sample["progress"], "requestId": sample["requestId"]}
                with log_path.open("a", encoding="utf-8") as handle:
                    handle.write(json.dumps(record, ensure_ascii=False) + "\n")
                print("STALL", watch.serial, kind, action, sample["activity"], "progress", sample["progress"], flush=True)
        time.sleep(args.interval)


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        sys.exit(0)
