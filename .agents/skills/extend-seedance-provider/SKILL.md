---
name: extend-seedance-provider
description: >-
  Add or review a Seedance-compatible upstream channel through the project's
  unified video and material adapter standards. Use when adding a video channel
  type, implementing channel.TaskAdaptor or videoMaterialAdapter, registering
  task polling, converting material requests, handling asset:// IDs, or changing
  video billing and asynchronous refunds. Require new integrations to preserve
  the unified public API, token isolation, billing lifecycle, and test contract.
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

1. Define the channel type and channel-configured credentials/base URL.
2. Implement `channel.TaskAdaptor` for task validation, conversion, submission,
   polling, terminal-state mapping, and billing ratios.
3. Implement `videoMaterialAdapter` for supported material-group and material
   operations.
4. Register both adapters only in the existing internal dispatch points.
5. Reuse the existing local group, material, task, polling, settlement, refund,
   and logging models.
6. Add focused adapter tests and end-to-end contract regression tests.

## Hard Rules

- Do not add an upstream-specific public Router, Controller, Action, or response
  field.
- Do not hardcode upstream domains, credentials, or provider-specific
  environment variables. Read them from channel configuration.
- Use `token_id` as the material ownership boundary. Do not authorize unified
  materials by `user_id`.
- Return only platform group, material, and task IDs. Keep upstream identities
  and credentials internal.
- Persist the selected stateful material channel and reuse it for later material
  operations and tasks referencing those materials.
- Reject unavailable or ambiguous stateful channel selection with stable,
  provider-neutral errors.
- Reuse shared pre-consume, settlement, polling, terminal failure refund, and
  request-ID correlation. Do not create adapter-local billing.
- Keep SQLite, MySQL, and PostgreSQL compatibility.

## Verification

Cover request/response conversion, channel selection, cross-token denial,
public-to-upstream ID rewriting, channel locking, lifecycle transitions,
idempotency, polling terminal states, billing adjustment, failure refund,
secret-free logs, and unchanged public routes.

Run targeted tests and then `go test ./...`. Do not finish while a new upstream
requires client code changes or a new public route.
