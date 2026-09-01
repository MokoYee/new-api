# Seedance Upstream Integration Standard

All new Seedance-compatible upstream channels MUST follow this standard.

## 1. Unified Public Protocol

Do not add an upstream-specific public route. Clients continue to use the
platform protocol.

### Materials

```text
POST /api/v3/?Action=<Action>&Version=2024-01-01
Authorization: Bearer <platform-token>
Content-Type: application/json
```

Supported Actions:

```text
CreateAssetGroup
ListAssetGroups
GetAssetGroup
UpdateAssetGroup
DeleteAssetGroup
CreateAsset
ListAssets
GetAsset
UpdateAsset
DeleteAsset
CreateVisualValidateSession
GetVisualValidateResult
```

### Video tasks

```text
POST /api/v3/contents/generations/tasks
GET  /api/v3/contents/generations/tasks/{task_id}
```

The public DTOs, response envelopes, status values, error codes, and platform ID
formats are stable contracts. An upstream adapter MUST convert between these
contracts and its private protocol.

## 2. Layer Boundary

```text
Router -> Controller -> Service -> Upstream Adapter
```

- Router: reuse the unified routes.
- Controller: parse and return only unified DTOs.
- Service: enforce authorization, channel selection, persistence, state
  transitions, bounded repair/replay, billing orchestration, and error
  sanitization.
- Adapter: implement upstream authentication, request/response conversion,
  provider-specific error classification, and private protocol capabilities.

Provider checks MUST NOT be added to the public Controller when the behavior
belongs in an adapter.

The service may consume provider-neutral capabilities and error semantics. It
MUST NOT inspect a private error code, response path, or raw message to trigger
provider-specific recovery, and it MUST NOT use provider-name checks as a
substitute for registry membership.

## 3. Channel Configuration

A new integration MUST define a unique channel type, register its task adapter
in the existing task dispatch, and register its material adapter exactly once in
the material adapter registry.

The material registry is the only source of supported material providers. The
following behavior MUST derive from it:

- eligible stateful channel selection;
- material adapter lookup;
- repairable material queries;
- compatibility-route material scope;
- token ownership enforcement for grouped and ungrouped materials.

Do not duplicate registered providers in a switch, slice, query filter, or
Controller condition. Provider-specific behavior belongs in the adapter and is
not a second provider registry.

Read the following from channel configuration:

- upstream base URL;
- API key, secret, or other credentials;
- proxy settings;
- supported models;
- provider-specific optional settings.

Do not hardcode an upstream domain or add a provider-specific environment
variable. Validate required configuration before sending a request. Never log
credentials or authorization headers.

## 4. Task Adapter

Implement `channel.TaskAdaptor` under `relay/channel/task/<provider>/` and
register it through `relay/relay_adaptor.go`.

The adapter MUST implement:

- public request validation and task-action selection;
- extraction and validation of bounded request facts needed by shared billing;
- upstream URL, header, and body construction;
- task submission and upstream task-ID parsing;
- polling request and response conversion;
- queued, running, success, and failure status mapping;
- completion result and error extraction;
- normalized usage or completion facts needed by shared billing adjustment;
- supported model metadata.

Public responses use the platform task ID for every adapter, including K23,
through the Ark compatibility route. Persist the upstream task ID separately
as a private binding used by polling. Historical K23 records that already
exposed upstream IDs remain readable only through compatibility lookup.

Every upstream terminal failure MUST map to the internal failure state so the
shared asynchronous refund path executes.

The task adapter MUST NOT contain a provider price table, hidden billing ratio,
or an independent debit/refund path.

## 5. Material Adapter

Implement `videoMaterialAdapter` in the `service` package and register its
channel type once in the material adapter registry. Adapter lookup, eligible-
channel selection, repair scope, compatibility scope, and ownership checks MUST
consume that registry.

The adapter contract covers:

```text
Provider
ValidateChannel
MaterialLibraryIdentity
CreateGroup
UpdateGroup
DeleteGroup
CreateAsset
RefreshAsset
UpdateAsset
DeleteAsset
```

Map unsupported optional capabilities explicitly. Do not add a public route or
invent an upstream operation to emulate an unsupported capability.

真人素材认证属于可选能力。统一层必须保持火山两步 Action 契约，使用短期会话
绑定原 Token 和素材渠道，并在成功查询后登记 `LivenessFace` 素材组。未实现该
能力的适配器必须返回明确的不支持错误，不能切换到另一个素材库或伪造本地组。
`BytedToken` 和含令牌的 H5 链接不得写入日志或明文持久化。

Model provider-specific recovery as a narrow optional adapter capability. The
adapter identifies the exact upstream condition and performs the private
protocol operation; shared orchestration decides whether recovery is allowed
and limits replay.

