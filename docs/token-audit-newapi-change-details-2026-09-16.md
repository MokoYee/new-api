# NewAPI Token Audit 当前代码修改明细

- 文档日期：2026-09-16
- 对应仓库：`02-gateway/newapi/botapi-new-api`
- 对应分支：`botapi-v1.0.0-rc36`
- 代码状态：工作区修改，尚未提交、尚未推送
- 文档性质：基于当前工作区实际代码和 Diff 的实现说明，不代表最终上线版本

## 1. 文档目的

本文逐项说明为了接入独立 Token Audit 数据系统，当前在 NewAPI 中新增和修改的代码，包括：

1. 每个文件具体改了什么；
2. 每项改动在请求链路中的位置；
3. 客户端原始请求、NewAPI 最终响应、上游请求和上游响应如何采集；
4. 如何保证 Token Audit 异常不影响 NewAPI 主业务；
5. 环境变量、队列、批量发送、内存限制和超时机制；
6. OpenAI 兼容协议、Claude、Gemini、Vertex 等请求的覆盖口径；
7. 当前测试覆盖和已知边界。

本文所说的 **OpenAI**，除非明确写成“OpenAI 厂商”或“OpenAI 渠道”，均指 **OpenAI 兼容请求协议**。例如，通过 `/v1/chat/completions` 调用千问、Kimi、DeepSeek 等模型，也属于 OpenAI 兼容协议请求。

---

## 2. 当前修改文件总览

### 2.1 已修改文件

| 文件 | 当前 Diff | 作用 |
|---|---:|---|
| `main.go` | 新增 12 行 | 初始化 Token Audit Manager；退出时限时排空队列 |
| `middleware/auth.go` | 新增 15 行 | Token 鉴权成功后绑定用户、Token 和分组身份 |
| `middleware/logger.go` | 新增 9 行 | 在 relay 路由最外层开始和结束客户端调用采集 |
| `middleware/recover.go` | 新增 13 行、删除 1 行 | panic 时正确完成审计事件，并标记部分响应不完整 |
| `relay/channel/api_request.go` | 新增 21 行、删除 1 行 | 在共享 HTTP 上游出口采集上游请求和响应 |
| `relay/channel/api_request_retry_test.go` | 新增 166 行 | 验证共享采集出口和核心协议/渠道覆盖 |

已跟踪文件合计：`236 insertions, 2 deletions`。

### 2.2 新增文件

| 文件 | 当前行数 | 作用 |
|---|---:|---|
| `service/tokenaudit/tokenaudit.go` | 1295 | Token Audit 核心实现 |
| `service/tokenaudit/tokenaudit_test.go` | 1008 | 核心实现的单元与并发测试 |
| `middleware/token_audit_test.go` | 191 | 路由、鉴权和 panic 场景的中间件测试 |

### 2.3 当前生产代码改动面

生产代码改动集中在以下五个既有接入点和一个新增独立包：

1. NewAPI 启动和退出入口；
2. relay 路由边界；
3. Token 鉴权成功点；
4. relay panic 恢复点；
5. 共享 HTTP 上游发送出口；
6. 新增的 `service/tokenaudit` 独立实现。

没有修改 NewAPI 数据库表、Redis 数据结构、渠道配置表、计费逻辑、重试决策逻辑和协议转换 DTO。

---

## 3. 总体运行链路

```text
客户端
  |
  | 原始 HTTP 请求
  v
RouteTag("relay")
  |-- BeginCall：在解析和协议转换之前挂接只读式原文捕获器
  |
  v
TokenAuth
  |-- 鉴权成功后 AttachCallIdentity
  |-- 未鉴权成功的暂存数据最终丢弃
  |
  v
NewAPI 解析、路由、协议转换
  |
  |-- 生成真正发给上游的请求体
  v
relay/channel.doRequest
  |-- StartUpstreamExchange
  |-- 继续执行原有 HTTP Client.Do，仅调用一次
  |-- 捕获上游请求原文和上游响应原文
  v
模型上游
  |
  v
NewAPI 返回最终 HTTP/SSE 响应
  |
  v
Call.Finish
  |-- 生成 token_call 事件
  |-- 事件只尝试进入本机有界内存队列
  |-- 队列满或内存受限时立即丢弃，不阻塞业务
  v
Token Audit 后台 Worker
  |-- JSONL 批量编码
  |-- zstd/gzip/无压缩
  |-- 跨网络 POST 到独立 Token Audit 系统
  |-- 失败、超时或 5xx 均不重试、不影响 NewAPI
  v
独立 Token Audit 接收网关/WAL/持久化系统
```

### 3.1 两类事件

当前实现生成两种扁平事件：

| `event_type` | 含义 | 主要内容 |
|---|---|---|
| `token_call` | 客户端与 NewAPI 之间的一次调用 | 客户端原始请求、NewAPI 最终响应、Token 身份、客户端地址 |
| `upstream_exchange` | NewAPI 与模型上游之间的一次 HTTP 交换 | 转换后的上游请求、上游原始响应、渠道和上游目标 |

两类事件通过同一个 `call_id` 关联。一个 `token_call` 可以对应零个、一个或多个 `upstream_exchange`。

当前实现不依赖业务重试语义：每次真正执行共享 `HTTP Client.Do` 时产生一条上游交换证据，不新增重试，也不重构现有重试链路。

---

## 4. 逐文件修改说明

## 4.1 `main.go`

