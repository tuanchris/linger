"""Reusable 4-stage concurrent 3-OS CUA release gate workflow for Antigravity run_workflow.

Runs four conflict-free agents in parallel:
  1. macOS local regression + cleanup
  2. Windows 11 remote Session-1 regression + cleanup
  3. Linux 117 remote Xvfb/openbox/AT-SPI regression + cleanup
  4. Repository PR gates + dual adversarial code review (Codex + Claude)

Optionally runs a single serialized coordinator fix pass (when args["auto_fix"] is true)
followed by parallel re-verification of only the affected stages, then aggregates all
results into a single Go/No-Go Markdown summary table.
"""

import json
import os

base_ref = args.get("base_ref", "origin/main")
win_host = args.get("win_host") or os.environ.get("LINGER_BENCH_WIN_HOST", "")
linux_host = args.get("linux_host") or os.environ.get("LINGER_BENCH_LINUX_HOST", "")
tier_scope = args.get("tier_scope", "quick")
win_browser = args.get("win_browser", "auto")
auto_fix = bool(args.get("auto_fix", False))
suite20_dir = args.get("suite20_dir") or os.environ.get("LINGER_BENCH_SUITE20_DIR", "")
repo_root = args.get("repo_root") or os.getcwd()

STAGE_SCHEMA = {
    "type": "object",
    "properties": {
        "stage": {"type": "string"},
        "status": {"type": "string", "enum": ["pass", "warn", "fail"]},
        "tier0_summary": {"type": "string"},
        "ab_summary": {"type": "string"},
        "codex_vs_linger": {"type": "string"},
        "blockers": {"type": "array", "items": {"type": "string"}},
        "proposed_fixes": {"type": "array", "items": {"type": "string"}},
        "cleanup_ok": {"type": "boolean"},
        "notes": {"type": "string"},
    },
    "required": [
        "stage",
        "status",
        "tier0_summary",
        "ab_summary",
        "codex_vs_linger",
        "blockers",
        "proposed_fixes",
        "cleanup_ok",
    ],
}

REVIEW_SCHEMA = {
    "type": "object",
    "properties": {
        "stage": {"type": "string"},
        "status": {"type": "string", "enum": ["pass", "warn", "fail"]},
        "gates_summary": {"type": "string"},
        "codex_review_summary": {"type": "string"},
        "claude_review_summary": {"type": "string"},
        "blockers": {"type": "array", "items": {"type": "string"}},
        "proposed_fixes": {"type": "array", "items": {"type": "string"}},
    },
    "required": [
        "stage",
        "status",
        "gates_summary",
        "codex_review_summary",
        "claude_review_summary",
        "blockers",
        "proposed_fixes",
    ],
}

tier_instruction = (
    "Run Tier 0 (TestThreeOSComputerAndBrowserBench) plus full Tier 1, Tier 2, and Tier 3 Linger vs Codex AB."
    if tier_scope == "full"
    else "Run Tier 0 (TestThreeOSComputerAndBrowserBench) plus focused Tier 1/2/3 regression cases covering browser reuse, native windows, and hard multi-step workflows."
)


def make_os_prompt(stage_name: str, target_details: str) -> str:
    return (
        f"Stage: {stage_name}\n"
        f"Repository root: {repo_root}\n"
        f"Scope: {tier_scope} ({tier_instruction})\n\n"
        "IMPORTANT ISOLATION RULE: Do NOT edit git-tracked source files in this stage; "
        "record any failures in `blockers` and exact actionable fixes in `proposed_fixes`.\n\n"
        f"{target_details}\n\n"
        "Always close all spawned test windows/popups and delete temporary staging files on the target host before finishing. "
        "Return a concise, verified JSON summary matching the schema."
    )


