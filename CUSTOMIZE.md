# BotAPI 二开记录

## 基准版本

| 项目 | 值 |
|------|-----|
| 上游仓库 | `QuantumNous/new-api` (GitHub) |
| 基准版本 | `v0.12.8` |
| 基准 commit | `3d0ac2d0497854c1c0542db469b3be302436aaac` |
| 基准镜像 | `registry.cn-beijing.aliyuncs.com/bot_audit/calciumion-new-api:v0.12.8` |
| 二开镜像 | `registry.cn-beijing.aliyuncs.com/bot_audit/bot-api-custom:v0.12.8` |

## 二开目的

1. 将 NewAPI 的品牌标识从 "New API" 替换为 "跨境BotAPI"，涉及浏览器标签页标题和页脚。
2. Seedance2 视频任务轮询兼容 KJSK Bridge。
3. Ali task 视频适配器支持阿里云 HappyHorse 原生 `input` / `parameters` 请求格式。

## 变更清单

### 变更 #1：品牌替换（标题 + 页脚）

#### 1. `web/index.html` — HTML 静态标题

```diff
- <title>New API</title>
+ <title>跨境BotAPI</title>
```

作用：页面加载到 JS 执行前的初始标题。

#### 2. `web/src/helpers/utils.jsx` — JS fallback 标题

```diff
- if (!system_name) return 'New API';
+ if (!system_name) return '跨境BotAPI';
```

作用：localStorage 无缓存时的默认值。

#### 3. `common/constants.go` — Go 后端默认 SystemName

```diff
- var SystemName = "New API"
+ var SystemName = "跨境BotAPI"
```

作用：`/api/status` 接口返回的 `system_name` 默认值。数据库 options 表如果无 SystemName 配置，则使用此默认值。

#### 4. `web/src/components/layout/PageLayout.jsx` — API 返回后更新标题

```diff
  statusDispatch({ type: 'set', payload: data });
  setStatusData(data);
+ if (data.system_name) {
+   document.title = data.system_name;
+ }
```

作用：`loadStatus()` 成功后用服务端返回值覆盖 localStorage 旧缓存，消除浏览器（尤其是手机/微信）的标题闪屏。

#### 5. `web/src/components/layout/Footer.jsx` — 移除默认页脚中的上游链接

删除默认页脚中的上游项目链接展示，避免对外页面出现不需要展示的默认页脚文案。

### 变更 #2：Seedance2 视频任务轮询兼容 KJSK Bridge

问题：KJSK Bridge 端点 `GET /v1/videos/{task_id}` 要求 `?model=xxx` 查询参数，缺少时返回 `Missing model field` 错误。Sora 适配器的 `FetchTask` 不带此参数，导致后台轮询无法更新视频任务状态。

#### 6. `relay/channel/task/sora/adaptor.go` — FetchTask 添加 model 查询参数

```diff
  uri := fmt.Sprintf("%s/v1/videos/%s", baseUrl, taskID)
+ if model, ok := body["model"].(string); ok && model != "" {
+     uri = fmt.Sprintf("%s/v1/videos/%s?model=%s", baseUrl, taskID, model)
+ }
```

#### 7. `service/task_polling.go` — 轮询时传入 model 参数

```diff
- resp, err := adaptor.FetchTask(baseURL, key, map[string]any{
-     "task_id": task.GetUpstreamTaskID(),
-     "action":  task.Action,
- }, proxy)
+ fetchBody := map[string]any{
+     "task_id": task.GetUpstreamTaskID(),
+     "action":  task.Action,
+ }
+ if task.Properties.OriginModelName != "" {
+     fetchBody["model"] = task.Properties.OriginModelName
+ }
+ resp, err := adaptor.FetchTask(baseURL, key, fetchBody, proxy)
```

### 变更 #3：Ali HappyHorse 视频模型支持

支持模型：

- `happyhorse-1.0-t2v`
- `happyhorse-1.0-i2v`
- `happyhorse-1.0-r2v`
- `happyhorse-1.0-video-edit`

后台渠道配置：

1. 渠道类型选择 `Ali` / 阿里云任务视频渠道。
2. Base URL 使用 DashScope 默认地址：`https://dashscope.aliyuncs.com`。
3. 密钥填写阿里云 DashScope API Key。
4. 模型列表加入需要开放的 HappyHorse 模型名。

下游通过现有异步视频任务入口调用，保留阿里原生 `input` 和 `parameters` 结构：

```bash
curl -X POST 'https://你的网关域名/v1/videos' \
  -H 'Authorization: Bearer $NEWAPI_KEY' \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "happyhorse-1.0-r2v",
    "input": {
      "prompt": "[Image 1]中的人物挥手",
      "media": [
        {"type": "reference_image", "url": "https://example.com/1.jpg"},
        {"type": "reference_image", "url": "https://example.com/2.jpg"}
      ]
    },
    "parameters": {
      "resolution": "720P",
      "ratio": "16:9",
      "duration": 3,
      "watermark": false
    }
  }'
```

响应返回平台侧视频任务 ID，后续使用现有视频任务查询接口轮询；上游完成后结果会写入 OpenAI 视频响应的 `metadata.url`。

涉及文件：

- `relay/channel/task/ali/constants.go`：注册 HappyHorse 模型列表。
- `relay/channel/task/ali/adaptor.go`：透传 HappyHorse 原生 `input.media`、`parameters.ratio` 等字段。
- `relay/common/relay_info.go`：视频任务请求结构支持顶层 `input` 和 `parameters`。
- `relay/common/relay_utils.go`：校验阶段支持从 `input.prompt` 读取提示词。

## 构建流程

```bash
docker build --build-arg TARGETARCH=amd64 \
  -t registry.cn-beijing.aliyuncs.com/bot_audit/bot-api-custom:v0.12.8 \
  -t registry.cn-beijing.aliyuncs.com/bot_audit/bot-api-custom:latest \
  .
```

## 升级/合并指南

### 场景 A：基于当前版本继续二开

直接在本仓库分支上修改并构建即可。

### 场景 B：合并上游新版本（如 v0.13.x）

1. 从上游 `QuantumNous/new-api` fetch 新版本。
2. 基于新版本分支合并或 cherry-pick 当前二开提交。
3. 手动检查品牌替换和 Seedance2 轮询兼容逻辑是否仍适用。
4. 构建并回归测试。

### 需要关注的冲突点

- 如果上游重构了前端标题设置逻辑，需重新检查标题 fallback 与 `document.title` 更新。
- `common/constants.go` 的 `SystemName` 默认值可能被上游改回。
- `Footer.jsx` 的默认页脚可能被上游重新加入。
- `sora/adaptor.go` 的 FetchTask model 参数拼接逻辑需检查上游是否已内置。
- `task_polling.go` 的 model 传参逻辑需检查上游是否已内置。

## 部署注意

- Master 和 Slave 必须同时更新，否则 ALB 50/50 分流可能导致版本不一致。
- 更新后建议通知用户清除浏览器缓存（Ctrl+Shift+R），消除旧 localStorage 缓存。
- 回滚镜像：`registry.cn-beijing.aliyuncs.com/bot_audit/calciumion-new-api:v0.12.8`