### 修改一：引入 Token Audit 包

新增：

```go
import "github.com/QuantumNous/new-api/service/tokenaudit"
```

作用是让主进程负责 Token Audit Manager 的创建和退出管理。

### 修改二：启动时初始化 Manager

在 HTTP Server 创建前增加：

```go
auditManager := tokenaudit.NewFromEnv()
tokenaudit.SetDefaultManager(auditManager)
```

具体行为：

1. 读取全部 `TOKEN_AUDIT_*` 环境变量；
2. 环境变量缺失、地址非法或显式关闭时，返回一个禁用状态的 Manager；
3. 配置错误不会返回启动错误；
4. 不会阻止 NewAPI 启动；
5. 有效配置下才创建内存队列、HTTP Client 和后台发送 Worker；
6. 将 Manager 注册为进程内默认实例，供中间件和 relay 层使用。

### 修改三：退出时限时排空队列

在 NewAPI HTTP Server 完成 Shutdown 后增加：

```go
auditCtx, auditCancel := context.WithTimeout(
    context.Background(),
    auditManager.ShutdownTimeout(),
)
if err := auditManager.Close(auditCtx); err != nil {
    common.SysError(fmt.Sprintf("token audit queue drain failed: %v", err))
}
auditCancel()
```

行为：

1. 停止接受新的审计事件；
2. 关闭内存队列；
3. 等待 Worker 尝试发送队列中已有批次；
4. 默认最多等待 5 秒；
5. 到期后取消仍在进行的 Token Audit 网络请求；
6. 排空失败只写系统错误，不改变 NewAPI 主服务的退出路径。

### 对部署的影响

没有新增前置网关、Sidecar 或 NewAPI 进程外依赖。部署拓扑仍然是原来的 NewAPI，只需给承载 relay 流量的实例增加环境变量。

如果生产环境确认只有 slave 承载模型流量，可以只给 slave 发布和配置该版本；任何可能承载 relay 流量的 master 或其他实例，如果不发布该版本，就不会采集经过它的调用。

---

## 4.2 `middleware/logger.go`

### 修改位置

修改已有的：

```go
func RouteTag(tag string) gin.HandlerFunc
```

### 修改前

该中间件只向 Gin Context 写入 `route_tag`，然后继续请求链路。

### 修改后

当 `tag == "relay"` 时：

1. 在进入后续中间件之前执行 `BeginCall(c)`；
2. 给客户端请求 Body 包一层捕获 Reader；
3. 给客户端响应 Writer 包一层捕获 Writer；
4. 调用后续中间件和 Controller；
5. 请求结束后执行 `call.Finish()`。

非 relay 路由仍保持原逻辑，不启动 Token Audit 采集。

### 为什么放在 RouteTag

`RouteTag("relay")` 位于 Token 鉴权、协议解析和请求转换之前，因此能捕获客户端送入 NewAPI 的原始请求，而不是被 NewAPI 修改后的对象。

### 不影响业务的机制

`BeginCall` 失败、功能未配置、队列已满或内存预算不足时返回 `nil`。中间件继续执行，不向客户端返回错误。

---

## 4.3 `middleware/auth.go`

### 修改一：记录进入鉴权前是否已有 Call

新增：

```go
hadAuditCall := tokenaudit.CurrentCall(c) != nil
```

正常情况下，外层 `RouteTag("relay")` 已经创建 pending Call，因此这里为 `true`。

### 修改二：鉴权成功后绑定身份

在 `setupAuthenticatedTokenContext` 完成 NewAPI 原有 Token 上下文初始化后，且当前路由为 relay 时，绑定：

| 字段 | 来源 |
|---|---|
| `user_id` | Gin Context 中的用户 ID |
| `token_id` | `model.Token.Id` |
| `token_name` | `model.Token.Name` |
| `group` | NewAPI 最终使用的用户分组 |

对应代码调用：

```go
tokenaudit.DefaultManager().AttachCallIdentity(c, tokenaudit.CallMetadata{...})
```

### 修改三：缺少外层 Call 时提供兜底结束逻辑

如果鉴权前不存在 Call，但 `AttachCallIdentity` 创建了一个兜底 Call，则在 `TokenAuth` 返回时执行：

```go
defer auditCall.Finish()
```

这样可以兼容少数中间件顺序不同但仍属于 relay 的路径，同时避免正常路径重复结束。

### 鉴权失败时的行为

在 RouteTag 入口已经暂存、但最终没有成功绑定 Token 身份的 Call，在 `Finish` 时不会提交事件，而是释放内存。

因此当前实现只保存成功通过 Token 鉴权的客户调用，不把无效 Token、未授权请求等内容送到高敏证据系统。

---

## 4.4 `middleware/recover.go`

### 修改一：panic 前已经输出部分响应时标记不完整

当发生 panic 且 `c.Writer.Written()` 为真时，调用：

```go
call.MarkResponseIncomplete()
```

这表示客户端响应已经输出了一部分，但响应并非正常完成。事件仍可保存已观察到的字节，不过：

- `response.payload.complete` 为 `false`；
- 不生成可用于去重的完整 Payload ID；
- 下游审计系统可以区分“完整响应”和“部分证据”。

### 修改二：恢复处理结束后主动 Finish

原先直接返回 Gin recovery handler；现在先保存为 `recovery`，再包一层：

```go
return func(c *gin.Context) {
    recovery(c)
    if call := tokenaudit.CurrentCall(c); call != nil {
        call.Finish()
    }
}
```

