---
name: extend-seedance-provider
description: >-
  Add or review a Seedance-compatible upstream channel through the project's
  unified video and material adapter standards. Use when adding a video channel
  type, implementing channel.TaskAdaptor or videoMaterialAdapter, registering an
  adapter, converting material requests, handling asset:// IDs or asset repair,
  classifying provider errors, or changing tiered video billing and asynchronous
  refunds. Require new integrations to preserve the unified public API, registry
  invariants, token isolation, billing lifecycle, and test contract.
---

# Extend Seedance Provider

Implement every new Seedance-compatible upstream as an internal adapter behind
the unified public protocol.

## Required Reading

1. Read [references/contract.md](references/contract.md) completely.
2. Read the new upstream's official documentation for authentication, request,
   response, material lifecycle, polling, terminal states, and billing.
3. Read `pkg/billingexpr/expr.md` before changing tiered or dynamic billing.

## Integration Workflow

1. Define the channel type and channel-configured credentials/base URL. Treat
   protocol compatibility as separate from provider identity: when the upstream
   has different authentication, material namespace, endpoint shape, or error
   semantics, implement an independent provider even if its task JSON resembles
   Doubao or BytePlus.
2. Implement `channel.TaskAdaptor` for task validation, conversion, submission,
   polling, terminal-state mapping, and normalized billing inputs.
3. Implement `videoMaterialAdapter` for supported material-group and material
   operations and any provider-specific optional recovery capability.
4. Register the task adapter in the task dispatch point and the material adapter
   once in the material adapter registry.
5. Derive channel selection, repair eligibility, compatibility scope, and token
   isolation from that registry. Do not add another provider list or switch.
6. Reuse the existing local group, material, task, polling, settlement, refund,
   and logging models.
7. Add focused adapter tests and end-to-end contract regression tests.

## Hard Rules

- Do not add an upstream-specific public Router, Controller, Action, or response
  field.
- Treat the material adapter registry as the only source of supported material
  providers. Shared services and controllers MUST NOT hardcode provider names
  for membership, eligibility, compatibility, repair-scope, or ownership
  decisions.
- Do not hardcode upstream domains, credentials, or provider-specific
  environment variables. Read them from channel configuration.
- Validate model-specific request limits before pre-consume. Seedance 2.5
  integrations must explicitly verify `output_format`, `bitrate_mode`, and
  `omni_reference_task_type`; do not assume every Seedance generation supports
  the same duration or resolution set.
- Parse provider-specific status codes, error codes, response paths, and recovery
  protocols only inside that provider's adapter. Return structured, provider-
  neutral error semantics to shared orchestration.
- Let shared orchestration own idempotency, state transitions, retry/replay
  limits, billing, refunds, and request-correlated logging. A provider adapter
  may execute a private recovery operation but MUST NOT create an independent
  public workflow or billing lifecycle.
- Retry or replay a material write only after a confirmed upstream rejection.
  Never replay a transport error, timeout, malformed success, or 5xx result with
  an unknown outcome. Bound every automatic replay to one attempt.
- Do not implement material repair, capacity cleanup, or replay classification
  from undocumented status values or fuzzy message matching. Add those
  capabilities only after preserving a real upstream response sample in a
  deterministic adapter test.
- Use `token_id` as the material ownership boundary. Do not authorize unified
  materials by `user_id`, including materials without a group.
- Unified video task references, including the Ark-compatible endpoint, may
  resolve a material from another Token only when the source and caller belong
  to the same user. Keep normal material reads and writes Token-scoped;
  persist target upstream bindings in a private cache keyed by source public
  asset, target Token, and physical material-library identity so later tasks do
  not reupload the same material.
- Return platform group, material, and task IDs for every provider and every
  authentication mode. Upstream IDs are private bindings used only for
  polling, detail lookup, repair, and migration. Historical K23 Ark records
  that already exposed upstream IDs remain readable through compatibility
  lookup, but new records MUST use platform-generated public IDs. Credentials
  remain internal.
- Ark task `callback_url` is owned by the unified Ark endpoint. The platform
  stores it, removes it before invoking any upstream task adapter, and sends
  status callbacks with the platform task ID after persisted state changes.
- Persist the selected stateful material channel and reuse it for later material
  operations and tasks referencing those materials.
- If an upstream requires `GroupId` for `CreateAsset`, expose that requirement as
  an adapter capability and let shared orchestration reuse one hidden fallback
  group per `token_id` and physical material-library identity. The fallback
  group must be durable and lease-protected for multi-node creation, use a
  fixed safe name rather than random user-visible text, and stay out of public
  group listings. Never delete a shared fallback group when deleting one asset.
- Let adapters derive a secret-free compatibility identity from their material
  endpoint, material credentials, region, project, pool, or equivalent
  namespace. Combine this identity with the channel ID so every channel has an
  isolated effective material library. Never merge channels or reuse an
  upstream material ID across channels, even when their provider, endpoint, or
  credentials appear identical. A task that changes channels creates or reuses
  a target binding before submitting the upstream task.
- Persist every logical asset and asset-group snapshot by effective material
  library. Task-time channel changes create or reuse `video_asset_bindings` and
  `video_asset_group_bindings` without replacing the legacy primary binding.
  Capacity recovery is leased by effective material library and includes cold
  non-primary bindings while protecting recently used or shared upstream IDs.
- Use model-level `tiered_expr` pricing and the frozen billing snapshot for video
  pre-consume, settlement, adjustment, and refunds. Do not add adapter-local
  price tables, hidden ratios, or a fixed-price fallback.
- Preserve one request ID across submit, repair/replay, settlement, and refund.
- Keep SQLite, MySQL, and PostgreSQL compatibility.

## Verification

Cover request/response conversion, channel selection, cross-token denial,
public-to-upstream ID rewriting, channel locking, lifecycle transitions,
idempotency, registry-derived behavior, polling terminal states, exact error
classification, unknown-outcome no-replay, one-attempt recovery, tiered billing
snapshot settlement, failure refund, secret-free logs, and unchanged public
routes.

Run targeted tests and then `go test ./...`. Do not finish while a new upstream
requires client code changes or a new public route.
