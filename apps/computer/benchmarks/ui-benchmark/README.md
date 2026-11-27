# Computer-Use & Browser-Use 3-OS Benchmark Suite

Unified, independent benchmark pyramid for measuring Linger's computer-use and
browser-use accuracy and latency across **macOS**, **Windows**, and **Linux**,
with direct speed and accuracy parity scoring against **Codex**.

## Three-Tier Pyramid

| Tier       | Scope                                                                                   | LLM Required            | Runtime / OS                             | When to Run                                                                                             |
| ---------- | --------------------------------------------------------------------------------------- | ----------------------- | ---------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| **Tier 0** | Driver & `ui_exec` contract + latency probe (`TestThreeOSBenchmark`)                    | No                      | ~30–60 s                                 | Every local-daemon / UI runtime / browser change; on-demand GitHub Action                               |
| **Tier 1** | 9 deterministic synthetic tasks (6 web + 3 native) across all 3 OSes (`tier1/`)         | Yes (or scripted smoke) | ~5–10 min (1 round) / ~20 min (3 rounds) | PR A/B, prompt/helper tuning, fast Codex parity gate (27/27 accuracy, `<=110%` median in `>=8/9` cases) |
| **Tier 2** | 20 hard E2E tasks/OS (`tier2/suite3os.py`: 15 frozen MiniWoB++ web + 5 native OS tasks) | Yes                     | ~30–60 min                               | Major releases, full Codex parity benchmark, any future driver swap A/B                                 |

## Quick Commands

### Run benchmark self-tests (zero external deps)

```bash
python3 -m unittest discover -s apps/computer/benchmarks/ui-benchmark -p 'test_*.py' -v
```

### Tier 0: 0-LLM Driver & Runtime Contract Benchmark

```bash
cd apps/computer/local-daemon
LINGER_3OS_BENCH=1 \
  LINGER_PLAYWRIGHT_COMPAT_NODE="$(which node)" \
  LINGER_PLAYWRIGHT_COMPAT_ENTRY="$(pwd)/../node_modules/@playwright/mcp/cli.js" \
  go test -v -count=1 ./internal/linger/localtools -run '^TestThreeOSBenchmark$'
```

Pass `LINGER_3OS_BENCH_OUT=/path/to/report.json` to emit a machine-readable JSON report.

### Tier 1: Deterministic 9-Case 3-OS Suite

Start one fresh fixture trial (macOS builds `Linger UI Benchmark.app` automatically
into `$TMPDIR`; Linux uses `gtk_fixture.py`; Windows uses built-in PowerShell WinForms
`win_fixture.ps1`):

```bash
python3 apps/computer/benchmarks/ui-benchmark/tier1/fixture.py long-chain /tmp/trial/linger/long-chain/r1 --stay
```

On Windows without Python installed, native desktop cases can also be launched directly:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File apps\computer\benchmarks\ui-benchmark\tier1\win_fixture.ps1 -Task long-desk -OutDir C:\Temp\trial-r1
```

Score a completed evidence directory (JSON or Markdown table with 4-phase latency split):

```bash
python3 apps/computer/benchmarks/ui-benchmark/tier1/score.py /path/to/evidence \
  --candidate linger --reference codex --rounds 3 --markdown
```

### Tier 2: 20-Case 3-OS Hard Suite (`suite3os`)

List all 20 cases for each OS:

```bash
python3 apps/computer/benchmarks/ui-benchmark/tier2/suite3os.py list --os darwin
python3 apps/computer/benchmarks/ui-benchmark/tier2/suite3os.py list --os windows
python3 apps/computer/benchmarks/ui-benchmark/tier2/suite3os.py list --os linux
```

Start and grade a trial (set `LINGER_BENCH_SUITE20_DIR` for frozen MiniWoB++ and MacArena
upstream archives; Windows and Linux native tasks are 100% self-contained):

```bash
python3 apps/computer/benchmarks/ui-benchmark/tier2/suite3os.py start win-local-html-form /tmp/t2/r1 --seed 19376 --os windows
python3 apps/computer/benchmarks/ui-benchmark/tier2/suite3os.py grade win-local-html-form /tmp/t2/r1
python3 apps/computer/benchmarks/ui-benchmark/tier2/suite3os.py report /tmp/t2 --candidate linger --reference codex --os windows --rounds 3 --markdown
```

## Ownership & Skill Entry

See [`.agents/skills/verify-linger/features/computer-browser-use-benchmark.md`](../../../../.agents/skills/verify-linger/features/computer-browser-use-benchmark.md)
for the operator protocol, evidence rules, and GitHub Actions usage.