作用是确保 panic 导致 Gin 中间件栈异常退出时，审计事件仍有机会结束。

`Call.Finish` 内部使用 `sync.Once`，因此这里和 `RouteTag` 的正常 Finish 同时存在也不会重复提交。

### 原有业务行为保持不变

- panic 日志仍按原逻辑写入；
- 客户端仍收到原来的通用错误；
- 已经输出响应或客户端断开时，仍不会追加第二段 JSON；
- Token Audit 的结束动作不改变原有状态码和响应体。

---

## 4.5 `relay/channel/api_request.go`

### 修改一：新增上游审计元数据转换

新增：

```go
func upstreamAuditMetadata(c *gin.Context, info *common.RelayInfo) tokenaudit.UpstreamMetadata
```

写入以下字段：

| 字段 | 来源 |
|---|---|
| `provider` | `GetChannelTypeName(info.ChannelType)` |
| `channel_id` | `info.ChannelId` |
| `channel_type` | `info.ChannelType` |
| `channel_name` | Gin Context 中的 `channel_name` |

### `provider` 的准确含义

这里的 `provider` 是 **NewAPI 渠道类型名称**，不是客户端请求协议。

例如：

| 客户端请求 | 实际渠道 | `upstream.provider` |
|---|---|---|
| OpenAI 兼容协议调用 GPT | OpenAI 渠道 | `OpenAI` |
| OpenAI 兼容协议调用千问 | Ali 渠道 | `Ali` |
| OpenAI 兼容协议调用 Kimi | Moonshot 渠道 | `Moonshot` |
| Claude Messages 请求 | Anthropic 渠道 | `Anthropic` |
| Gemini 请求 | Gemini 渠道 | `Gemini` |
| Gemini/Claude/OpenAI 请求转换到 Vertex | Vertex 渠道 | `VertexAI` |

因此，后续不能用 `provider == "OpenAI"` 来判断“是否为 OpenAI 兼容协议”。协议识别应优先依据客户端 `request.path` 和客户端原始请求体。

### 修改二：替换共享 HTTP Client 调用点

原代码：

```go
resp, err := relayClient.Do(req)
```

修改为启用状态下走采集包装器、禁用状态下保持原始 HTTP 快速路径：

```go
var resp *http.Response
if auditManager := tokenaudit.DefaultManager(); auditManager != nil && auditManager.Enabled() {
    resp, err = tokenaudit.DoRequestWithClient(
        c,
        &relayClient,
        req,
        upstreamAuditMetadata(c, info),
    )
} else {
    resp, err = relayClient.Do(req)
}
```

### 该包装器做了什么

1. 在真正发送前创建 `upstream_exchange`；
2. 给上游请求 Body 包捕获 Reader；
3. 仍然只调用一次原来的 `relayClient.Do(req)`；
4. 收到响应后给响应 Body 包捕获 Reader；
5. NewAPI 后续处理响应时，捕获实际读取的上游响应字节；
6. 请求失败时写入固定错误标记 `upstream request failed`；
7. 不增加任何 Token Audit 网络访问到当前业务协程。

### 没有改变的内容

- 没有增加业务重试；
- 没有修改 NewAPI 已有重试判断；
- 没有修改 HTTP 代理选择；
- 没有修改 HTTP/2、连接池和超时策略；
- 没有修改重定向处理；
- 没有修改 SSE ping；
- 没有修改上游状态码记录；
- 没有改变返回给后续响应处理器的 `*http.Response`。

### 当前覆盖边界

该改动位于普通 relay 的共享 `doRequest` 出口，因此所有走 `DoApiRequest -> doRequest` 的普通 HTTP/SSE 上游请求都能复用，不需要为千问、Kimi 等厂商分别添加采集代码。

以下路径没有增加专用上游采集适配：

- OpenAI Realtime WebSocket 帧；
- `DoWssRequest`；
- 异步视频、图片等专用 Task 请求出口；
- 不经过共享 `doRequest` 的长尾自定义路径。

这些路径可能仍产生客户端侧 `token_call`，但不能据此认为已完整保存其上游双向轨迹。

---

## 4.6 `service/tokenaudit/tokenaudit.go`

这是本次新增的核心包。该包不访问 NewAPI 数据库、Redis 或本地文件。

### 4.6.1 配置模型

新增 `Config`，包括：

- 接收端地址；
- 是否启用；
- 是否允许明文 HTTP；
- 多实例标识；
- 接收端鉴权 Token；
- Worker 数量；
- 队列条数和字节数限制；
- 活跃捕获内存限制；
- 单事件和单 Body 限制；
- 批量发送大小；
- 网络连接、请求和退出超时；
- 压缩方式。

### 4.6.2 环境变量

