# KJAPI HappyHorse 视频模型调用说明

本文档说明如何通过 KJAPI 调用 HappyHorse 视频模型。

## 1. 接口地址

### 创建视频任务

```http
POST https://kjapi.botsmart.net/v1/videos
Authorization: Bearer <你的 API Key>
Content-Type: application/json
```

### 查询视频任务

```http
GET https://kjapi.botsmart.net/v1/videos/{task_id}
Authorization: Bearer <你的 API Key>
```

视频生成是异步任务。创建任务后会返回 `task_id`，需要通过查询接口轮询任务结果。

## 2. 支持模型

| 模型 | 说明 |
|---|---|
| `happyhorse-1.0-t2v` | 文生视频 |
| `happyhorse-1.0-i2v` | 图生视频 |
| `happyhorse-1.0-r2v` | 参考图生视频 |
| `happyhorse-1.0-video-edit` | 视频编辑 |

## 3. 文生视频

### 请求示例

```bash
curl -X POST "https://kjapi.botsmart.net/v1/videos" \
  -H "Authorization: Bearer <你的 API Key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "happyhorse-1.0-t2v",
    "input": {
      "prompt": "一匹白色小马在草原上奔跑，阳光明媚，电影感镜头"
    },
    "parameters": {
      "resolution": "720P",
      "duration": 5,
      "ratio": "16:9",
      "watermark": false
    }
  }'
```

## 4. 图生视频

图片必须通过公网可访问 URL 提供。

### 请求示例

```bash
curl -X POST "https://kjapi.botsmart.net/v1/videos" \
  -H "Authorization: Bearer <你的 API Key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "happyhorse-1.0-i2v",
    "input": {
      "prompt": "让图片中的人物自然挥手，背景保持稳定",
      "media": [
        {
          "type": "input_image",
          "url": "https://example.com/input.jpg"
        }
      ]
    },
    "parameters": {
      "resolution": "720P",
      "duration": 5,
      "watermark": false
    }
  }'
```

## 5. 参考图生视频

参考图片必须通过公网可访问 URL 提供。

### 请求示例

```bash
curl -X POST "https://kjapi.botsmart.net/v1/videos" \
  -H "Authorization: Bearer <你的 API Key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "happyhorse-1.0-r2v",
    "input": {
      "prompt": "[Image 1]中的人物向镜头挥手，保持人物特征一致",
      "media": [
        {
          "type": "reference_image",
          "url": "https://example.com/reference-1.jpg"
        },
        {
          "type": "reference_image",
          "url": "https://example.com/reference-2.jpg"
        }
      ]
    },
    "parameters": {
      "resolution": "720P",
      "duration": 3,
      "ratio": "16:9",
      "watermark": false
    }
  }'
```

## 6. 视频编辑

输入视频必须通过公网可访问 URL 提供。

### 请求示例

```bash
curl -X POST "https://kjapi.botsmart.net/v1/videos" \
  -H "Authorization: Bearer <你的 API Key>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "happyhorse-1.0-video-edit",
    "duration": 3,
    "input": {
      "prompt": "将视频调整为电影感暖色调，保持主体动作自然",
      "media": [
        {
          "type": "video",
          "url": "https://example.com/input.mp4"
        }
      ]
    },
    "parameters": {
      "resolution": "720P",
      "watermark": false,
      "audio_setting": "origin"
    }
  }'
```

说明：

- `duration` 放在顶层，用于计费用时。
- `media.type` 使用 `video`。
- `media.url` 填写输入视频 URL。

## 7. 创建任务响应

创建成功后会返回任务 ID：

```json
{
  "id": "task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
  "task_id": "task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
  "model": "happyhorse-1.0-video-edit",
  "status": "queued",
  "created_at": 1779381684
}
```

保存返回的 `id` 或 `task_id`，用于后续查询。

## 8. 查询任务结果

```bash
curl -X GET "https://kjapi.botsmart.net/v1/videos/task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" \
  -H "Authorization: Bearer <你的 API Key>"
```

### 生成中

```json
{
  "id": "task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
  "task_id": "task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
  "model": "happyhorse-1.0-video-edit",
  "status": "in_progress",
  "progress": 30,
  "error": null
}
```

### 已完成

```json
{
  "id": "task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
  "task_id": "task_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
  "model": "happyhorse-1.0-video-edit",
  "status": "completed",
  "progress": 100,
  "metadata": {
    "url": "https://example.com/generated-video.mp4"
  },
  "error": null
}
```

结果视频地址在：

```json
metadata.url
```

## 9. 状态说明

| 状态 | 说明 |
|---|---|
| `queued` | 排队中 |
| `in_progress` | 生成中 |
| `completed` | 已完成 |
| `failed` | 失败 |
| `cancelled` | 已取消 |

建议每 10–20 秒查询一次任务状态。

## 10. 素材 URL 要求

图生视频、参考图生视频、视频编辑都需要传入素材 URL。

要求：

- URL 必须公网可访问。
- URL 应该是图片或视频文件直链。
- 不支持本地文件路径。
- 不建议使用 base64。
- 不要使用需要登录、Cookie 或内网访问的地址。
- 如果 URL 有有效期，请确保有效期足够长。

示例：

```json
{
  "type": "video",
  "url": "https://example.com/input.mp4"
}
```

不支持：

```json
{
  "type": "video",
  "url": "C:/Users/test/input.mp4"
}
```
