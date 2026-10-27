export const meta = {
  apiVersion: 1,
  key: "aihub",
  name: "AIHub",
  description: { en: "MiniMax-H3 multimodal video generation via AIHub", zh: "通过 AIHub 生成 MiniMax-H3 多模态视频" },
  version: "1.0.1",
  website: "https://aihubrouter.com",
  baseUrl: "https://aihubrouter.com",
  models: ["MiniMax-H3"],
  fetchMode: "per_task",
  usageSchema: {
    seconds: { type: "number", unit: "second", description: { en: "Video generation unit price", zh: "视频生成单价" } },
    resolution: { enum: ["768P", "2K"], description: { en: "Output video resolution", zh: "输出视频分辨率" } },
    input_images: { type: "number", unit: "count", description: { en: "Input image unit price", zh: "输入图片单价" } },
    input_video_seconds: { type: "number", unit: "second", description: { en: "Input video unit price", zh: "输入视频单价" } },
  },
  usageExamples: [
    { label: "768P 5s", facts: { seconds: 5, resolution: "768P", input_images: 0, input_video_seconds: 0 } },
    { label: "2K 15s", facts: { seconds: 15, resolution: "2K", input_images: 0, input_video_seconds: 0 } },
  ],
  protocols: [
    { name: "openai_responses", supports: ["stream", "sync", "background"] },
    "openai_video",
    { name: "minimax_video", models: ["MiniMax-H3"], artifacts: true },
  ],
};

const AIHUB_CHANNELS = ["h3-global", "h3-cn", "h3-vod"];
const H3_MIN_DURATION = 4;
const H3_MAX_DURATION = 15;
const H3_RATIOS = ["21:9", "16:9", "4:3", "1:1", "3:4", "9:16", "adaptive"];

function configuredChannel(ctx) {
  const setting = ctx && ctx.channelSetting;
  const value = setting && typeof setting === "object" && !Array.isArray(setting) ? setting.aihub_channel : undefined;
  return typeof value === "string" && value.trim() ? value.trim() : "h3-global";
}

function applyConfiguredChannel(request, ctx) {
  const channel = configuredChannel(ctx);
  const next = Object.assign({}, request || {}, { channel: channel });
  if (request && request.metadata && typeof request.metadata === "object" && !Array.isArray(request.metadata)) {
    next.metadata = Object.assign({}, request.metadata, { channel: channel });
  }
  return next;
}

function validateContent(content) {
  if (!Array.isArray(content) || !content.length) throw new Error("content must be a non-empty array");
  let textCount = 0;
  let mediaCount = 0;
  let firstFrames = 0;
  let lastFrames = 0;
  let referenceImages = 0;
  let referenceVideos = 0;
  let referenceAudios = 0;
  let hasReferenceVisual = false;
  for (const item of content) {
    if (!item || typeof item !== "object" || Array.isArray(item) || typeof item.type !== "string" || !item.type)
      throw new Error("content items must be typed objects");
    if (item.type === "text") {
      if (typeof item.text !== "string" || !item.text.trim()) throw new Error("content must contain one non-empty text item");
      if (Array.from(item.text).length > 7000) throw new Error("text must not exceed 7000 characters");
      textCount += 1;
      continue;
    }
    if (!["image_url", "video_url", "audio_url"].includes(item.type)) throw new Error("content item type is unsupported");
    const media = item[item.type];
    const mediaURL = media && typeof media === "object" && !Array.isArray(media) ? media.url : undefined;
    const fileReference = mediaURL && typeof mediaURL === "object" && !Array.isArray(mediaURL) && typeof mediaURL.__fileRef === "string" && mediaURL.__fileRef.trim();
    if (!media || typeof media !== "object" || Array.isArray(media) ||
      (typeof mediaURL === "string" ? !mediaURL.trim() : !fileReference))
      throw new Error(item.type + " must contain a url");
    const role = item.role === undefined ? "first_frame" : item.role;
    if (typeof role !== "string") throw new Error("media role must be a string");
    if (item.type === "image_url") {
      if (role === "first_frame") firstFrames += 1;
      else if (role === "last_frame") lastFrames += 1;
      else if (role === "reference_image") {
        referenceImages += 1;
        hasReferenceVisual = true;
      } else throw new Error("image role is unsupported");
      mediaCount += 1;
    } else if (item.type === "video_url") {
      if (role !== "reference_video") throw new Error("video role must be reference_video");
      referenceVideos += 1;
      hasReferenceVisual = true;
      mediaCount += 1;
    } else {
      if (role !== "reference_audio") throw new Error("audio role must be reference_audio");
      referenceAudios += 1;
      mediaCount += 1;
    }
  }
  if (textCount !== 1) throw new Error("content must contain exactly one non-empty text item");
  if (firstFrames > 1 || lastFrames > 1) throw new Error("content accepts at most one first_frame and one last_frame");
  if (referenceImages > 9 || referenceVideos > 3 || referenceAudios > 3) throw new Error("content media count exceeds the model limit");
  if (mediaCount > 12) throw new Error("content accepts at most 12 media items");
  if ((firstFrames || lastFrames) && hasReferenceVisual) throw new Error("frame images cannot be mixed with reference media");
  if (referenceAudios && !hasReferenceVisual) throw new Error("reference audio requires a reference image or video");
  return { hasMedia: mediaCount > 0 };
}

