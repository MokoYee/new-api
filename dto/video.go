package dto

type VideoRequest struct {
	Model          string         `json:"model,omitempty" example:"kling-v1"`                                                                                                                                    // Model/style ID
	Prompt         string         `json:"prompt,omitempty" example:"宇航员站起身走了"`                                                                                                                                   // Text prompt
	Image          string         `json:"image,omitempty" example:"https://h2.inkwai.com/bs2/upload-ylab-stunt/se/ai_portal_queue_mmu_image_upscale_aiweb/3214b798-e1b4-4b00-b7af-72b5b0417420_raw_image_0.jpg"` // Image input (URL/Base64)
	Duration       float64        `json:"duration" example:"5.0"`                                                                                                                                                // Video duration (seconds)
	Width          int            `json:"width" example:"512"`                                                                                                                                                   // Video width
	Height         int            `json:"height" example:"512"`                                                                                                                                                  // Video height
	Fps            int            `json:"fps,omitempty" example:"30"`                                                                                                                                            // Video frame rate
	Seed           int            `json:"seed,omitempty" example:"20231234"`                                                                                                                                     // Random seed
	N              int            `json:"n,omitempty" example:"1"`                                                                                                                                               // Number of videos to generate
	ResponseFormat string         `json:"response_format,omitempty" example:"url"`                                                                                                                               // Response format
	User           string         `json:"user,omitempty" example:"user-1234"`                                                                                                                                    // User identifier
	Metadata       map[string]any `json:"metadata,omitempty"`                                                                                                                                                    // Vendor-specific/custom params (e.g. negative_prompt, style, quality_level, etc.)
}

// VideoResponse 视频生成提交任务后的响应
type VideoResponse struct {
	TaskId string `json:"task_id"`
	Status string `json:"status"`
}

// VideoTaskResponse 查询视频生成任务状态的响应
type VideoTaskResponse struct {
	TaskId   string             `json:"task_id" example:"abcd1234efgh"` // 任务ID
	Status   string             `json:"status" example:"succeeded"`     // 任务状态
	Url      string             `json:"url,omitempty"`                  // 视频资源URL（成功时）
	Format   string             `json:"format,omitempty" example:"mp4"` // 视频格式
	Metadata *VideoTaskMetadata `json:"metadata,omitempty"`             // 结果元数据
	Error    *VideoTaskError    `json:"error,omitempty"`                // 错误信息（失败时）
}

// VideoTaskMetadata 视频任务元数据
type VideoTaskMetadata struct {
	Duration float64 `json:"duration" example:"5.0"`  // 实际生成的视频时长
	Fps      int     `json:"fps" example:"30"`        // 实际帧率
	Width    int     `json:"width" example:"512"`     // 实际宽度
	Height   int     `json:"height" example:"512"`    // 实际高度
	Seed     int     `json:"seed" example:"20231234"` // 使用的随机种子
}

// VideoTaskError 视频任务错误信息
type VideoTaskError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// VideoGenerationTaskResponse 是统一视频任务接口的火山方舟兼容响应。
// 该结构只暴露稳定的公开任务字段，禁止携带内部渠道、用户或上游任务标识。
type VideoGenerationTaskResponse struct {
	*APITaskBilling
	ID        string                      `json:"id"`
	Model     string                      `json:"model"`
	Status    string                      `json:"status"`
	CreatedAt int64                       `json:"created_at"`
	UpdatedAt int64                       `json:"updated_at"`
	Content   *VideoGenerationTaskContent `json:"content"`
	Usage     *VideoGenerationTaskUsage   `json:"usage"`
	Error     *VideoGenerationTaskError   `json:"error"`
	Draft     bool                        `json:"draft"`
}

// VideoGenerationTaskContent 保存成功任务的视频结果。
// 新增官方字段应在此统一映射，适配器只负责保存脱敏后的上游详情。
type VideoGenerationTaskContent struct {
	VideoURL     string `json:"video_url"`
	LastFrameURL string `json:"last_frame_url,omitempty"`
}

// VideoGenerationTaskUsage 保存上游确认的实际用量，按秒任务不虚构 Token 数。
type VideoGenerationTaskUsage struct {
	*VideoGenerationTaskTokenUsage
	Seconds            *float64 `json:"seconds,omitempty"`
	Resolution         string   `json:"resolution,omitempty"`
	InputVideoSeconds  *float64 `json:"input_video_seconds,omitempty"`
	OutputVideoSeconds *float64 `json:"output_video_seconds,omitempty"`
}

// VideoGenerationTaskTokenUsage 保留既有 Token 用量报文，包括显式零值。
type VideoGenerationTaskTokenUsage struct {
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// VideoGenerationTaskError 保存失败任务的稳定错误信息。
type VideoGenerationTaskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