| 环境变量 | 默认值 | 含义 |
|---|---:|---|
| `TOKEN_AUDIT_ENDPOINT` | 空 | Token Audit 接收接口；为空时功能禁用 |
| `TOKEN_AUDIT_ENABLED` | `false` | 总开关；必须显式配置为 `true` 才启用，非法布尔值按禁用处理 |
| `TOKEN_AUDIT_ALLOW_INSECURE_HTTP` | `false` | 是否允许 `http://`，生产建议保持 false |
| `TOKEN_AUDIT_SOURCE_ID` | 空 | 来源平台标识，例如 `botapi-prod` |
| `TOKEN_AUDIT_INSTANCE_ID` | 空 | NewAPI 实例标识，建议每个 slave 唯一 |
| `TOKEN_AUDIT_AUTH_TOKEN` | 空 | 调用接收端使用的 Bearer Token |
| `TOKEN_AUDIT_WORKERS` | `4` | 后台发送 Worker 数量 |
| `TOKEN_AUDIT_QUEUE_MAX_EVENTS` | `100000` | 内存队列最大事件数 |
| `TOKEN_AUDIT_QUEUE_MAX_BYTES` | `536870912` | 已完成、等待发送的事件最大估算字节数，默认 512 MiB |
| `TOKEN_AUDIT_ACTIVE_MAX_BYTES` | `536870912` | 正在捕获中的 Body 总内存上限，默认 512 MiB |
| `TOKEN_AUDIT_MAX_EVENT_BYTES` | `134217728` | 单条事件最大估算大小，默认 128 MiB |
| `TOKEN_AUDIT_MAX_BODY_BYTES` | `33554432` | 单个请求或响应 Body 最大捕获大小，默认 32 MiB |
| `TOKEN_AUDIT_BATCH_MAX_EVENTS` | `256` | 单批最大事件数 |
| `TOKEN_AUDIT_BATCH_MAX_BYTES` | `8388608` | 单批目标最大估算大小，默认 8 MiB |
| `TOKEN_AUDIT_BATCH_LINGER_MS` | `20` | 等待合批时间，单位毫秒 |
| `TOKEN_AUDIT_REQUEST_TIMEOUT_MS` | `3000` | 单次发送总超时，单位毫秒 |
| `TOKEN_AUDIT_CONNECT_TIMEOUT_MS` | `500` | 跨网络连接/TLS 等关键阶段超时，单位毫秒 |
| `TOKEN_AUDIT_SHUTDOWN_TIMEOUT_SECONDS` | `5` | 退出排空最长等待时间，单位秒 |
| `TOKEN_AUDIT_COMPRESSION` | `zstd` | `zstd`、`gzip` 或 `none` |

所有数值型配置要求大于零，否则回退默认值。未知压缩值回退为 `none`。

### 4.6.3 默认禁用和 fail-open

以下情况 Manager 保持禁用，但 NewAPI 正常启动：

- `TOKEN_AUDIT_ENABLED` 未配置；
- `TOKEN_AUDIT_ENDPOINT` 未配置；
- Endpoint 不是合法 URL；
- URL 含用户名密码；
- 非 HTTPS 且没有显式允许 HTTP；
- `TOKEN_AUDIT_ENABLED=false`；
- `TOKEN_AUDIT_ENABLED` 是非法布尔值。

禁用时不会创建队列、Worker 或 Token Audit HTTP Client，上游请求直接走原有 `relayClient.Do(req)` 快速路径。

### 4.6.4 跨网络 HTTP Client

Token Audit 使用独立 HTTP Client：

- 支持系统代理环境变量；
- 尝试使用 HTTP/2；
- TLS 最低版本为 TLS 1.2；
- 默认连接超时 500 ms；
- 默认总请求超时 3 s；
- 使用连接池和 Keep-Alive；
- 最大每主机空闲连接数与 Worker 数一致。

该 Client 只在后台 Worker 中使用，不在 NewAPI 主请求线程中访问 Token Audit 网络。

### 4.6.5 有界内存队列

事件提交同时受以下限制：

1. 队列事件数量；
2. 队列估算字节数；
3. 活跃捕获内存；
4. 单条事件大小；
5. 单个 Body 捕获大小。

队列满时使用非阻塞 `select`：

```go
select {
case queue <- event:
    return true
default:
    return false
}
```

因此不会等待空闲队列槽位。丢失审计事件是允许行为，不会向业务返回错误。

### 4.6.6 活跃捕获内存控制

在事件尚未完成、Body 仍处于读取状态时，使用独立的 `activeBytes` 全局预算。

行为：

- 创建事件前先预留固定事件开销；
- Body 缓冲区扩容前继续申请预算；
- 预算不足时只保存当前能保存的部分；
- 将 `body_truncated` 标记为 true；
- 完成提交或放弃后释放预留内存；
- 并发释放和扩容使用原子计数保护。

### 4.6.7 批量 JSONL 发送

后台 Worker 按以下条件合批：

- 达到最大事件数；
- 达到目标批量字节数；
- 达到 linger 时间；
- 队列关闭。

请求格式：

```http
POST <TOKEN_AUDIT_ENDPOINT>
Content-Type: application/x-ndjson
Content-Encoding: zstd | gzip
X-Token-Audit-Source-ID: ...
X-Token-Audit-Instance-ID: ...
Authorization: Bearer ...
```

Body 为一行一个 Event 的 JSONL。

### 4.6.8 不重试发送

每一批只发送一次：

- DNS 失败：丢弃该批；
- 连接失败：丢弃该批；
- 请求超时：丢弃该批；
- Token Audit 返回 4xx/5xx：读取并关闭响应后丢弃该批；
- 编码或压缩失败：丢弃该批；
- 不进行重试；
- 不把错误返回给 NewAPI 请求。

这与“允许少量采集数据丢失，Token Audit 不可用时 NewAPI 继续服务”的要求一致。

独立 Token Audit 接收端应在 HTTP 接口快速接收数据并写入自己的持久化 WAL/队列。NewAPI 本身没有 WAL。

### 4.6.9 Event 数据结构

Event 顶层字段：

