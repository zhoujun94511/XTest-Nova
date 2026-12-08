"""Run stock Android Monkey against the isolated discovery fixture on one device."""
import argparse
import json
import re
import subprocess
import time
from pathlib import Path


PACKAGE = "com.xtest.nova.discovery"
HOME = PACKAGE + "/.LibraryActivity"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", required=True)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--seconds", type=int, default=90, choices=range(10, 1801), metavar="10..1800")
    parser.add_argument("--seeds", type=int, nargs="+", default=[41, 73])
    args = parser.parse_args()
    if len(set(args.seeds)) != len(args.seeds):
        parser.error("specify distinct seeds")
    args.out.mkdir(parents=True, exist_ok=False)

    def adb(*cmd, timeout=20):
        return subprocess.run(["adb", "-s", args.serial, *cmd], check=True, timeout=timeout,
                              capture_output=True, encoding="utf-8", errors="replace").stdout.strip()

    launcher = adb("shell", "cmd", "package", "resolve-activity", "--brief", "-a", "android.intent.action.MAIN",
                   "-c", "android.intent.category.LAUNCHER", PACKAGE).splitlines()[-1]
    if launcher != HOME:
        parser.error("expected the isolated discovery launcher")
    apk_path = adb("shell", "pm", "path", PACKAGE).splitlines()[0].removeprefix("package:")
    sha = adb("shell", "sha256sum", apk_path).split()[0]
    build = adb("shell", "getprop", "ro.build.fingerprint")
    results = []
    for seed in args.seeds:
        adb("shell", "am", "force-stop", PACKAGE)
        before = adb("shell", "date", "+%s.%N")
        adb("shell", "am", "start", "-W", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-n", HOME)
        start = adb("shell", "date", "+%s.%N")
        timer = time.monotonic()
        command = ["adb", "-s", args.serial, "shell", "timeout", str(args.seconds), "monkey", "-p", PACKAGE, "-c",
                   "android.intent.category.LAUNCHER", "-s", str(seed), "--throttle", "350", "--pct-appswitch", "0",
                   "--pct-syskeys", "0", "--pct-permission", "0", "-v", "-v", "100000"]
        proc = subprocess.run(command, timeout=args.seconds + 25, capture_output=True, encoding="utf-8", errors="replace")
        elapsed = round(time.monotonic() - timer, 3)
        after = float(adb("shell", "date", "+%s.%N"))
        text = proc.stdout + "\n" + proc.stderr
        (args.out / f"monkey-{seed}.txt").write_text(text, encoding="utf-8")
        if ":Sending" not in text and "Events injected:" not in text:
            raise RuntimeError(f"Monkey did not start injecting events for seed {seed}")
        # Keep only app-scoped ActivityManager evidence inside the run window.
        events = adb("shell", "logcat", "-d", "-b", "events", "-v", "epoch", "-T", before,
                     "-s", "wm_create_activity", "wm_resume_activity", "am_crash")
        lines = [line for line in events.splitlines() if PACKAGE in line and line.split() and
                 re.fullmatch(r"\d+\.\d+", line.split()[0]) and float(before) <= float(line.split()[0]) <= after]
        (args.out / f"events-{seed}.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
        observed = [line for line in lines if "wm_create_activity" in line or "wm_resume_activity" in line]
        folder = next((float(line.split()[0]) for line in observed if ".LibraryActivity$Folder" in line), None)
        record = next((float(line.split()[0]) for line in observed if ".LibraryActivity$Record" in line), None)
        fault_at = next((float(line.split()[0]) for line in lines if "am_crash" in line and "java.lang.IllegalStateException" in line
                         and "discovery-fixture-record" in line), None)
        reached = record is not None and folder is not None and float(start) <= folder <= record
        detected = reached and fault_at is not None and record <= fault_at and "LibraryActivity$Record.openRecord" in text
        results.append({"seed": seed, "elapsedSeconds": elapsed, "exitCode": proc.returncode, "reached": reached,
                        "activityDepth": 2 if reached else None, "detected": detected,
                        "firstFaultSeconds": round(fault_at - float(start), 3) if detected else None})
    result = {"engine": "Android Monkey", "serial": args.serial, "deviceBuild": build, "fixtureSha256": sha,
              "launcher": launcher, "budgetSeconds": args.seconds, "intervalMillis": 350, "runs": results,
              "reached": sum(r["reached"] for r in results), "detected": sum(r["detected"] for r in results)}
    report = json.dumps(result, indent=2)
    (args.out / "discovery-summary.json").write_text(report + "\n", encoding="utf-8")
    print(report)


if __name__ == "__main__":
    main()
