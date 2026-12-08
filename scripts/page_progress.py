"""Evaluate shadow exit decisions in one Go steps.json or Runner JSONL stream."""

import argparse
import json
import sys


def evaluate(rows, clicks=10, overlap=80, horizon=3):
    result = dict(measured=0, suggestions=0, laterProgress=0, noLaterProgress=0,
                  incomplete=0, longestLowYield=0)
    previous = None
    streak = remaining = 0
    for row in rows:
        evidence = row.get("pageProgress")
        continuous = (previous is not None and evidence is not None
                      and not evidence.get("breakBefore")
                      and row["number"] == previous["number"] + 1
                      and row["from"] == previous.get("destination", previous.get("to"))
                      and row.get("requestId") == previous.get("requestId"))
        if not continuous:
            streak = 0
            if remaining:
                result["incomplete"] += 1
                remaining = 0
        previous = row if evidence is not None else None
        if evidence is None:
            continue
        result["measured"] += 1
        progress = evidence["newState"] or evidence["newEdge"] or evidence["added"] > 0
        if remaining:
            remaining -= 1
            if progress:
                result["laterProgress"] += 1
                remaining = 0
            elif not remaining:
                result["noLaterProgress"] += 1
        similar = evidence["union"] > 0 and 100 * evidence["common"] >= overlap * evidence["union"]
        streak = streak + 1 if similar and not progress else 0
        result["longestLowYield"] = max(result["longestLowYield"], streak)
        if streak == clicks:
            result["suggestions"] += 1
            remaining = horizon
    if remaining:
        result["incomplete"] += 1
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=argparse.FileType("r", encoding="utf-8-sig"),
                        help="archive file, or - for stdin")
    parser.add_argument("--clicks", type=int, default=10)
    parser.add_argument("--overlap", type=int, default=80)
    args = parser.parse_args()
    if args.clicks < 1 or not 0 <= args.overlap <= 100:
        parser.error("clicks must be positive and overlap must be in [0, 100]")
    raw = args.archive.read().lstrip("\ufeff \r\n\t")
    if raw.startswith("["):
        rows = json.loads(raw)
    else:
        events = (json.loads(line) for line in raw.splitlines() if line.strip())
        rows = (event for event in events if event.get("state") == "page_progress")
    print(json.dumps(evaluate(rows, args.clicks, args.overlap)))


if __name__ == "__main__":
    main()