// 原生 content 保留全部素材、角色及扩展字段；统一入口的便捷字段只在缺少 content 时转换。
function generationContent(req, metadata) {
  const explicit = req.content === undefined ? metadata.content : req.content;
  if (explicit !== undefined) return explicit;
  const content = req.prompt ? [{ type: "text", text: req.prompt }] : [];
  const images = req.images === undefined ? [] : req.images;
  if (!Array.isArray(images)) throw new Error("images must be an array");
  const media = [
    ["image_url", "first_frame", metadata.first_frame_image || req.input_reference || req.image || images[0]],
    ["image_url", "last_frame", metadata.last_frame_image || images[1]],
    ["image_url", "reference_image", metadata.reference_images],
    ["video_url", "reference_video", metadata.reference_video || metadata.reference_videos],
    ["audio_url", "reference_audio", metadata.reference_audio || metadata.reference_audios],
  ];
  if (images.length > 2) throw new Error("use content or metadata.reference_images for reference images");
  for (const [type, role, raw] of media) {
    if (raw === undefined || raw === null) continue;
    for (const value of Array.isArray(raw) ? raw : [raw]) content.push({ type: type, role: role, [type]: { url: value } });
  }
  return content;
}

// 所有入口共用有界的计费参数校验，素材组合与可选参数由上游按当前能力校验。
function generationBody(req, model) {
  if (model !== "MiniMax-H3") throw new Error("model must be MiniMax-H3");
  const metadata = req.metadata || {};
  if (typeof metadata !== "object" || Array.isArray(metadata)) throw new Error("metadata must be an object");
  const duration = req.duration === undefined ? (metadata.duration === undefined ? 5 : metadata.duration) : req.duration;
  if (typeof duration !== "number" || !Number.isInteger(duration) || duration < H3_MIN_DURATION || duration > H3_MAX_DURATION)
    throw new Error("duration must be an integer between 4 and 15 seconds");
  const resolution = req.resolution === undefined ? (metadata.resolution === undefined ? "768P" : metadata.resolution) : req.resolution;
  if (!["768P", "2K"].includes(resolution)) throw new Error("resolution must be 768P or 2K");
  const content = generationContent(req, metadata);
  const contentInfo = validateContent(content);
  const body = Object.assign({}, metadata, { model: model, content: content, duration: duration, resolution: resolution });
  if (req.channel !== undefined) body.channel = req.channel;
  if (body.channel !== undefined && body.channel !== "" && (typeof body.channel !== "string" || !AIHUB_CHANNELS.includes(body.channel)))
    throw new Error("channel must be h3-global, h3-cn, or h3-vod");
  if (req.ratio !== undefined) body.ratio = req.ratio;
  if (body.ratio === undefined && req.content === undefined && metadata.content === undefined)
    body.ratio = contentInfo.hasMedia ? "adaptive" : "16:9";
  if (body.ratio !== undefined && !H3_RATIOS.includes(body.ratio)) throw new Error("ratio is invalid");
  if (!contentInfo.hasMedia && body.ratio === "adaptive") throw new Error("ratio adaptive requires a media input");
  // 手写原生 content 时不补写 ratio 或其它可选字段；统一便捷输入使用 H3 默认比例。
  if (req.content === undefined && metadata.content === undefined) {
    for (const key of ["first_frame_image", "last_frame_image", "reference_images", "reference_video", "reference_videos", "reference_audio", "reference_audios"]) delete body[key];
  }
  return body;
}