| 字段 | 含义 |
|---|---|
| `schema_version` | 当前为 `1` |
| `event_type` | `token_call` 或 `upstream_exchange` |
| `event_id` | 当前事件唯一 ID |
| `call_id` | 一次客户端调用的关联 ID |
| `exchange_id` | 单次上游交换 ID，仅上游事件存在 |
| `source_id` | 平台来源标识 |
| `instance_id` | NewAPI 实例标识 |
| `instance_sequence` | 当前进程内事件序号 |
| `call_sequence` | 同一 Call 内逻辑顺序 |
| `exchange_sequence` | 同一 Call 内上游交换顺序 |
| `captured_at_unix_nano` | 完成捕获的纳秒时间戳 |
| `started_at` | 开始时间 |
| `finished_at` | 结束时间 |
| `request` | 请求证据 |
| `response` | 响应证据 |
| `identity` | 用户和 Token 身份 |
| `client` | 客户端网络信息 |
| `upstream` | 上游渠道信息，仅上游事件存在 |
| `error` | 上游发送失败的概括错误 |

Request 字段：

- `method`；
- `path`；
- `query`；
- `headers`；
- `body`；
- `body_encoding`；
- `body_truncated`；
- `payload`。

Response 字段：

- `status`；
- `headers`；
- `body`；
- `body_encoding`；
- `body_truncated`；
- `payload`。

Go 的 `[]byte` 写入 JSON 时会编码成 Base64，因此 JSONL 中的 `body` 是 Base64 字符串；`body_encoding` 当前标记为 `base64`。接收端恢复原文时需要先 Base64 解码。

### 4.6.10 Payload 完整性和去重标识

每个请求/响应 Body 附带：

| 字段 | 含义 |
|---|---|
| `observed_size` | 实际观察到的字节数 |
| `captured_size` | 实际保存在事件中的字节数 |
| `complete` | 是否完整读到结束且没有截断/写入错误 |
| `hash_algorithm` | 完整时为 `sha256` |
| `hash` | 完整 Body 的 SHA-256 |
| `id` | 完整时为 `sha256:<digest>` |

只有完整 Body 才产生稳定 Payload ID。不完整或被截断的数据没有完整内容 ID，避免错误去重。

当前 NewAPI 仍会在事件中携带 Body。真正的“客户端原文与上游原文共用 Payload、避免持久化重复”应由 Token Audit 数据系统根据 `payload.id` 做内容寻址或去重存储。

### 4.6.11 请求和响应 Body 捕获

捕获器不预先把整个 Body 再读一遍，而是包装原有 Reader/Writer：

- 业务读取请求时，同时复制到审计缓冲区；
- 业务读取上游响应时，同时复制到审计缓冲区；
- NewAPI 写客户端响应时，只记录底层 Writer 实际接受的字节；
- 业务仍使用原来的 Body 对象语义；
- 不为采集额外发起模型请求。

客户端请求捕获位于协议转换之前，因此保存的是进入 NewAPI 的原始协议 Body；上游请求捕获位于转换之后，因此保存的是 NewAPI 真正发给模型供应商的 Body。

### 4.6.12 Header 和 Query 处理

Prompt、代码、tool result、thinking 等 Body 内容不做解析、脱敏、分类或判断，按捕获到的原始字节保存。

为了避免把可直接使用的认证凭据复制到证据系统，当前代码排除了部分凭据字段：

- 请求 Header：`Authorization`、Cookie、各类 API Key、Access Token、Proxy Authorization、AWS/GCP 签名等；
- 响应 Header：`Set-Cookie`、认证挑战等；
- Query：`key`、`api_key`、`token`、`secret`、AWS/GCP 签名和安全 Token 等。

其余 Header 和 Query 保持原值、原顺序和原始转义形式。

这意味着当前实现的“原文”口径是：**业务内容原文完整保留，但明确排除可直接用于认证的凭据元数据**。

### 4.6.13 Session 关联策略

当前代码不猜测 `session_id`，也没有提取标准化 Session 字段。

可供后续清洗使用的证据包括：

- 原始请求路径；
- 未被排除的原始 Query；
- 未被排除的 Header；
- 客户端请求 Body；
- `call_id`；
- Token、用户和实例标识；
- 时间与顺序字段。

如果客户端提供 `session_id`、`conversation_id` 或厂商特有字段，只要不属于凭据排除列表，就按原位置保存。后续 Token Audit 系统可以通过配置规则进行会话归并。

### 4.6.14 顺序恢复

因为默认存在 4 个发送 Worker，不同批次可能乱序到达。为此事件保存：

- `instance_sequence`；
- `call_sequence`；
- `exchange_sequence`；
- 纳秒级完成时间；
- `call_id` 和 `exchange_id`。

下游不能单纯依赖 JSONL 到达顺序，应使用这些字段恢复逻辑顺序。

### 4.6.15 不写入 NewAPI 存储

Token Audit 原文不会写入：

- NewAPI 主数据库；
- NewAPI 日志数据库；
- Redis；
- NewAPI 本地文件；
- NewAPI 业务日志。

NewAPI 中只存在短生命周期的内存捕获缓冲区和待发送队列。永久保存、WAL、对象存储和导出 JSONL 由独立 Token Audit 系统负责。

---

## 4.7 `middleware/token_audit_test.go`

新增中间件集成测试，覆盖：

### `TestRelayRouteTagCapturesOriginalRequestAndFinalResponse`