Lists MUST read token-scoped local records. Do not return a shared upstream
account listing directly to clients.

## 6. IDs, Ownership, And Persistence

Use platform-generated public IDs:

```text
group-...
asset-...
task_...
```

Persist the upstream binding in the existing local models:

- material group: `token_id`, public ID, channel ID, adapter key, upstream group
  ID, lifecycle state, and idempotency data;
- material: `token_id`, public ID, group ID, channel ID, adapter key, source URL,
  upstream identity, lifecycle/polling state, and idempotency data;
- task: public task ID, channel ID, upstream task ID, polling data, and billing
  snapshot.

All unified material reads and writes MUST query by `token_id` and public ID.
`user_id` is audit metadata and MUST NOT be an authorization fallback. This
also applies when `group_id` is absent or zero.

Public responses MUST NOT expose upstream IDs, channel metadata, credentials,
or raw upstream responses. Historical K23 records that previously exposed an
upstream ID remain readable through compatibility lookup, but all new group,
material, task, and visual-validation records use platform-generated public IDs.
Material repair keeps the platform public ID while replacing only the private
upstream binding. `GetAsset` may return an HTTP(S) material URL that
the adapter has confirmed from the upstream detail response. It MUST NOT use
the client's original upload URL as a substitute when the upstream URL is
missing or invalid.

### Ark task callbacks

The Ark task endpoint owns `callback_url` for all task adapters. The unified
layer validates and stores the URL, removes the field before calling the
adapter, and posts the same Ark task-detail shape to the client URL after
persisted `queued`, `running`, `succeeded`, `failed`, or `expired` state
changes. A callback is best-effort and is retried at most three times with a
five-second request timeout. Non-Ark task routes retain their existing
provider-specific behavior.

## 7. Stateful Channel Selection

Resolve a new stateful material channel from the calling token's permitted
groups and optional fixed-channel restriction.

```text
no configured candidate       -> asset_channel_not_configured
no usable candidate           -> asset_channel_unavailable
one channel-scoped library -> select that channel
multiple channel libraries -> asset_channel_ambiguous
```

This multi-candidate rule applies only while creating a new material group or
an ungrouped material. An adapter must derive a secret-free compatibility hash
from every field that determines material visibility, including the material
endpoint, material credential or tenant, region, project, pool, or equivalent
namespace. Combine the hash with the channel ID; it versions that channel's
library identity but never merges channels. Persist the selected channel before
the upstream write and never replay that write to another library.

An existing material group or material keeps its legacy primary channel for
management compatibility. Task submission resolves `asset://` through the
binding for the selected effective material library. Missing snapshots are
created in `video_asset_bindings` and `video_asset_group_bindings`; the primary
binding is not overwritten. Task-time repair may select another channel only
under the repair contract; if more than one repair target remains possible,
return `asset_channel_ambiguous` instead of applying the new-resource selection
rules.

`MaterialLibraryIdentity` is a compatibility hash, not a sharing instruction.
Effective identity follows this contract:

```text
provider + channel_id + adapter compatibility hash
```

Changing channel credentials or namespace settings produces a new target
library identity. Existing bindings remain historical snapshots; a later task
creates or reuses a binding in the new identity before upstream submission.

Do not use weighted random selection or cross-request success affinity for
stateful material creation. Reject a multi-key channel unless the exact
credential identity is persisted for future operations. Candidate ordering must
not grant channel access, override auto-group order, or mutate existing resource
bindings. Never expose the physical-library identity or credential-derived
fingerprints in client errors or ordinary logs.

Errors MUST remain provider-neutral and MUST NOT reveal channel IDs, channel
names, base URLs, or credentials.

## 8. Material Lifecycle

For create operations:

1. Validate the unified DTO and optional `Idempotency-Key`.
2. Insert a local creating placeholder before the upstream write.
3. Call the upstream outside the database transaction.
4. Persist the upstream binding and resulting lifecycle state.
5. Distinguish a confirmed rejection from an unknown network outcome.

An `Idempotency-Key` is scoped by `token_id`. Replaying the same request returns
the existing result; reusing the key with different parameters returns a
conflict.

For update, refresh, and delete operations, use conditional state transitions
and compare-and-swap finalization. A late poll MUST NOT overwrite deleting or
deleted state. Repeated delete MUST be idempotent.

### Provider Error And Recovery Boundary

The adapter MUST translate private upstream failures into structured shared
semantics such as:

- confirmed rejection versus unknown outcome;
- not found;
- retryable create rejection;
- capacity exhausted;
- sanitized public code and message.

