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
  transitions, billing orchestration, and error sanitization.
- Adapter: implement upstream authentication and request/response conversion.

Provider checks MUST NOT be added to the public Controller when the behavior
belongs in an adapter.

## 3. Channel Configuration

A new integration MUST define a unique channel type and register it in the
existing internal dispatch.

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
- bounded pre-consume billing-ratio estimation;
- upstream URL, header, and body construction;
- task submission and upstream task-ID parsing;
- polling request and response conversion;
- queued, running, success, and failure status mapping;
- completion result and error extraction;
- submit-time or completion-time billing adjustment when required;
- supported model metadata.

Public responses use the platform task ID. Store the upstream task ID only in
task private data. Polling MUST continue through the task's persisted channel.

Every upstream terminal failure MUST map to the internal failure state so the
shared asynchronous refund path executes.

## 5. Material Adapter

Implement `videoMaterialAdapter` in the `service` package and register the
channel type in both adapter lookup and eligible-channel selection.

The adapter contract covers:

```text
Provider
ValidateChannel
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
`user_id` is audit metadata and MUST NOT be an authorization fallback.

Public responses MUST NOT expose upstream IDs, source URLs, channel metadata,
credentials, or raw upstream responses.

## 7. Stateful Channel Selection

Resolve a new stateful material channel from the calling token's permitted
groups and optional fixed-channel restriction.

```text
no configured candidate       -> asset_channel_not_configured
no usable candidate           -> asset_channel_unavailable
multiple usable candidates    -> asset_channel_ambiguous
exactly one usable candidate  -> persist the binding
```

Do not use weighted random selection for stateful material creation. Reject a
multi-key channel unless the exact credential identity is persisted for future
operations.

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

## 9. Material Use In Tasks

Before task distribution, resolve every `asset://<public-id>` by `token_id`.

The resolver MUST:

- reject unknown, deleted, failed, or not-ready materials;
- require all referenced materials to share one channel and adapter key;
- verify current token/group/model authorization;
- rewrite only the internal upstream request with upstream material identities;
- lock task dispatch and retries to the persisted material channel.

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
- queued, running, success, failure, malformed, and transport polling results;
- pre-consume, final adjustment, and full terminal-failure refund;
- provider-neutral public errors and secret-free logs;
- unchanged unified public routes and response contracts;
- SQLite, MySQL, and PostgreSQL compatibility.

Run focused package tests and `go test ./...` before release.