function generationAction(content) {
  return content.some(function (item) { return item.type === "image_url" || item.type === "video_url"; }) ? "image_to_video" : "text_to_video";
}

export function buildSubmitRequest(ctx) {
  const body = generationBody(applyConfiguredChannel(ctx.requestBody || {}, ctx), ctx.upstreamModel || ctx.model);
  const headers = { "Content-Type": "application/json", Accept: "application/json", Authorization: "Bearer " + ctx.apiKey };
  // 同一平台提交在渠道内部重试时使用同一幂等键，避免共享上游密钥时客户之间相互碰撞。
  if (ctx.publicTaskId) headers["Idempotency-Key"] = ctx.publicTaskId;
  return { url: ctx.baseUrl + "/v2/video_generation", method: "POST", headers: headers, body: body, action: generationAction(body.content) };
}

export function parseSubmitResponse(ctx, response) {
  const body = response.body || {};
  if (typeof body.task_id !== "string" || !body.task_id.trim()) throw new Error("AIHub response is missing task_id");
  // 查询阶段不会再次提交 channel；把创建时的路由保存到插件私有状态，
  // 让原生查询呈现器能够按渠道决定是否透传上游结果地址。
  return { taskId: body.task_id, taskData: body, state: { channel: configuredChannel(ctx) } };
}

export function extractUsage(ctx) {
  if (ctx.usagePurpose === "billing_ratios") return null;
  const body = generationBody(applyConfiguredChannel(ctx.requestBody || {}, ctx), ctx.upstreamModel || ctx.model);
  return {
    seconds: body.duration,
    resolution: body.resolution,
    input_images: body.content.filter(function (item) { return item.type === "image_url"; }).length,
    // URL 无法可靠提供输入时长，沿用 H3 总时长上限预扣；仅在表达式定价这些输入时产生费用。
    input_video_seconds: body.content.some(function (item) { return item.type === "video_url"; }) ? 15 : 0,
  };
}

export function buildQueryRequest(ctx) {
  return { url: ctx.baseUrl + "/v2/query/video_generation/" + encodeURIComponent(ctx.taskId), method: "GET", headers: { Accept: "application/json", Authorization: "Bearer " + ctx.apiKey } };
}

export function parseTaskResult(_ctx, body, response) {
  const error = body && body.error;
  if (error && typeof error === "object" && !Array.isArray(error)) {
    const message = typeof error.message === "string" && error.message.trim() ? error.message.trim() : "AIHub query failed";
    const statusCode = Number(response && response.status);
    // 4xx 任务请求错误是终态；限流、网关和 5xx 由轮询器保留任务并重试。
    if (statusCode !== 408 && statusCode !== 429 && statusCode < 500) return { status: "FAILURE", progress: "100%", reason: message };
    throw new Error(message);
  }
  const task = body && body.task;
  const statuses = { submitting: "QUEUED", submission_unknown: "QUEUED", queued: "QUEUED", running: "IN_PROGRESS", succeeded: "SUCCESS", failed: "FAILURE", cancelled: "FAILURE" };
  const status = task && statuses[task.status];
  if (typeof status !== "string") return { status: "UNKNOWN" };
  if (status === "SUCCESS" && !(task.content && typeof task.content.url === "string" && task.content.url)) throw new Error("AIHub success response is missing video content");
  // 上游下载地址仅留在私有快照；对外通过宿主签发的产物链接访问。
  const result = { status: status, progress: status === "QUEUED" ? "30%" : status === "IN_PROGRESS" ? "50%" : "100%" };
  if (status === "FAILURE") result.reason = (task.error && task.error.message) || "task " + task.status;
  return result;
}

export function extractUsageOnComplete(_task, _result, body) {
  const usage = body && body.task && body.task.usage;
  if (!usage || typeof usage !== "object" || Array.isArray(usage)) return null;
  const facts = {};
  for (const [key, value, min, max, integer] of [
    ["seconds", usage.output_seconds, H3_MIN_DURATION, H3_MAX_DURATION, false],
    ["input_images", usage.input_image_count, 0, 9, true],
    ["input_video_seconds", usage.input_seconds, 0, 15, false],
  ]) {
    // 缺失或异常用量保留冻结的预扣事实，不接受上游返回的负值、无限值或无界倍数。
    if (typeof value === "number" && Number.isFinite(value) && value >= min && value <= max && (!integer || Number.isInteger(value))) facts[key] = value;
  }
  return Object.keys(facts).length ? facts : null;
}

