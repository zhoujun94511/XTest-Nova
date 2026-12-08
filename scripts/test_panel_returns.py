import unittest

from panel_returns import measure


def archive():
    state = {"startedAt": "2026-01-01T00:00:00Z"}
    graph = {"states": [{"activity": "sample/.Editor", "fingerprint": fp, "semantic": semantic}
                        for fp, semantic in (("a", "content"), ("b", "panel"), ("c", "more"),
                                             ("c2", "more"), ("d", "other"))]}
    rect = {"Left": 0, "Top": 10, "Right": 100, "Bottom": 210}
    entry = {"type": "tap", "id": "option", "class": "View", "description": "Option"}
    dismiss = {"type": "tap", "id": "backdrop", "class": "View", "bounds": rect, "x": 50, "y": 110}
    alternative = {"type": "tap", "id": "docs", "class": "View", "description": "Docs"}
    steps, receipts = [], []
    for n, src, dst, action in [(1, "a", "b", entry), (2, "b", "c", dismiss),
                                (4, "c2", "d", dict(dismiss, y=40)), (5, "a", "d", alternative)]:
        s = {"stepId": f"s:step-{n:06d}", "number": n, "from": src, "destination": dst, "action": action,
             "observationId": f"o{n}", "at": f"2026-01-01T00:00:0{n}Z",
             "workEvidence": "repeated" if n in (2, 4) else "new_frontier", "knownPathReplay": n in (2, 4)}
        steps.append(s)
        receipts.append({"status": "executed", "stepId": s["stepId"], "observationId": s["observationId"],
                         "sourceFingerprint": src, "settledFingerprint": dst, "finishedAt": s["at"]})
    receipts.append({"status": "rejected", "stepId": "s:step-000003"})
    steps[-1]["displacedPanelEntry"] = {"actionId": "option", "destinationSemantic": "panel"}
    return steps, graph, receipts, state


def option_row(args, cap=None):
    return next(r for r in measure(*args, max_exposures=cap)["entries"] if r["label"] == "option")


class PanelReturnTests(unittest.TestCase):
    def test_exposures_and_actual_replacements(self):
        args = archive()
        row = option_row(args)
        self.assertEqual((row["doubleCloses"], row["doubleClosesAfterRejection"], row["replacements"],
                          row["exposures"], row["doubleCloseRate"]), (1, 1, 1, 2, 0.5))
        self.assertEqual(option_row(args, cap=1)["replacements"], 0)
        args[2][3]["status"] = "rejected"
        self.assertEqual(option_row(args)["replacements"], 0)

    def test_only_uninterrupted_confirmed_two_layer_inputs(self):
        for failure in ("missing attempt", "failed attempt", "other input", "missing receipt", "wrong source",
                        "wrong observation", "unsettled", "external", "changed semantic", "different class",
                        "center point", "outside bounds", "labelled dismiss", "relaunch", "replayed entry"):
            with self.subTest(failure=failure):
                steps, graph, receipts, state = archive()
                if failure == "missing attempt": receipts.pop()
                elif failure == "failed attempt": receipts[-1]["status"] = "failed"
                elif failure == "other input": receipts[-1]["status"] = "executed"
                elif failure == "missing receipt": receipts.pop(1)
                elif failure == "wrong source": receipts[1]["sourceFingerprint"] = "unknown"
                elif failure == "wrong observation": receipts[2]["observationId"] = "different"
                elif failure == "unsettled": receipts[2].pop("settledFingerprint")
                elif failure == "external": steps[1]["interruption"] = {"package": "external"}
                elif failure == "changed semantic": graph["states"][3]["semantic"] = "another"
                elif failure == "different class": steps[2]["action"]["class"] = "Checkbox"
                elif failure == "center point": steps[2]["action"]["y"] = 110
                elif failure == "outside bounds": steps[2]["action"]["y"] = 211
                elif failure == "labelled dismiss": steps[2]["action"]["text"] = "Choose"
                elif failure == "relaunch": state["relaunches"] = [{"requestedAt": steps[1]["at"]}]
                elif failure == "replayed entry": steps[0]["knownPathReplay"] = True
                rows = measure(steps, graph, receipts, state)["entries"]
                self.assertEqual(sum(r["doubleCloses"] for r in rows), 0)


if __name__ == "__main__":
    unittest.main()