stages = [
    (
        "macOS Regression",
        make_os_prompt(
            "macOS",
            "Run locally on macOS (darwin/arm64). Build a temporary test binary in /tmp with "
            "`go test -c ./internal/linger/localtools` inside `apps/computer/local-daemon`, run "
            "`TestThreeOSComputerAndBrowserBench`, then run `apps/computer/benchmarks/ui-benchmark/run_ab.py` "
            f"using `--suite20-dir {suite20_dir}` when available. Quit any test TextEdit/Preview/benchmark windows and remove /tmp artifacts.",
        ),
        STAGE_SCHEMA,
        "macOS Regression & Re-Verify",
    ),
    (
        "Win11 Remote Regression",
        make_os_prompt(
            "Win11",
            f"Cross-compile `GOOS=windows GOARCH=amd64 go test -c ./internal/linger/localtools` to a private mktemp directory, "
            f"upload to `{win_host}` under `%LOCALAPPDATA%\\Temp\\linger-gate-run`, and execute in Interactive Session 1 "
            "via a one-shot Scheduled Task (`/IT`) with Linger's bundled cua-driver.exe, node.exe, Playwright MCP, "
            f"and `--win-browser {win_browser}` (auto-selecting Chrome when installed, otherwise Edge). Compare Linger vs Stock Codex. "
            "Remove the Scheduled Task, close any stray test windows, and delete the remote temp directory.",
        ),
        STAGE_SCHEMA,
        "Win11 Remote Regression",
    ),
    (
        "Linux 117 Remote Regression",
        make_os_prompt(
            "Linux117",
            f"Cross-compile `GOOS=linux GOARCH=amd64 go test -c ./internal/linger/localtools` to a private mktemp directory, "
            f"upload to `{linux_host}` under a private `mktemp -d /tmp/linger-gate-XXXXXX` directory, start an isolated `Xvfb + dbus-launch + openbox` desktop "
            "(with `GTK_MODULES=gail:atk-bridge`, `NO_AT_BRIDGE=0`, Playwright Chromium `LINGER_UI_BROWSER_CHROME`), "
            "run `TestThreeOSComputerAndBrowserBench` (including native X11/AT-SPI desktop) plus `run_ab.py` Tier 1/2/3. "
            "Stop Xvfb/openbox/dbus and delete that temporary directory before finishing.",
        ),
        STAGE_SCHEMA,
        "Linux 117 Remote Regression",
    ),
    (
        "Repo PR Gates + Code Review",
        (
            f"Stage: Repo PR Gates + Dual Adversarial Code Review\n"
            f"Repository root: {repo_root}\n"
            f"Base ref: {base_ref}\n\n"
            "IMPORTANT ISOLATION RULE: Do NOT edit repository files in this stage; only run verification gates and reviews.\n"
            f"1. Run fast repository gates against `{base_ref}`: Go vet & unit tests (`go test -race` in `apps/computer/local-daemon`), "
            "cross-compilation for darwin/windows/linux, benchmark unit tests (`python3 -m unittest discover -s apps/computer/benchmarks/ui-benchmark -p 'test_*.py'`), "
            "`make check-docs`, `pnpm env:inventory:check`, `pnpm release-lockfiles:check`, "
            "`BUILTIN_SKILL_BASE_REF=" + base_ref + " bash apps/teamhub/scripts/check-builtin-skill-immutability.sh`, "
            "`scripts/ci/check-changed-files.sh`, and verify zero CJK characters in changed repository files.\n"
            f"2. Run an adversarial diff review via Codex CLI (`codex review --base {base_ref}` or `codex exec` on `git diff {base_ref}...HEAD`).\n"
            f"3. Run an independent second adversarial diff review via Claude CLI (`claude -p` on `git diff {base_ref}...HEAD`).\n"
            "4. Summarize all high/medium findings into `blockers` and `proposed_fixes`."
        ),
        REVIEW_SCHEMA,
        "Repo Gates & Dual Review",
    ),
]

phase("Parallel 4-Stage Verification")
log(f"Launching 4 independent stages concurrently (scope={tier_scope}, base={base_ref}, auto_fix={auto_fix})")


def launch_stage(item):
    _name, prompt, schema, role = item
    return agent(prompt, schema=schema, role=role, workspace="inherit")


results = await parallel(stages, launch_stage)
os_results = list(results[:3])
gate_result = results[3]

def collect_blockers(stage_results):
    found = []
    for r in stage_results:
        for b in r.get("blockers", []):
            found.append(f"[{r['stage']}] {b}")
    return found


all_blockers = collect_blockers(os_results + [gate_result])

if auto_fix and all_blockers:
    phase("Serialized Coordinator Fix Pass")
    log(f"Found {len(all_blockers)} blocker(s); dispatching single coordinator fix agent.")
    fix_summary = await agent(
        (
            f"Repository root: {repo_root}\n"
            "Fix the following blockers reported by the 4-stage 3-OS release gate. "
            "Keep changes minimal, English-only, and add focused unit tests.\n\n"
            f"Findings JSON:\n{json.dumps(results, indent=2)}"
        ),
        schema={"type": "string"},
        role="Coordinator Fix Agent",
        workspace="inherit",
    )
    log(f"Coordinator fix summary: {fix_summary}")

    phase("Parallel Full Re-Verification After Fixes")
    log("Re-verifying all 4 stages concurrently after coordinator code changes so no stage keeps stale results.")
    results = await parallel(stages, launch_stage)
    os_results = list(results[:3])
    gate_result = results[3]

phase("Aggregate Release Summary")
final_blockers = collect_blockers(results)
overall_pass = (
    all(r.get("status") == "pass" for r in results)
    and not final_blockers
    and all(r.get("cleanup_ok") is True for r in os_results)
)
verdict = "GO (All 4 stages passed)" if overall_pass else "NO-GO (Blockers remain)"

lines = [
    f"# 3-OS CUA Release Gate Report — {verdict}",
    "",
    f"- **Scope**: `{tier_scope}` | **Base Ref**: `{base_ref}` | **Auto-Fix**: `{auto_fix}`",
    "",
    "## Stage Matrix",
    "",
    "| Stage | Status | Tier 0 / Gates | AB / Review Summary | Parity / Notes | Cleanup | Blockers |",
    "| :--- | :--- | :--- | :--- | :--- | :--- | :--- |",
]

for r in os_results:
    blk = "; ".join(r.get("blockers", [])) or "None"
    lines.append(
        f"| {r['stage']} | **{r['status'].upper()}** | {r['tier0_summary']} | "
        f"{r['ab_summary']} | {r['codex_vs_linger']} | {'OK' if r['cleanup_ok'] else 'WARN'} | {blk} |"
    )

g_blk = "; ".join(gate_result.get("blockers", [])) or "None"
lines.append(
    f"| {gate_result['stage']} | **{gate_result['status'].upper()}** | {gate_result['gates_summary']} | "
    f"Codex: {gate_result['codex_review_summary']} | Claude: {gate_result['claude_review_summary']} | N/A | {g_blk} |"
)

table = "\n".join(lines)
log(verdict)
print(table)