For a confirmed upstream business rejection, the unified response may preserve
the upstream `code` and `message` when both values are safe for clients and do
not contain upstream identities, channel metadata, credentials, or internal
diagnostics. Transport failures, unknown outcomes, malformed responses, and
internal errors MUST continue to use stable provider-neutral errors.

Recognize destructive recovery conditions only from verified status and error
signatures. A fuzzy message match is insufficient. Provider-specific status
codes, JSON paths, strings, cleanup APIs, and asset-selection rules MUST remain
inside the adapter.

Shared orchestration owns the recovery policy:

1. Never recover or replay when the outcome is unknown, including transport
   errors, timeouts, malformed success responses, and 5xx responses.
2. Invoke an optional adapter recovery capability only after a confirmed,
   structured classification.
3. Require the adapter recovery implementation to hold a channel-scoped lease
   before destructive capacity cleanup.
4. Replay the original write at most once and keep the same public request ID.
5. Mark invalidated local bindings for on-demand repair without changing their
   public IDs, token ownership, or source URLs.
6. Log the replay as a second attempt while keeping the normal single-attempt
   path unchanged.

## 9. Material Use In Tasks

Before task distribution, resolve every `asset://<public-id>` by `token_id`.

The resolver MUST:

- reject unknown, deleted, failed, or not-ready materials;
- require all referenced materials to share one channel and adapter key;
- verify current token/group/model authorization;
- rewrite only the internal upstream request with upstream material identities;
- lock task dispatch and retries to the persisted material channel.

When the selected upstream requires `GroupId` but the public request omits a
group, the adapter may declare a fallback-group capability. Shared orchestration
must reuse one durable hidden upstream group per `token_id` and physical
material-library identity. The mapping is internal, lease-protected, and never
returned by `ListAssetGroups`; deleting one asset must not delete a shared
fallback group.

Repairable material lookup MUST accept the registered provider set from the
material adapter registry. Do not hardcode provider names in the query. Only a
platform material ID owned by the calling token may enter automatic repair;
arbitrary or unknown IDs must retain the normal invalid-material response.

The unified video task endpoints, including the Ark-compatible endpoint, may
additionally resolve a platform material owned by a different Token when its
`user_id` matches the caller. This is task-time transfer only: ordinary
material reads and writes remain Token-scoped. The transfer must reuse a
private binding cache keyed by source public asset ID, target Token, and
physical material-library identity, and must not mutate the source material
binding or expose the cached upstream identity.

Never return the rewritten upstream identity to the client. Do not move a
stateful material to another channel implicitly.

## 10. Billing And Refund

Use the shared lifecycle:

```text
validate bounded multipliers
  -> EstimateBilling
  -> PreConsumeBilling
  -> submit
  -> AdjustBillingOnSubmit
  -> SettleBilling
  -> poll
  -> AdjustBillingOnComplete or RefundTaskQuota
```

Follow `pkg/billingexpr/expr.md` and the quota-safety rules in the root
`AGENTS.md`. Never cast an unbounded upstream value directly to quota.

Seedance-compatible unified and compatibility task routes MUST use the client-
facing model's configured `tiered_expr`. Missing dynamic pricing configuration
must fail as model pricing not configured; do not silently fall back to a fixed
model price or adapter-local legacy table.

Create and persist a billing snapshot during pre-consume. Settlement,
supplementary deduction, retries, and asynchronous refunds MUST use that frozen
snapshot so later administrator edits cannot change an in-flight task's price.
The adapter may normalize bounded request or completion facts, but pricing
policy remains model configuration owned by the shared billing layer.

Preserve the original request ID so the initial consumption, adjustment, and
refund logs can be queried as one chain.

## 11. Acceptance Tests

A new integration is incomplete until tests cover:

- unified request and response conversion;
- missing, unusable, ambiguous, and unique channel selection;
- cross-token material access denial;
- public ID generation and upstream ID hiding;
- material lifecycle, idempotency, and delete/poll races;
- `asset://` rewriting, channel locking, and mixed-channel rejection;
- registry-derived selection, repair scope, compatibility scope, and ungrouped
  material token isolation without provider-specific lists;
- exact provider error classification and rejection of fuzzy lookalikes;
- no cleanup or replay for transport, timeout, malformed, or 5xx unknown
  outcomes;
- channel-scoped cleanup serialization and exactly one successful replay;
- queued, running, success, failure, malformed, and transport polling results;
- required model-level tiered pricing, frozen-snapshot settlement, final
  adjustment, and full terminal-failure refund;
- provider-neutral public errors and secret-free logs;
- unchanged unified public routes and response contracts;
- SQLite, MySQL, and PostgreSQL compatibility.

Run focused package tests and `go test ./...` before release.
