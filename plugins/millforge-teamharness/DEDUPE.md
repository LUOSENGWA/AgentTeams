# Dedupe status

The `mcp/`, `prompts/`, and `skills/` trees in this bundle are **P0
compatibility copies** of the TeamHarness implementation that still lives
under `plugins/teamharness`. They exist so the portable bundle is
self-contained while the legacy plugin and this bundle coexist until the
switch-over.

This duplication is **time-boxed**: at the switch-over, the split modules
from issue #1452 replace `mcp/` and the copied trees are removed from this
bundle. The switch-over PR must not leave a second copy of the
implementation behind.

## Follow-ups

- The DeepSeek Harness adapter still ships its npm package under the name
  `agentteams-teamharness-dsh`
  (`plugins/teamharness/adapters/deepseek-harness/package.json`). Whether
  that package name follows the bundle rename is a separate decision and is
  pending evaluation.
