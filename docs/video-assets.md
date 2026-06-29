# Video Assets

This document describes the unified asset upload path for video generation models such as `dreamina-seedance-*` and `doubao-seedance-*`.

## Public API

Clients use one platform-level asset URL format:

```text
asset://asset-...
```

Upload an asset:

```http
POST /v1/video/assets
Authorization: Bearer sk-...
Content-Type: application/json
```

```json
{
  "model": "dreamina-seedance-2-0-260128",
  "asset_type": "Image",
  "url": "https://example.com/input.jpg"
}
```

Response:

```json
{
  "id": "asset-20260629160322-abcde",
  "url": "asset://asset-20260629160322-abcde",
  "status": "completed",
  "asset_type": "Image",
  "model": "dreamina-seedance-2-0-260128",
  "created_at": 1782739402,
  "updated_at": 1782739402
}
```

Use the returned `asset://...` in `/v1/video/generations` or compatible video submit endpoints. The relay resolves platform assets to the upstream asset URL and locks the task to the asset's channel.

## Channel Settings

Asset upload is enabled per channel through `ChannelSettings`:

```json
{
  "asset_adapter": "xingyun_tc",
  "asset_base_url": "https://new-api.xingyunaigc.com",
  "asset_group_id": "",
  "asset_poll_interval_seconds": 5,
  "asset_poll_timeout_seconds": 120
}
```

Fields:

- `asset_adapter`: adapter name. Empty means the channel is not considered for `/v1/video/assets`.
- `asset_base_url`: optional asset API base URL. Falls back to the channel base URL.
- `asset_group_id`: optional upstream asset group. If empty, the adapter may create a group.
- `asset_poll_interval_seconds`: polling interval for async asset review.
- `asset_poll_timeout_seconds`: max wait for asset completion.

## Routing Semantics

- Asset upload selects only channels that are enabled for the current token group, model, and user usable groups.
- If the token uses `auto`, only auto groups available to the user's group are considered.
- If multiple eligible asset channels exist, selection follows channel priority first, then weighted random within the highest priority.
- Video submit with known platform assets must use assets from the same channel.
- The task is locked to that asset channel, so the upstream can see its own asset IDs.
- Unknown `asset://...` values are left unchanged for backward compatibility with existing upstream-native assets.
- Incomplete or failed platform assets are rejected before submitting the video task.