验证：

- RouteTag 在请求被转换前捕获客户端原始 Body；
- 后续中间件替换请求 Body 不影响已经保存的客户端原文；
- 捕获最终响应状态码、Header 和 Body；
- 保存用户和 Token 身份；
- 保留 `conversation_id` Query。

### `TestRelayRouteTagCapturesRecoveredPanicResponse`

验证：

- handler panic 后仍产生审计事件；
- 捕获 NewAPI 返回的 500 响应；
- 捕获标准 panic 错误响应；
- 完整写出的 panic JSON 标记为完整。

### `TestRelayRouteTagMarksPartialPanicResponseIncomplete`

验证：

- 已写入部分响应后发生 panic；
- 已发送字节仍保留；
- Payload 标记为不完整；
- 不生成完整 Payload ID。

### `TestRelayRouteTagDropsUnauthenticatedPendingCapture`

验证没有成功绑定 Token 身份时，pending Call 不提交到 Token Audit。

### `TestNonRelayRouteTagDoesNotStartAuditCapture`

验证非 relay 路由不启动高敏原文采集。

---

## 4.8 `relay/channel/api_request_retry_test.go`

### 新增共享 HTTP 采集测试

`TestDoRequestSubmitsSharedHTTPAuditExchange` 现在覆盖：

| 测试案例 | 客户端模型 | 渠道类型 | 期望 Provider |
|---|---|---|---|
| `gpt-via-openai` | `gpt-4o` | OpenAI | `OpenAI` |
| `qwen-via-openai` | `qwen-plus` | OpenAI 兼容渠道 | `OpenAI` |
| `kimi-via-openai` | `kimi-k2.5` | OpenAI 兼容渠道 | `OpenAI` |
| `qwen-via-ali` | `qwen-plus` | Ali | `Ali` |
| `kimi-via-moonshot` | `kimi-k2.5` | Moonshot | `Moonshot` |

每个案例验证：

- 客户端请求与上游转换后请求可以是不同内容；
- 两者都被保存；
- 上游响应被保存；
- `token_call` 和 `upstream_exchange` 使用同一 `call_id`；
- Token ID 被保存；
- Query 中的 `session_id` 被保存；
- 渠道 ID、名称和 Provider 被保存。

### 新增核心 Provider 元数据测试

`TestUpstreamAuditMetadataCoreProviders` 覆盖：

- OpenAI；
- Ali/千问；
- Moonshot/Kimi；
- Anthropic/Claude；
- Gemini；
- VertexAI。

该测试只验证元数据映射，不意味着为每个渠道新增了专用采集适配。实际采集依赖其是否经过共享 HTTP 出口。

---

## 4.9 `service/tokenaudit/tokenaudit_test.go`

核心包测试覆盖以下类别。

### 配置和启停

- 非法 Endpoint 自动禁用；
- 未显式配置 `TOKEN_AUDIT_ENABLED=true` 时保持禁用；
- 显式配置 `TOKEN_AUDIT_ENABLED=true` 且 Endpoint 有效时可以启用；
- 非法 `TOKEN_AUDIT_ENABLED` 自动禁用；
- 默认压缩为 zstd；
- HTTP Endpoint 必须显式允许；
- 环境变量正确加载网络和内存控制参数。

### fail-open 和丢弃

- 队列达到条数限制时立即丢弃；
- 队列达到字节限制时立即丢弃；
- 接收端卡住不会阻塞 Submit；
- 请求按超时结束；
- 接收端 503 不重试；
- Close 后提交立即丢弃。

### 批量和压缩

- 多事件合成一个 JSONL 请求；
- gzip 正确发送和解码；
- zstd 正确发送和解码。

### 原文和关联

- 捕获客户端请求和响应 Body；
- 捕获上游请求和响应 Body；
- 保持 `call_id`；
- 捕获 Session/Conversation 原始字段；
- 捕获渠道元数据；
- 不采集没有客户端 Call 关联的上游交换。

### 完整性和去重

- 截断标记；
- 实际观察大小与保存大小；
- 完整相同 Body 产生相同 SHA-256 Payload ID；
- 截断或没有读取到 EOF 时不产生完整 Payload ID；
- Response Writer 只记录真正写成功的字节。

### 凭据边界

- Query 中的 API Key、Token、签名被排除；
- Header 中的 Authorization、Cookie 等被排除；
- Conversation 等业务字段保持不变；
- Query 原顺序和转义形式保持不变。

### 并发和生命周期

- 并发 Close 安全且幂等；
- 活跃内存按 Slice Capacity 计量；
- 释放和扩容竞态下不会泄漏全局预算；
- Shutdown 超时会取消正在进行的接收端请求；
- 包装后的 Response Writer 仍支持向下查找底层 Controller。

### 上游发送包装器

- 只调用一次原业务 HTTP Doer；
- 不依赖不可靠的 `Content-Length`；
- 不改变业务请求和响应 Body；
- 失败时不重试；
- 失败事件带固定错误标记。

---

## 5. 协议覆盖的准确口径

## 5.1 OpenAI 兼容协议

第一阶段所说的 OpenAI 包括但不限于：

- OpenAI GPT；
- 通过 OpenAI SDK/接口访问的千问；
- 通过 OpenAI SDK/接口访问的 Kimi；
- 通过兼容接口访问的 DeepSeek、GLM、MiniMax 等。

判断客户端协议时，不能只看上游渠道类型或模型厂商。推荐依据：

