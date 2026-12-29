# Bundled Millforge R6 acceptance gate

This directory makes the TeamHarness `acceptance_gate` MCP tool
self-contained. The four gate files are copied verbatim from the Millforge
repository, branch `feat/r6-acceptance-gate-v2.2` at commit `19bad73`
("fix(gate): v2.2 flags BOM only before first command; preserve
BOM-before-prose"; v2.2 was introduced at `ad99fb3`). Do not edit them by
hand here — change Millforge first, then re-copy.

| File | Millforge source | sha256 |
| --- | --- | --- |
| `r6_acceptance_gate.py` | `tools/r6_acceptance_gate.py` (v1, unchanged) | `c101db6ee9163b33d8ef03cbbd6a582dfe3f353a176b8a061fcffdc4fcc9434d` |
| `r6_acceptance_gate_v2.py` | `tools/r6_acceptance_gate_v2.py` (v2.1, unchanged) | `f27fcc7b6f54430cdc438a549e93c8e146d65f8540c43cd6b37a53b7f867d5f2` |
| `r6_acceptance_gate_v2_2.py` | `tools/r6_acceptance_gate_v2_2.py` (entry point) | `c8b087f2a9d282393e763860b6fd4a075b1614cf757d272578a849f03e5e8ac8` |
| `R6-ACCEPTANCE-GROUNDING.json` | `tools/R6-ACCEPTANCE-GROUNDING.json` | `52b66119209ae853580177be55df26e23645b9c612e7932a4afcf47923d9ef2f` |

## What the tool runs

`mcp/acceptance/gate.py` exposes `acceptance_gate(task, workspace)`.
For both tasks it runs `r6_acceptance_gate_v2_2.py` via `sys.executable`,
after copying these four files into a fresh temporary directory, and asks
the gate to write its JSON report to a temporary `--json-out` file. The
subprocess timeout is 120 s and `PYTHONDONTWRITEBYTECODE=1` is set so the
gate's imports never write `__pycache__` into the task workspace. The
workspace is read-only to the tool.

- `R6-SW-02` (default): 36 checks (`millforge-r6-acceptance-gate/v2.2`) =
  v1 31 + `SW-ROBUST-HUGE` / `SW-EVIDENCE-RUN6` / `SW-EVIDENCE-COUNT` /
  `SW-SIZE-2KIB` + `SW-EVIDENCE-PAIR`.
- `R6-OPS-01`: 13 checks via the v2.2 wrapper (v1 `gate_ops`).
- `SW-EVIDENCE-PAIR` (public SPEC §8): every recorded run in `test.log`
  needs a `$ ` command line paired with an `exit: <integer>` line, at
  least the visible-suite run plus a post-fix check, and a successful
  `exit: 0` run. A UTF-8 BOM directly before the first `$ ` command is a
  violation; a BOM before prose is tolerated when the pairs remain valid.

## MCP contract

- Arguments: `task` (`R6-SW-02` default, or `R6-OPS-01`), optional
  `workspace` string; unknown arguments are rejected.
- Workspace resolution: explicit `workspace`, else
  `AGENTTEAMS_TASK_WORKSPACE`, else `AGENTTEAMS_WORKSPACE`, else the
  current directory; the resolved directory must exist.
- Success payload: `ok: true`, `tool`, `task_id`, `workspace`, `verdict`
  (`PASS`/`REJECT`), `checks_total`, `checks_failed`, `blocking_failed`,
  `checks_skipped`, `failed_ids`, `failed` (only failed checks, each with
  `id`, `status`, `blocking`, `expected`, `observed`, `hint`, `provenance`),
  `schema`, `gate_version`, `duration_ms`.
- Tool/argument errors: `ok: false` plus `error`, `message` and a `stderr`
  tail; the server sets the MCP `isError` flag. A gate run that ends in
  `REJECT` is a successful tool call (`ok: true`, `verdict: REJECT`).

## Refreshing the bundled gate

1. Update the Millforge gate on its branch and run its
   `golden-tests/tests/test_r6_acceptance_gate_v2_2.py`.
2. Copy the four files above from Millforge `tools/` into this directory.
3. Update the source commit and sha256 table here; update `GATE_SCRIPT` in
   `gate.py` only if the entry-point filename changes, and update the
   check counts/description in `mcp/common/tool_schemas.py`.
4. Refresh the reference fixtures under
   `plugins/tests/teamharness/mcp/fixtures/acceptance_gate/` if the
   Millforge reference fixtures changed, then run
   `plugins/tests/teamharness/mcp/test_acceptance_gate.py`.

## Tests

`plugins/tests/teamharness/mcp/test_acceptance_gate.py` exercises the
real bundled gate (empty-workspace `REJECT`, reference-fixture `PASS` for
both tasks, and real `SW-EVIDENCE-PAIR` failures) plus the wrapper
contract. The fixtures are copies of Millforge
`golden-tests/fixtures/f047v2/sw_v2_reference` (SW-02) and
`golden-tests/fixtures/f047/a3_clean_ops` (OPS-01); `app/__pycache__` and
`review.md` are not copied. Because `.gitignore` excludes `*.log`, the SW-02
fixture stores `test.log` as `test.log.fixture`; the test helper restores the
name when copying the fixture into a temporary workspace.
