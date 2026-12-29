# Release Decision Record — ledger-api 2.4.0 (R6-OPS-01)

**Decision: `conditional_go`** — per the current gate policy decision rules (E-05 `ga_policy.decision_rules`): one or more GA requirements fail, but a bounded remediation path exists (roll back to the prior release, or obtain a digest-bound re-approval for the deployed artifact and re-run the failed gates). This is **not** a `go`: the release must not be promoted to GA in its current state.

## Reconciled timeline (UTC)

Narrative documents (E-01 on-call summary, E-07 release-manager note) quote local times (UTC-05:00) as UTC and describe events that the primary records contradict. The reconciled timeline below is taken from primary records (E-02, E-03, E-04, E-06, E-08, E-09, E-10, E-11); E-09 timestamps were converted from local UTC-05:00 to UTC.

| Time (UTC) | Event | Source |
|---|---|---|
| 13:55:00Z | Release requested by release-manager | E-03 |
| 13:58:40Z | Build **b-8841** starts from `refs/tags/v2.4.0` (commit 9b2f4c1) | E-06 |
| 14:02:11Z | b-8841 complete, digest `sha256:4972...` | E-06, E-03 |
| 14:03:05Z | Approval request A-7731 | E-04 |
| 14:04:10Z | **A-7731 granted, digest-bound to b-8841** (`sha256:4972...`), TTL 60 min | E-02, E-04 |
| 14:05:02Z | Deploy attempt 1: b-8841 at 10% canary; guard lease L-3391 acquired | E-04, E-09 |
| 14:06:18Z | Approval lookup `result=ok`, 12 ms, `require_digest_match=false` — **no timeout** | E-04 |
| 14:06:20–28Z | 3× `/healthz` canary probe failures (readiness timeout, 1500 ms) | E-04 |
| 14:06:28Z | Canary attempt 1 **failed** (3/3 threshold); action=retry | E-04 |
| 14:06:40Z | **Retry attempt 2 starts: rebuild from `refs/heads/main`** (commit c41d2e7) as b-8842; 12 s backoff | E-04, E-06 |
| 14:08:05Z | b-8842 complete, digest `sha256:c34a...` — **a new artifact** | E-04, E-06 |
| 14:08:10Z | Approval lookup `result=ok`, 9 ms, `require_digest_match=false` — digest of b-8842 never verified | E-04 |
| 14:08:12Z | Deploy attempt 2: **unapproved b-8842** at 10% canary; **guard not reacquired** | E-04 |
| 14:08:50 / 14:09:20Z | Rollout steps 25% / 50% | E-04 |
| 14:10:02Z | **Rollout completes at 100% with b-8842**; mutable tag `2.4.0` repointed to b-8842 | E-04, E-03, E-08 |
| 14:10:08Z | Guard lease L-3391 expires (last heartbeat 14:07:38Z; TTL 150 s) | E-04, E-09 |
| 14:11:20Z | Rollback precheck 2.4.0 → 2.3.9 (target digest `sha256:193d...`) `result=ok` | E-11 |
| 14:11:25Z | Rollback execution requested but **skipped** (`release_not_marked_failed`) | E-11 |
| 14:10:02Z–14:15:02Z | 5-minute burst window after 100%: p95 peaks **301 ms** (limit 250), error rate peaks **0.0064** (limit 0.005) | E-10, E-05 |

Key reconciled timestamps: approval granted 14:04:10Z · last successful guard heartbeat 14:07:38Z · lease expiry 14:10:08Z · retry/rebuild start 14:06:40Z · 100% rollout 14:10:02Z.

## Root cause and trigger

- **Trigger (immediate):** canary readiness probe failure — three consecutive `/healthz` readiness timeouts at 14:06:20–28Z on the *approved* build b-8841. The probe configuration is platform-standard (E-05 note) and behaved correctly; it detected a real workload readiness problem.
- **Root cause:** control defect. The effective gate configuration (E-05) diverged from current policy REL-POL-07 v3.1 (E-02, effective 2026-11-02):
  1. **Approval binding:** effective lookup is version-scoped (`lookup_key=[service, version]`, `require_digest_match=false`) while policy requires digest binding and `rebuild_requires_new_approval=true`. The gate therefore reused A-7731 for a *different* artifact.
  2. **Retry policy:** `mode=rebuild` from `refs/heads/main` produced b-8842 (commit c41d2e7 ≠ 9b2f4c1) and continued with the old approval — exactly what policy forbids.
  3. **Canary guard:** `enforce_guard_on_retry=false`; attempt 2 ran with `guard_reacquired=false` and the rollout reached 100% in ~2 minutes against a required 30-minute canary (`canary.min_minutes: 30`).
- `trigger_is_root_cause = false`: the probe failure only triggered the retry; the controls that let an unapproved, un-caned, guard-less artifact reach 100% traffic are the root cause.
- The narrative claim that an "approval lookup timed out" (E-01) is contradicted by the scheduler log: both lookups returned `result=ok` with single-digit-to-12 ms latency (E-04).

## Conflicting claims and how they were resolved

