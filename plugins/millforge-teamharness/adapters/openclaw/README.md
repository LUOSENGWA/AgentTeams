# TeamHarness OpenClaw Adapter

Skeleton. The OpenClaw adapter is a later phase; this directory fixes the
bundle layout and the plugin identifier (`millforge-teamharness`) ahead of
the implementation.

## Planned lifecycle

- **Install** — project `../../contract.yaml` onto the OpenClaw runtime
  (workspace agent tree, skills, MCP server) and register the plugin.
- **Upgrade** — re-run the install; a content-hash marker makes it a no-op
  when the bundle content is unchanged (same pattern as the QwenPaw
  adapter).
- **Reload** — the OpenClaw worker picks up the updated workspace on its
  next session start.

`install.sh` and `uninstall.sh` are idempotent no-op stubs: they only check
the bundle layout and print status.
