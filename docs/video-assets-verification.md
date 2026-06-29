# Video Asset Verification Guide

本文档用于验证 ChinaRouter 统一视频素材上传与视频生成链路。验证目标是确认客户端只使用平台级 `asset://asset-...`，平台内部能把素材和视频任务锁到同一个上游渠道。

## 1. 前置配置

发布后先确认目标渠道已启用素材能力。对有素材接口的上游渠道，在渠道 `setting` JSON 中配置：

```json
{
  "asset_adapter": "xingyun_tc",
  "asset_base_url": "https://new-api.xingyunaigc.com",
  "asset_group_id": "",
  "asset_poll_interval_seconds": 5,
  "asset_poll_timeout_seconds": 120
}
```

渠道本身需要满足：

- `type`: `GenericVideo`
- `base_url`: 上游视频生成 API base URL，例如 `https://new-api.xingyunaigc.com`
- `key`: 上游 Bearer API key
- `models`: 包含要验证的模型，例如 `dreamina-seedance-2-0-260128`
- `group`: 放到要验证的用户组；如果 token 使用 `auto`，确保用户组对应的 auto group 能覆盖该渠道
- `status`: enabled

调用方使用的是 ChinaRouter token，不是上游 key。

## 2. 本地变量

Windows PowerShell 建议使用 `curl.exe`，避免 `curl` 被解析成 `Invoke-WebRequest` 别名。

```powershell
$env:CR_BASE_URL = "https://<chinarouter-domain>"
$env:CR_API_KEY = "sk-<chinarouter-token>"
$env:CR_MODEL = "dreamina-seedance-2-0-260128"
$env:CR_IMAGE_URL = "https://img95.699pic.com/photo/60031/6821.jpg_wh300.jpg"
```

`CR_BASE_URL` 不要带末尾 `/v1`。

## 3. 上传素材

```powershell
curl.exe --location --request POST "$env:CR_BASE_URL/v1/video/assets" `
  --header "Authorization: Bearer $env:CR_API_KEY" `
  --header "Content-Type: application/json" `
  --data-raw "{
    `"model`": `"$env:CR_MODEL`",
    `"asset_type`": `"Image`",
    `"url`": `"$env:CR_IMAGE_URL`",
    `"name`": `"seedance-verification-image`"
  }"
```

期望响应：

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

记录响应里的 `url` 字段，后续视频生成只使用这个平台级素材 URL。

## 4. 查询素材

将上一步返回的 `id` 填到 `CR_ASSET_ID`：

```powershell
$env:CR_ASSET_ID = "asset-20260629160322-abcde"

curl.exe --location --request GET "$env:CR_BASE_URL/v1/video/assets/$env:CR_ASSET_ID" `
  --header "Authorization: Bearer $env:CR_API_KEY"
```

期望 `status` 为 `completed`。如果返回 `failed` 或查询不到，不能继续用这个素材生成视频。

## 5. 生成视频

将上一步素材 URL 填到 `CR_ASSET_URL`：

```powershell
$env:CR_ASSET_URL = "asset://asset-20260629160322-abcde"

curl.exe --location --request POST "$env:CR_BASE_URL/v1/video/generations" `
  --header "Authorization: Bearer $env:CR_API_KEY" `
  --header "Content-Type: application/json" `
  --data-raw "{
    `"model`": `"$env:CR_MODEL`",
    `"content`": [
      {
        `"type`": `"text`",
        `"text`": `"一把剑机甲化，分解成机械铠甲并穿在人身上，金属结构清晰，动作流畅，电影感镜头`"
      },
      {
        `"type`": `"image_url`",
        `"image_url`": {
          `"url`": `"$env:CR_ASSET_URL`"
        }
      }
    ],
    `"generate_audio`": true,
    `"ratio`": `"9:16`",
    `"resolution`": `"480p`",
    `"duration`": 5,
    `"watermark`": false
  }"
```

期望响应里有平台任务 ID：

```json
{
  "id": "task_...",
  "task_id": "task_...",
  "object": "video",
  "model": "dreamina-seedance-2-0-260128",
  "status": "queued",
  "progress": 0,
  "created_at": 1782739500
}
```

记录 `id` 或 `task_id`，两者正常情况下相同。

## 6. 查询视频任务

```powershell
$env:CR_TASK_ID = "task_..."

curl.exe --location --request GET "$env:CR_BASE_URL/v1/video/generations/$env:CR_TASK_ID" `
  --header "Authorization: Bearer $env:CR_API_KEY"
```

轮询直到：

- `status` 为 `completed`：验证通过，可以下载视频
- `status` 为 `failed`：验证失败，记录 `error` 或 `metadata`
- `status` 为 `queued` / `in_progress`：继续等待

完成时响应通常包含：

```json
{
  "id": "task_...",
  "task_id": "task_...",
  "object": "video",
  "status": "completed",
  "progress": 100,
  "metadata": {
    "url": "https://..."
  }
}
```

## 7. 下载视频

优先使用平台代理下载，避免客户端直接依赖上游视频 URL：

```powershell
curl.exe --location --request GET "$env:CR_BASE_URL/v1/videos/$env:CR_TASK_ID/content" `
  --header "Authorization: Bearer $env:CR_API_KEY" `
  --output ".\seedance-verification.mp4"
```

下载后确认文件大小大于 0，并能正常播放。

## 8. 成功判据

一次完整验证通过需要同时满足：

- `POST /v1/video/assets` 返回 HTTP 200
- 素材响应 `url` 是 `asset://asset-...`
- 素材 `status` 是 `completed`
- `POST /v1/video/generations` 返回平台任务 ID
- `GET /v1/video/generations/:task_id` 最终返回 `completed`
- `GET /v1/videos/:task_id/content` 能下载到非空视频文件
- 后台日志或任务记录中，视频任务使用的渠道与素材创建渠道一致

## 9. 常见失败

`token is not allowed to use model ...`

token 开启了模型限制，但没有允许该 `dreamina-seedance-*` 模型。

`no available asset upload channel for model ... in group ...`

当前 token/user group 没有可用的素材上传渠道。检查渠道 group、模型、状态、`asset_adapter`。

`asset processing timeout`

上游素材审核超过 `asset_poll_timeout_seconds`。可以重试，或调大该渠道的超时时间。

`asset is not completed`

视频生成时使用了未完成或失败的素材。先查询素材状态，确认 `completed`。

`video assets must use the same channel`

同一个视频请求里混用了不同渠道生成的平台素材。需要重新上传到同一个渠道，或只使用同一个素材。

## 10. 记录模板

```text
验证时间：
环境：
CR_BASE_URL：
token group：
model：
asset channel：
video channel：
asset id：
asset status：
task id：
final task status：
download file：
结论：
异常与原始响应：
```
