---
name: three-os-cua-gate
description: >-
  Run the reusable 4-stage concurrent 3-OS Computer-Use & Browser-Use release
  gate workflow via `run_workflow`: parallel macOS, Windows 11, Linux 117
  regression + cleanup alongside repository PR gates and dual Codex/Claude
  adversarial code review, aggregated into one Go/No-Go summary table.
---

# 3-OS CUA Release Gate Workflow

Use this skill whenever the user wants to run the pre-release 3-OS Computer-Use
and Browser-Use regression + PR gate + dual adversarial Code Review workflow
after making changes, optimizations, or bug fixes.

## How to Run

Call `run_workflow` with `ScriptPath` pointing to the repository workflow file:

```json
{
  "ScriptPath": "<repo-root>/apps/computer/benchmarks/ui-benchmark/workflows/three_os_release_gate.py",
  "Description": "Run 4-stage concurrent 3-OS CUA regression, PR gates, and dual code review",
  "Args": {
    "base_ref": "origin/main",
    "win_host": "ASUS@192.168.20.234",
    "linux_host": "junwen@192.168.10.117",
    "tier_scope": "quick",
    "auto_fix": false
  }
}
```

## Parameters (`workflow.json`)

- `base_ref`: Git ref used for repository PR gates and adversarial diff review
  (default: `"origin/main"`).
- `win_host`: Unlocked Windows 11 SSH host running Codex Desktop in Interactive
  Session 1 (default: `"ASUS@192.168.20.234"`).
- `linux_host`: Linux X11/Xvfb SSH host with `openbox`, `xdotool`, `at-spi2-core`,
  and Codex CLI (default: `"junwen@192.168.10.117"`).
- `tier_scope`: `"quick"` (Tier 0 + focused Tier 1/2/3 regression) or `"full"`
  (all 4 tiers across all 3 OSes).
- `auto_fix`: `false` (default, read-only parallel verification + report) or
  `true` (runs one serialized coordinator fix pass after Phase 1 when blockers
  exist, then re-verifies only the affected stages in parallel).

## Conflict-Free Design

1. **Phase 1 (Parallel)**: macOS, Win11, Linux 117, and Repo Gates + Dual Review
   agents run concurrently without editing git-tracked files.
2. **Phase 2 (Optional Serialized Fix)**: If `auto_fix` is `true` and blockers
   are reported, one coordinator agent applies fixes cleanly, then affected
   stages re-run in parallel.
3. **Phase 3 (Aggregate)**: Combines all four structured stage reports into one
   Go/No-Go Markdown summary table.