export function listArtifacts(task) {
  const data = task && task.data && typeof task.data === "object" ? task.data : task;
  const upstreamTask = data && data.task && typeof data.task === "object" ? data.task : null;
  const contentURL = upstreamTask && upstreamTask.content && typeof upstreamTask.content.url === "string" ? upstreamTask.content.url : "";
  const channel = task && task.state && typeof task.state === "object" ? task.state.channel : "";
  // h3-global 按合作方约定直接返回上游地址；其它路线仍由本站签发制品代理链接。
  if (channel === "h3-global") return [];
  // 官方 MiniMax CDN 已验证支持匿名访问，直接返回原始链接；AIHub 及区域入口仍走本站代理。
  return task && task.status === "SUCCESS" && contentURL && !isPublicMiniMaxCDN(contentURL)
    ? [{ key: "video", type: "video", mimeType: "video/mp4" }]
    : [];
}

function isPublicMiniMaxCDN(value) {
  return /^https:\/\/video-product\.cdn\.minimax\.io(?::443)?(?:[/?]|$)/i.test(String(value || ""));
}

function taskContentURL(task) {
  const data = task && task.data && typeof task.data === "object" ? task.data : task;
  const upstreamTask = data && data.task && typeof data.task === "object" ? data.task : null;
  return upstreamTask && upstreamTask.content && typeof upstreamTask.content.url === "string" ? upstreamTask.content.url : "";
}

function taskChannel(ctx) {
  const state = ctx && ctx.state;
  const channel = state && typeof state === "object" && !Array.isArray(state) ? state.channel : "";
  return typeof channel === "string" ? channel : "";
}

export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video" || !ctx.upstreamTaskId) throw new Error("artifact_not_found");
  const task = ctx.data && ctx.data.task;
  const contentURL = task && task.content && typeof task.content.url === "string" ? task.content.url : "";
  if (!contentURL) throw new Error("artifact_not_found");
  // 文档约定官方公开 CDN 直接匿名下载，避免把 AIHub 密钥发给第三方。
  if (/^https:\/\/video-product\.cdn\.minimax\.io(?::443)?(?:[/?]|$)/i.test(contentURL)) {
    return { url: contentURL, method: ctx.clientRequest.method, credentialless: true };
  }
  // AIHub 下载入口可能使用独立区域域名；回源携带渠道密钥，客户只访问本站代理。
  return {
    url: contentURL,
    method: ctx.clientRequest.method,
    headers: { Accept: "video/*", Authorization: "Bearer " + ctx.apiKey },
    allowCrossOrigin: true,
  };
}

export const native = {
  createTask: function (ctx) {
    const body = ctx.body && ctx.body.kind === "json" ? ctx.body.value : null;
    if (!body || typeof body !== "object" || Array.isArray(body)) throw new Error("JSON object body required");
    if (body.duration === undefined || body.resolution === undefined || !Array.isArray(body.content)) throw new Error("content, duration and resolution are required");
    // 完整原生报文放入规范请求，保证未知可选字段、显式 false/0 和素材 URL 原样发送。
    const requestBody = { model: body.model, duration: body.duration, resolution: body.resolution, metadata: body };
    const normalized = generationBody(requestBody, body.model);
    return { kind: "submit", model: body.model, action: generationAction(normalized.content), requestBody: requestBody };
  },
  taskCreated: function (_ctx, task) {
    return { task_id: task.task_id };
  },
  taskStatus: function (ctx, task) {
    const original = (task.data && task.data.task) || {};
    const statuses = { NOT_START: "queued", SUBMITTED: "queued", QUEUED: "queued", IN_PROGRESS: "running", SUCCESS: "succeeded", FAILURE: "failed" };
    const detail = Object.assign({}, original, { id: task.task_id, status: statuses[task.status] || "queued" });
    if (detail.status === "queued" && ["submitting", "submission_unknown"].includes(original.status)) detail.status = original.status;
    if (task.status === "FAILURE" && original.status === "cancelled") detail.status = "cancelled";
    if (task.fail_reason && !detail.error) detail.error = { message: task.fail_reason };
    delete detail.content;
    if (task.status === "SUCCESS") {
      const artifact = ctx.artifacts && ctx.artifacts.video;
      const directURL = taskContentURL(task);
      const outputURL = taskChannel(ctx) === "h3-global" && directURL
        ? directURL
        : (artifact && artifact.url ? artifact.url : (isPublicMiniMaxCDN(directURL) ? directURL : ""));
      if (!outputURL) throw new Error("video artifact is unavailable");
      detail.content = Object.assign({}, original.content || {}, { url: outputURL });
    }
    return { task: detail };
  },
  error: function (_ctx, error) {
    return { type: "error", error: { code: error.code, type: error.code, http_code: String(error.httpStatus), message: error.message } };
  },
};

