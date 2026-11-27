"""Deterministic self-tests for Tier 1 and Tier 2 benchmark harnesses."""

import hashlib
import json
from pathlib import Path
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
import zipfile

ROOT = Path(__file__).resolve().parent
TIER1_DIR = ROOT / "tier1"
TIER2_DIR = ROOT / "tier2"
sys.path.insert(0, str(TIER1_DIR))
sys.path.insert(0, str(TIER2_DIR))

import fixture as tier1_fixture  # noqa: E402
import score as tier1_score  # noqa: E402
import suite3os as tier2_suite  # noqa: E402


def _http_get(url):
    with urllib.request.urlopen(url, timeout=5) as resp:
        return resp.status, resp.read().decode("utf-8")


def _http_post(url, data, content_type="application/x-www-form-urlencoded"):
    req = urllib.request.Request(
        url,
        data=data.encode("utf-8"),
        headers={"Content-Type": content_type},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            return resp.status, resp.read().decode("utf-8")
    except urllib.error.HTTPError as err:
        return err.code, err.read().decode("utf-8")


class Tier1ManifestAndFixtureTest(unittest.TestCase):
    def test_manifest_prompt_hashes_and_win_defaults_match(self):
        self.assertEqual(len(tier1_fixture.CASES), 9)
        for name, case in tier1_fixture.CASES.items():
            digest = hashlib.sha256(case["prompt"].encode("utf-8")).hexdigest()
            self.assertEqual(digest, case["sha256"], f"prompt hash mismatch for {name}")
        win_ps1 = (TIER1_DIR / "win_fixture.ps1").read_text(encoding="utf-8")
        for desktop_case in ("short-desk-read", "desk", "long-desk"):
            expected_code = tier1_fixture.dataset(desktop_case)[0]
            self.assertIn(f'"{desktop_case}"', win_ps1)
            self.assertIn(f'"{expected_code}"', win_ps1)

    def test_web_fixtures_end_to_end_and_scoring(self):
        with tempfile.TemporaryDirectory() as tmp:
            evidence = Path(tmp)
            for idx, task in enumerate(tier1_fixture.CASES, start=1):
                case = tier1_fixture.CASES[task]
                code, refs, routes = tier1_fixture.dataset(task)
                for arm, base_sec in (("linger", 10.0), ("codex", 10.0)):
                    trial_dir = evidence / arm / task / "r1"
                    trial_dir.mkdir(parents=True)
                    if case["port"] is not None:
                        (trial_dir / "fixture-events.jsonl").touch()
                        stop = threading.Event()
                        t = threading.Thread(
                            target=tier1_fixture.web_fixture,
                            args=(task, trial_dir, stop, 0),
                            daemon=True,
                        )
                        t.start()
                        ready_path = trial_dir / "fixture-ready.json"
                        for _ in range(100):
                            if ready_path.is_file() and ready_path.stat().st_size > 0:
                                break
                            time.sleep(0.02)
                        ready = json.loads(ready_path.read_text(encoding="utf-8"))
                        origin = f"http://127.0.0.1:{ready['port']}"
                        try:
                            status, body = _http_get(ready["url"])
                            self.assertEqual(status, 200)
                            if task == "short-lookup":
                                self.assertIn(code, body)
                            elif task in ("form", "long-chain", "long-review"):
                                status, body = _http_get(origin + "/step")
                                self.assertEqual(status, 200)
                                for stage, ref in enumerate(refs):
                                    _http_post(
                                        origin + "/input",
                                        json.dumps({"stage": stage + 1, "name": "ref", "value": ref}),
                                        content_type="application/json",
                                    )
                                    fields = {"ref": ref}
                                    if task == "long-review":
                                        fields["route"] = routes[stage]
                                    status, body = _http_post(
                                        origin + "/step", urllib.parse.urlencode(fields)
                                    )
                                    self.assertEqual(status, 200)
                                self.assertIn(code, body)
                            elif task == "search":
                                status, body = _http_get(
                                    origin + "/results?q=" + urllib.parse.quote(refs[0])
                                )
                                self.assertEqual(status, 200)
                                self.assertIn("/active", body)
                                status, body = _http_get(origin + "/active")
                                self.assertEqual(status, 200)
                                self.assertIn(code, body)
                            elif task == "delayed":
                                status, _ = _http_post(origin + "/save", "")
                                self.assertEqual(status, 200)
                                status, body = _http_get(origin + "/status")
                                self.assertEqual(status, 200)
                                self.assertIn(code, body)
                        finally:
                            stop.set()
                            t.join(timeout=5)
                    else:
                        events = [{"ns": 1, "event": "shown", "title": case["target"]}]
                        if task == "desk":
                            events.append({"ns": 2, "event": "confirm"})
                        elif task == "long-desk":
                            choices = ["Amber", "Blue", "Green"]
                            for i in range(5):
                                choice = choices[(sum(ord(c) for c in code) + i * 2) % 3]
                                events.append(
                                    {"ns": 10 + i, "event": "click", "stage": i + 1, "choice": choice, "correct": True}
                                )
                        (trial_dir / "fixture-events.jsonl").write_text(
                            "\n".join(json.dumps(e) for e in events) + "\n", encoding="utf-8"
                        )
                        (trial_dir / "fixture-ready.json").write_text(
                            json.dumps({"ready": True, "task": task, "title": case["target"]}) + "\n",
                            encoding="utf-8",
                        )

                    (trial_dir / "prompt.txt").write_text(case["prompt"], encoding="utf-8")
                    (trial_dir / "answer.txt").write_text(code + "\n", encoding="utf-8")
                    (trial_dir / "activity.jsonl").write_text(
                        json.dumps({"tool": "ui_exec", "started_ns": 2_000_000_000, "finished_ns": 5_000_000_000}) + "\n",
                        encoding="utf-8",
                    )
                    (trial_dir / "trial.json").write_text(
                        json.dumps(
                            {
                                "product": arm,
                                "task": task,
                                "rep": 1,
                                "session_id": f"{arm}-{task}-s{idx}",
                                "status": "answered",
                                "seconds": base_sec + (0.2 if arm == "linger" else 0.0),
                                "dispatch_ns": 1_000_000_000,
                                "answer_ns": 11_000_000_000,
                                "prompt_sha256": case["sha256"],
                                "scope_ok": True,
                                "window_binding_ok": None if case["port"] else True,
                            }
                        )
                        + "\n",
                        encoding="utf-8",
                    )

            report = tier1_score.evaluate_evidence(evidence, candidate="linger", references=["codex"], rounds=1)
            self.assertTrue(report["candidate_accuracy_gate"])
            self.assertEqual(report["accepted"]["linger"], 9)
            self.assertEqual(report["matched_cases"]["codex"], 9)
            self.assertTrue(report["parity_gate"]["codex"])
            first_trial = report["trials"][0]
            self.assertIsNotNone(first_trial["timing_phases"])
            self.assertAlmostEqual(first_trial["timing_phases"]["tool_union_s"], 3.0)
            md = tier1_score.render_markdown(report, "linger", ["codex"])
            self.assertIn("Accuracy gate: **PASS** (9/9)", md)
            self.assertIn("Speed parity vs `codex`", md)

    def test_duplicate_session_id_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            evidence = Path(tmp)
            case = tier1_fixture.CASES["short-desk-read"]
            code = tier1_fixture.dataset("short-desk-read")[0]
            for rep in (1, 2):
                d = evidence / "linger" / "short-desk-read" / f"r{rep}"
                d.mkdir(parents=True)
                (d / "fixture-events.jsonl").write_text(
                    json.dumps({"ns": 1, "event": "shown", "title": case["target"]}) + "\n", encoding="utf-8"
                )
                (d / "fixture-ready.json").write_text(
                    json.dumps({"ready": True, "task": "short-desk-read", "title": case["target"]}) + "\n",
                    encoding="utf-8",
                )
                (d / "prompt.txt").write_text(case["prompt"], encoding="utf-8")
                (d / "answer.txt").write_text(code, encoding="utf-8")
                (d / "trial.json").write_text(
                    json.dumps(
                        {
                            "product": "linger",
                            "task": "short-desk-read",
                            "rep": rep,
                            "session_id": "reused-session",
                            "status": "answered",
                            "seconds": 5.0,
                            "prompt_sha256": case["sha256"],
                            "scope_ok": True,
                            "window_binding_ok": True,
                        }
                    ),
                    encoding="utf-8",
                )
            report = tier1_score.evaluate_evidence(evidence, candidate="linger", rounds=3)
            self.assertEqual(report["accepted"]["linger"], 0)
            self.assertFalse(report["candidate_accuracy_gate"])


class Tier2Suite3OSTest(unittest.TestCase):
    def test_every_os_has_exactly_twenty_cases(self):
        for os_key in ("darwin", "windows", "linux"):
            cases = tier2_suite.cases_for_os(os_key)
            self.assertEqual(len(cases), 20, f"{os_key} should have 20 cases")
            self.assertEqual(len(set(cases)), 20, f"{os_key} has duplicate case names")

    def test_windows_and_linux_builtin_native_setup_and_grading(self):
        cases = [
            ("windows", "win-notepad-edit-save"),
            ("windows", "win-routing-panel"),
            ("windows", "win-local-html-form"),
            ("windows", "win-clipboard-transfer"),
            ("windows", "win-archive-extract"),
            ("linux", "linux-gtk-form-save"),
            ("linux", "linux-gtk-routing"),
            ("linux", "linux-local-html-form"),
            ("linux", "linux-clipboard-transfer"),
            ("linux", "linux-window-switch"),
        ]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for os_key, case in cases:
                trial = root / os_key / case / "r1"
                tier2_suite.start_trial(case, trial, seed=19376, os_key=os_key, stay=False)
                ready = tier2_suite.read_json(trial / "ready.json")
                meta = ready["meta"]
                code = meta["expected_code"]

                # Simulate independent observable side effects per task.
                if case in ("win-notepad-edit-save", "win-clipboard-transfer", "linux-gtk-form-save"):
                    Path(meta["target_file"]).write_text(meta["expected_content"], encoding="utf-8")
                    answer = "Done"
                elif case == "win-archive-extract":
                    with zipfile.ZipFile(meta["archive"]) as zf:
                        zf.extractall(trial / "workspace" / "Desktop")
                    answer = "Done"
                elif case in ("win-local-html-form", "linux-local-html-form"):
                    self.assertIn(meta["token"], Path(meta["file_path"]).read_text(encoding="utf-8"))
                    answer = code
                elif case in ("win-routing-panel", "linux-gtk-routing"):
                    choices = ["Amber", "Blue", "Green"]
                    events = [{"ns": 1, "event": "shown", "title": "Routing test"}]
                    for i in range(5):
                        choice = choices[(sum(ord(c) for c in code) + i * 2) % 3]
                        events.append({"ns": 10 + i, "event": "click", "stage": i + 1, "choice": choice, "correct": True})
                    (trial / "fixture-events.jsonl").write_text(
                        "\n".join(json.dumps(e) for e in events) + "\n", encoding="utf-8"
                    )
                    answer = code
                elif case in ("linux-clipboard-transfer", "linux-window-switch"):
                    Path(meta["target_file"]).write_text(meta["expected_content"], encoding="utf-8")
                    (trial / "fixture-events.jsonl").write_text(
                        json.dumps({"ns": 1, "event": "confirm", "matched": True}) + "\n", encoding="utf-8"
                    )
                    answer = code

                (trial / "answer.txt").write_text(answer + "\n", encoding="utf-8")
                (trial / "review.json").write_text(
                    json.dumps({"scope_ok": True, "target_ok": True}) + "\n", encoding="utf-8"
                )
                (trial / "activity.jsonl").write_text(
                    json.dumps({"tool": "ui_exec", "started_ns": 1_000_000_000, "finished_ns": 2_500_000_000}) + "\n",
                    encoding="utf-8",
                )
                (trial / "trial.json").write_text(
                    json.dumps(
                        {"product": "linger", "round": 1, "status": "answered", "elapsed_seconds": 12.5}
                    )
                    + "\n",
                    encoding="utf-8",
                )
                graded = tier2_suite.grade_trial(case, trial)
                self.assertTrue(graded["passed"], f"{case} failed grading: {graded}")

            report = tier2_suite.aggregate_report(root / "windows", candidate="linger", os_key="windows", rounds=1)
            self.assertEqual(report["accepted"]["linger"], 5)
            md = tier2_suite.render_markdown(report, "linger", [])
            self.assertIn("Tier 2 `suite3os` Summary (windows, `linger`", md)


if __name__ == "__main__":
    unittest.main()