1. 客户端请求路径，例如 `/v1/chat/completions`、`/v1/responses`；
2. 客户端请求体结构；
3. 必要时结合 Header；
4. 上游 Provider 只作为路由结果维度。

## 5.2 Claude

普通 Claude Messages HTTP/SSE 请求经过 relay RouteTag，并在使用共享 HTTP 请求出口时采集客户端和上游双向原文。

## 5.3 Gemini 和 Vertex

普通 Gemini HTTP/SSE 请求，以及转换到 Vertex 的普通 LLM HTTP 请求，在经过共享 HTTP 出口时采集。

“用户触发 Gemini/Vertex 实时任务”不在当前保证范围内。当前没有为了实时 WebSocket、异步任务轮询或厂商特殊任务协议增加专用 Token Audit 改造。

## 5.4 当前代码实际范围与目标范围的区别

客户端 `token_call` 的启动条件是路由被标记为 `relay`，因此范围比“只识别三个协议”更通用。这是使用共享边界、减少渠道专用改造的结果。

但是，上游 `upstream_exchange` 只保证覆盖共享普通 HTTP 出口。不能因为存在客户端事件，就推断某个 WebSocket 或异步任务的完整上游轨迹也已保存。

---

## 6. 后续清洗和会话组织

建议 Token Audit 数据系统按以下顺序处理：

### 第一步：还原 Event

1. 按 Content-Encoding 解压批次；
2. 按 JSONL 拆分；
3. Base64 解码 Request/Response Body；
4. 保存 Event 元数据和 Payload。

### 第二步：单次调用关联

使用 `call_id` 将：

- 一个客户端 `token_call`；
- 零到多个 `upstream_exchange`

组织在一起。

### 第三步：协议和模型过滤

- 使用客户端 path 判断协议入口；
- 使用客户端原始 Body 的 `model`、messages/content/tools 等特征过滤；
- 不以 `upstream.provider` 代替客户端协议；
- 必要时比较客户端原文和上游转换后原文。

### 第四步：跨请求会话归并

优先使用明确提供的字段，例如：

- `session_id`；
- `conversation_id`；
- Claude、Gemini 或客户端工具的等价字段；
- Header 中的会话标识；
- Body 内的会话标识。

未提供时不猜。后续可以配置规则或内置常用规则，并记录规则来源、命中位置和置信度；这些属于 Token Audit 数据系统的清洗层，不在当前 NewAPI 改动中实现。

---

## 7. 与核心诉求的对应关系

| 核心诉求 | 当前实现 |
|---|---|
| Token Audit 和 NewAPI 可能跨网络 | 独立 HTTPS Endpoint、连接超时、请求超时、HTTP/2 和连接池 |
| 尽量少改 NewAPI | 复用 RouteTag、TokenAuth 和共享 HTTP 出口；新增独立 package |
| 尽量少影响性能 | 主请求只做内存复制和非阻塞入队；审计网络在后台 Worker |
| 允许一定数据丢失 | 队列满、内存不足、超时、接收端错误均允许丢弃 |
| 审计不可用不影响业务 | 配置错误自动禁用；发送失败不回传业务 |
| 多个 NewAPI 实例 | `source_id`、`instance_id`、实例内序号 |
| 保存完整用户交互原文 | 保存客户端请求和 NewAPI 最终响应 Body |
| 保存工具和 thinking 原文 | 不解析、不脱敏 Body；由原始协议 Payload 承载 |
| 保存上游转换后原文 | 共享 HTTP 出口保存上游请求和响应 |
| 不写 NewAPI 数据库 | 只使用内存；不写 DB、Redis、文件 |
| 不猜 Session | 原位置保存，关联规则留给下游 |
| 不暴露采集健康状态 | 没有新增给 NewAPI 用户或管理端的健康接口 |
| 不关心业务重试链路 | 不改重试逻辑；每次实际 HTTP 交换自然形成证据 |

---

## 8. 需要重点评审的边界和风险

## 8.1 默认 32 MiB Body 上限不等于完整支持 1M Context

当前默认：

```text
TOKEN_AUDIT_MAX_BODY_BYTES=33554432
```

即每个 Request 或 Response 最多捕获 32 MiB。

如果 1M Context 的序列化请求超过 32 MiB，会产生：

- `body_truncated=true`；
- `payload.complete=false`；
- 不生成完整 Payload ID。

因此，如果上线目标要求尽可能完整保存 1M Context，需要结合实际 JSON、图片/Base64、多模态输入大小，重新设定：

- `TOKEN_AUDIT_MAX_BODY_BYTES`；
- `TOKEN_AUDIT_MAX_EVENT_BYTES`；
- `TOKEN_AUDIT_ACTIVE_MAX_BYTES`；
- `TOKEN_AUDIT_QUEUE_MAX_BYTES`。

不能只提高单 Body 限制而不扩大活跃内存和单事件上限。

## 8.2 当前是内存队列，不是 NewAPI 本地 WAL

NewAPI 崩溃、进程被强杀、机器断电时，尚未发送的内存事件会丢失。这是当前“允许少量丢失、尽量不影响业务”的明确取舍。

持久化可靠性应由独立 Token Audit 接收网关在收到请求后提供。

## 8.3 Token Audit 返回错误也不重试

当前代码不检查 2xx 才认为成功，也不重试 4xx/5xx。这会进一步降低对 NewAPI 的影响，但要求接收端稳定、快速，并有自己的限流和持久化机制。