// 统一入口转换素材引用；原生 content 和 metadata.content 均保留原样。
function decodeUnified(ctx) {
  let req;
  if (ctx.body && ctx.body.kind === "json") {
    req = ctx.body.value;
    if (!req || typeof req !== "object" || Array.isArray(req)) throw new Error("JSON object body required");
    req = Object.assign({}, req);
  } else if (ctx.body && ctx.body.kind === "multipart") {
    req = {};
    for (const key of Object.keys(ctx.body.fields || {})) {
      const values = ctx.body.fields[key];
      if (values.length !== 1) throw new Error(key + " must be provided once");
      req[key] = values[0];
    }
    if (req.metadata !== undefined) req.metadata = JSON.parse(req.metadata);
    if ((ctx.body.files || []).length) {
      if (ctx.body.files.length !== 1 || ctx.body.files[0].field !== "input_reference") throw new Error("only one input_reference file is supported");
      if (req.metadata !== undefined && (!req.metadata || typeof req.metadata !== "object" || Array.isArray(req.metadata))) throw new Error("metadata must be an object");
      req.metadata = Object.assign({}, req.metadata || {}, { first_frame_image: { __fileRef: "request_file:input_reference", encoding: "dataUrl", maxBytes: 20971520 } });
    }
  } else throw new Error("JSON or multipart body required");
  if (req.input !== undefined) {
    if (typeof req.input !== "string") throw new Error("input must be a text string");
    req.prompt = req.input;
  }
  if (req.seconds !== undefined) req.duration = Number(req.seconds);
  else if (req.duration !== undefined) req.duration = Number(req.duration);
  if (req.size !== undefined && !req.resolution) {
    const size = String(req.size).toUpperCase();
    if (size === "2K" || size.includes("2048")) req.resolution = "2K";
    else if (size.includes("768")) req.resolution = "768P";
    else throw new Error("size must describe a 768P or 2K video");
  }
  const normalized = generationBody(req, ctx.upstreamModel || ctx.model);
  return { kind: "submit", model: ctx.model, action: generationAction(normalized.content), requestBody: req };
}

function videoText(ctx, task) {
  const artifact = ctx.artifacts && ctx.artifacts.video;
  const directURL = taskContentURL(task);
  const outputURL = taskChannel(ctx) === "h3-global" && directURL
    ? directURL
    : (artifact && artifact.url ? artifact.url : (isPublicMiniMaxCDN(directURL) ? directURL : ""));
  if (!outputURL) throw new Error("video artifact is unavailable");
  const url = outputURL.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  return '<video controls src="' + url + '"></video>';
}

export const protocols = {
  // 无前缀入口使用原生输入输出；渠道分发由宿主完成。
  minimax_video: {
    decodeRequest: function (ctx) {
      return native.createTask(ctx);
    },
    renderCreated: function (ctx, task) {
      return native.taskCreated(ctx, task);
    },
    render: function (ctx, task) {
      return native.taskStatus(ctx, task);
    },
  },
  openai_video: {
    decodeRequest: decodeUnified,
    render: function (_ctx, task) { return { id: task.task_id, object: "video" }; },
  },
  openai_responses: {
    decodeRequest: decodeUnified,
    renderEvents: function (ctx, task, previous) {
      const status = task.status;
      const state = { status: status };
      if (status === "SUCCESS") return { events: previous && previous.status === status ? [] : [{ type: "output", data: videoText(ctx, task) }], state: state, done: true };
      if (status === "FAILURE") return { events: [{ type: "error", code: "task_failed", message: task.fail_reason || "task failed" }], state: state, done: true };
      return { events: previous && previous.status === status ? [] : [{ type: "progress", message: String(status).toLowerCase() }], state: state, done: false };
    },
    renderFinal: function (ctx, task) {
      return { output: [{ type: "message", status: "completed", role: "assistant", content: [{ type: "output_text", text: videoText(ctx, task), annotations: [], logprobs: [] }] }], metadata: { vendor: "aihub" } };
    },
  },
};
