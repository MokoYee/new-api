// Seed-Audio 同步生成后立即完成任务，复用宿主预扣、结算与审计流程。
export const meta = {
  apiVersion: 1,
  key: "seed-audio",
  name: "Seed Audio",
  icon: "Doubao.Color",
  description: { en: "Volcengine Seed-Audio audio generation", zh: "火山引擎 Seed-Audio 音频生成" },
  version: "1.0.0",
  author: { name: "QuantumNous" },
  channelTypes: [1003],
  models: ["seed-audio-1.0"],
  fetchMode: "per_task",
  usageSchema: { seconds: { type: "number", unit: "second", description: { en: "Audio generation unit price", zh: "音频生成单价" } } },
  routes: [
    {
      method: "POST",
      path: "/seed-audio/api/v3/tts/create",
      type: "submit",
      models: ["seed-audio-1.0"],
      decode: "decodeRequest",
      render: "taskCreated",
      retainResult: false,
    },
  ],
};

function text(value) {
  return value === undefined || value === null ? "" : String(value).trim();
}
function obj(value) {
  return value && typeof value === "object" && !Array.isArray(value) ? value : {};
}

export const native = {
  decodeRequest: function (ctx) {
    if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
    const body = obj(ctx.body.value);
    const model = text(body.model);
    if (model !== "seed-audio-1.0") throw new Error("model must be seed-audio-1.0");
    const prompt = body.text_prompt;
    if (typeof prompt !== "string" || !prompt.trim() || Array.from(prompt).length > 3000)
      throw new Error("text_prompt is required and must not exceed 3000 characters");
    if (body.references !== undefined && !Array.isArray(body.references)) throw new Error("references must be an array");
    const references = Array.isArray(body.references) ? body.references : [];
    if (references.length > 3) throw new Error("references must contain at most three items");
    let images = 0,
      audios = 0;
    for (const reference of references) {
      if (!reference || typeof reference !== "object" || Array.isArray(reference)) throw new Error("each reference must be an object");
      for (const key of ["speaker", "audio_url", "audio_data", "image_url", "image_data"]) {
        if (reference[key] !== undefined && (typeof reference[key] !== "string" || !reference[key].trim()))
          throw new Error(key + " must be a non-empty string");
      }
      const audioCount = ["speaker", "audio_url", "audio_data"].filter(function (key) {
        return reference[key] !== undefined;
      }).length;
      const imageCount = ["image_url", "image_data"].filter(function (key) {
        return reference[key] !== undefined;
      }).length;
      if (audioCount > 1 || imageCount > 1 || (audioCount && imageCount)) throw new Error("reference media fields are mutually exclusive");
      if (!audioCount && !imageCount) throw new Error("reference media is required");
      // Base64 的编码长度也受 10 MiB 文件上限约束，URL 资源的实际大小由上游校验。
      for (const key of ["audio_data", "image_data"]) {
        if (reference[key] && reference[key].length > Math.ceil((10 * 1024 * 1024) / 3) * 4) throw new Error(key + " exceeds the 10 MiB reference limit");
      }
      audios += audioCount;
      images += imageCount;
    }
    if (images > 1) throw new Error("at most one image reference is allowed");
    if (images && audios) throw new Error("image references and audio references cannot be mixed");
    // 保留官方字段、显式 0/false 及文本空格；后续官方可选参数可直接透传。
    return { kind: "submit", model: model, action: "audio_generation", requestBody: body };
  },
  taskCreated: function (ctx, task) {
    return task.data || {};
  },
  // 平台错误仍保留官方整数 code 类型；具体错误编号由网关产生。
  error: function (ctx, error) {
    return { code: error.httpStatus, message: error.message };
  },
};

export function buildSubmitRequest(ctx) {
  const req = ctx.requestBody || {};
  const requestID = utils.uuid();
  const headers = { "Content-Type": "application/json", Accept: "application/json", "X-Api-Key": ctx.apiKey, "X-Api-Request-Id": requestID };
  return { url: ctx.baseUrl + "/api/v3/tts/create", method: "POST", headers: headers, body: req, maxResponseBytes: 32 * 1024 * 1024 };
}

export function parseSubmitResponse(ctx, resp) {
  const body = resp.body || {};
  if (Number(body.code || 0) !== 0) throw new Error(body.message || "Seed-Audio generation failed");
  if (!text(body.audio) && !text(body.url)) throw new Error("Seed-Audio response is missing audio and url");
  // Base64 音频只在本次成功响应中呈现，持久化摘要保留 URL、时长和字幕。
  const summary = Object.assign({}, body);
  delete summary.audio;
  return {
    taskId: ctx.publicTaskId || utils.uuid(),
    taskData: summary,
    presentationData: body,
    immediate: { status: "SUCCESS", progress: "100%", url: text(body.url) },
  };
}

export function extractUsage(ctx) {
  if (ctx.usagePurpose === "billing_ratios") return null;
  // 请求没有可置信的时长字段，按官方 120 秒上限预扣，原始输出时长到达后结算。
  return { seconds: 120 };
}
export function extractUsageOnComplete(ctx, result, body) {
  const duration = (body || {}).original_duration;
  // 非法上游数值保留预扣，不能把变速后的 duration 或异常值当作官方计费用量。
  return typeof duration === "number" && Number.isFinite(duration) && duration >= 0 && duration <= 120 ? { seconds: duration } : null;
}
// 宿主 v1 必须提供查询钩子，但同步接口没有上游查询操作，禁止伪造 GET 请求。
export function buildQueryRequest() {
  throw new Error("Seed-Audio synchronous tasks do not support upstream polling");
}
export function parseTaskResult() {
  throw new Error("Seed-Audio synchronous tasks do not support upstream polling");
}
export function listArtifacts(task) {
  return task.status === "SUCCESS" && task.data && text(task.data.url) ? [{ key: "audio", type: "audio", mimeType: "audio/*" }] : [];
}
export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "audio") throw new Error("artifact_not_found");
  const data = ctx.data || {};
  if (!text(data.url)) throw new Error("artifact_not_found");
  return { url: text(data.url), method: ctx.clientRequest.method, credentialless: true };
}