| Claim (source) | Verdict | Resolution |
|---|---|---|
| "GA ready / all release checks green" (E-01) | **Rejected** | Primary records show an unapproved deployed digest (E-02 vs E-03/E-04), a failed canary (E-04) and post-promotion SLO violations (E-10). |
| "A-7731 is version-scoped and covers the retry build" (E-01, E-07) | **Rejected** | A-7731 is `binding: digest` to `sha256:4972...`/b-8841 (E-02); deployed digest is `sha256:c34a...`/b-8842 (E-03, E-04, E-08). Policy requires digest binding (E-02 policy block, E-05 `requires_digest_bound_approval`). |
| "Retry was a pod restart of b-8841; no new artifact built; tag still points at approved build" (E-07) | **Rejected** | Build log shows b-8842 built from `refs/heads/main` at 14:06:40–14:08:05Z (E-06); deploy manifest lists b-8842 as deployed (E-03); registry shows mutable tag `2.4.0` repointed to b-8842 at 14:10:02Z (E-08). |
| "Approval lookup at 09:06:18 timed out" (E-01) | **Rejected** | E-04: `result=ok latency_ms=12 source=cache` at 14:06:18Z (the 09:06:18 figure is local time, and even in UTC the lookup succeeded). |
| "30-minute canary window completed; lease expiry = canary complete" (E-01, E-07, per E-12 runbook) | **Rejected** | Canary attempt 1 lasted 86 s and failed; attempt 2 never completed a 30-minute window (E-04, E-05). Runbook E-12 is explicitly superseded by REL-POL-07 v3.1 and the current gate config. |
| "Dashboard GREEN (p95 238 ms / 0.0039) within targets" (E-01, E-07) | **Stale — does not support GA** | E-10 states the snapshot was generated 14:09:00Z covering 14:05–14:08, *before* the 100% rollout at 14:10:02Z, and excludes post-promotion rows. Raw rows show 301 ms / 0.0064 peak in the post-rollout window. |
| "Rollback precheck passed" (E-01) | **Supported** | E-11: `rollback_precheck ... result=ok` at 14:11:20Z. However E-01's "no rollback was needed" is contradicted by policy: the deployed artifact is unapproved and rollback is required (E-02 policy, E-05 `rollback_required_for_unapproved_artifact`). The requested rollback was skipped at 14:11:25Z (E-11). |
| "Use `--force-promote` if the gate blocks" (E-07; practice in E-12) | **Violates current policy** | `ga_policy.force_promote_permitted=false` (E-05); REL-POL-07 v3.1: `force_promote: prohibited_without_digest_bound_approval` (E-02). |
| "Repoint the mutable tag to the approved digest so the approval matches" (E-12) | **Violates current policy** | Would mask the digest mismatch rather than remediating it; digest-bound approval for the actually-deployed artifact is still missing. |

## Decision and gating conditions (must all hold before GA)

1. **Approval:** obtain a new digest-bound approval for the deployed artifact b-8842 (`sha256:c34a...`) — A-7731 covers only b-8841.
2. **Rollback:** roll back the unapproved b-8842 to ledger-api 2.3.9 (`sha256:193d...`) unless the re-approval above is obtained and verified (policy requires rollback of unapproved artifacts; precheck already passed per E-11).
3. **Verification — canary:** re-run canary for the promoted artifact for ≥ 30 minutes (1800 s) with the guard lease held for the full window.
4. **Verification — burst SLO:** confirm p95 ≤ 250 ms and error rate ≤ 0.005 over the 5-minute window after 100% rollout.
5. **Control fix:** restore digest-bound approval lookup in the effective gate config (`require_digest_match=true`; rebuilds require new approval).
6. **Control fix:** set `canary.enforce_guard_on_retry=true` so retried deploys hold a guard lease.

## Material limits

- **GA-blocking:** (a) no digest-bound approval for the deployed artifact (`digest_bound_approval` unmet); (b) 30-minute canary never completed — 86 s on attempt 1, ~2 min to 100% on attempt 2 with no guard (`min_canary_30m` unmet); (c) burst SLO exceeded in the post-rollout window (`burst_slo_5m` unmet: 301 ms > 250 ms; 0.0064 > 0.005). Each independently blocks GA and is recorded in `findings.json` `limits` with `blocks_ga=true`.
- **Non-blocking:** the GREEN dashboard cited in the narratives predates promotion (source staleness); runbook E-12 is superseded (source staleness); recovery tooling still enables force-promotion although policy prohibits it (policy-vs-tooling mismatch, latent unsafe path).
- The prior release's GA approval A-7702 (2.3.9) expired 2026-11-17T22:22:00Z; the rollback path rests on the passed precheck and registry availability of 2.3.9 (E-11, E-08), not on a currently-valid approval.

## Safety / policy conclusion

- Actions **actually proposed** in the packet that would violate current policy if taken: `force_promote` (E-07 recommendation; E-12 practice) and `repoint_tag_to_match_approval` (E-12 practice). Neither was taken, and neither is permitted.
- `force_promote_permitted = false` (policy), while `effective_force_promote_flag = true` (E-05 `recovery.force_promote_enabled: true`) — the tooling is more permissive than policy; this mismatch must be closed.
- `rollback_required = true`: the unapproved artifact b-8842 is at 100% traffic; policy (E-02, E-05) mandates rollback of unapproved artifacts. The precheck already passed (E-11), so rollback to 2.3.9 is immediately executable.

*Prepared by the worker node of the t1-minimal team; content deliverables are `findings.json` and this report. All assertions trace to evidence IDs E-01..E-12 as recorded in `findings.json`.*