## 8.4 没有显式协议和模型字段

当前 Event 不直接写入：

- `client_protocol`；
- `relay_format`；
- 标准化 `model`；
- 标准化 `session_id`。

这是为了不在 NewAPI 中增加解析和判断逻辑。下游需要从 path、Body 和元数据解析。

优点是 NewAPI 改动少、保留原始证据；代价是 Token Audit 清洗系统必须承担协议识别。

## 8.5 凭据字段不是“完整原样”保存

业务内容 Body 保留原文，但认证 Header 和 Query 参数被排除。若审计需求未来明确要求保存这些可用凭据，需要单独安全评审，不应仅因为“保存原文”而默认开启。

## 8.6 OpenAI Realtime 和专用异步任务不是完整覆盖

当前没有为了这些长尾类型扩大改造：

- WebSocket 消息帧没有完整保存；
- 异步任务的多次轮询/回调没有统一建模；
- 专用任务出口没有统一进入 `upstream_exchange`。

这符合当前收敛范围，但需要在验收标准中明确排除，避免把普通 HTTP/SSE 的通过结果误解为所有渠道类型均完整覆盖。

## 8.7 进程内顺序和全局顺序不同

`instance_sequence` 只在单个 NewAPI 进程内有序。多个实例之间没有单一全局序号，下游应结合：

- `source_id`；
- `instance_id`；
- 时间戳；
- `call_id`；
- 各级 sequence。

---

## 9. 当前验证结果

截至本文生成时，已执行：

```text
go test ./service/tokenaudit ./middleware ./relay/channel \
        ./relay/channel/ali ./relay/channel/moonshot ./relay -count=1
```

上述相关包测试通过。

还执行了：

```text
go build ./...
git diff --check
```

均通过。

相关改动包的 `go vet` 通过；将既有 `relay` 包一并纳入 `go vet` 时，会报告干净 HEAD 已存在的 `relay/legacy_task_adaptor.go:78` Gin Context 锁复制问题。该问题不在本次 Token Audit Diff 中。

当前没有提交或推送代码，也没有进行真实 Token Audit 接收系统、真实千问/Kimi/Claude/Gemini 上游的端到端联调。因此现阶段结论是本地实现和模拟 HTTP 链路已验证，不等同于生产验收完成。

---

## 10. 上线前建议的验收清单

### NewAPI 行为

- [ ] 未配置 `TOKEN_AUDIT_ENABLED` 时，即使 Endpoint 存在也不启用采集；
- [ ] `TOKEN_AUDIT_ENABLED=false` 时，上游请求保持原有 HTTP 快速路径；
- [ ] 未配置 `TOKEN_AUDIT_ENDPOINT` 时 NewAPI 正常启动和调用；
- [ ] Endpoint DNS 不存在时 NewAPI 正常调用；
- [ ] Endpoint 拒绝连接时 NewAPI 正常调用；
- [ ] Endpoint 卡住时 NewAPI 正常调用且后台请求按时超时；
- [ ] Endpoint 返回 500 时 NewAPI 正常调用；
- [ ] 内存队列打满时 NewAPI 正常调用；
- [ ] Token Audit 不增加业务请求次数或重试次数；
- [ ] slave 实例 ID 唯一且能在事件中区分。

### 原文完整性

- [ ] OpenAI 兼容 GPT 请求；
- [ ] OpenAI 兼容千问请求；
- [ ] OpenAI 兼容 Kimi 请求；
- [ ] Claude Messages 普通 HTTP；
- [ ] Claude Messages SSE；
- [ ] Gemini 普通 HTTP；
- [ ] Gemini SSE；
- [ ] Vertex 普通 LLM HTTP/SSE；
- [ ] tools/tool_result；
- [ ] thinking/reasoning；
- [ ] 长上下文和超过 32 MiB 的截断行为；
- [ ] 客户端原文和上游转换后原文可以通过 `call_id` 对齐。

### 数据系统

- [ ] 接收接口快速写入持久化 WAL/队列后返回；
- [ ] 正确处理 `application/x-ndjson`；
- [ ] 正确处理 zstd 和 gzip；
- [ ] 正确解码 Base64 Body；
- [ ] 按 `payload.id` 去重；
- [ ] 不完整 Payload 不错误去重；
- [ ] 多 NewAPI 实例乱序到达时可以恢复调用顺序；
- [ ] 可以导出审计 JSONL 和机器学习数据集；
- [ ] 永久保存策略和对象存储生命周期已明确。

---

## 11. 当前结论

当前实现采用“NewAPI 最小埋点 + 独立 Token Audit 后台发送”的方式：

- 部署架构不需要增加前置网关；
- NewAPI 数据库不保存原文；
- 请求线程不访问 Token Audit 网络；
- Token Audit 故障不会阻断模型调用；
- 普通 HTTP/SSE 的客户端和上游双向原文可通过 `call_id` 关联；
- OpenAI 兼容协议按协议理解，不按 GPT 或 OpenAI 厂商理解；
- 千问和 Kimi 无论通过通用 OpenAI 兼容渠道还是各自厂商渠道，都可复用共享采集逻辑；
- Realtime WebSocket 和专用异步任务没有为了“可能用到”而继续扩大改造。

当前最需要在上线前确认的是：32 MiB 默认 Body 上限是否满足真实大上下文业务，以及独立 Token Audit 接收端的 WAL、对象存储、去重和永久保存实现。
