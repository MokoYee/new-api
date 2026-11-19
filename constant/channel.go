package constant

const (
	ChannelTypeUnknown        = 0
	ChannelTypeOpenAI         = 1
	ChannelTypeMidjourney     = 2
	ChannelTypeAzure          = 3
	ChannelTypeOllama         = 4
	ChannelTypeMidjourneyPlus = 5
	ChannelTypeOpenAIMax      = 6
	ChannelTypeOhMyGPT        = 7
	ChannelTypeCustom         = 8
	ChannelTypeAILS           = 9
	ChannelTypeAIProxy        = 10
	ChannelTypePaLM           = 11
	ChannelTypeAPI2GPT        = 12
	ChannelTypeAIGC2D         = 13
	ChannelTypeAnthropic      = 14
	ChannelTypeBaidu          = 15
	ChannelTypeZhipu          = 16
	ChannelTypeAli            = 17
	ChannelTypeXunfei         = 18
	ChannelType360            = 19
	ChannelTypeOpenRouter     = 20
	ChannelTypeAIProxyLibrary = 21
	ChannelTypeFastGPT        = 22
	ChannelTypeTencent        = 23
	ChannelTypeGemini         = 24
	ChannelTypeMoonshot       = 25
	ChannelTypeZhipu_v4       = 26
	ChannelTypePerplexity     = 27
	ChannelTypeLingYiWanWu    = 31
	ChannelTypeAws            = 33
	ChannelTypeCohere         = 34
	ChannelTypeMiniMax        = 35
	ChannelTypeSunoAPI        = 36
	ChannelTypeDify           = 37
	ChannelTypeJina           = 38
	ChannelCloudflare         = 39
	ChannelTypeSiliconFlow    = 40
	ChannelTypeVertexAi       = 41
	ChannelTypeMistral        = 42
	ChannelTypeDeepSeek       = 43
	ChannelTypeMokaAI         = 44
	ChannelTypeVolcEngine     = 45
	ChannelTypeBaiduV2        = 46
	ChannelTypeXinference     = 47
	ChannelTypeXai            = 48
	ChannelTypeCoze           = 49
	ChannelTypeKling          = 50
	ChannelTypeJimeng         = 51
	ChannelTypeVidu           = 52
	ChannelTypeSubmodel       = 53
	ChannelTypeDoubaoVideo    = 54
	ChannelTypeSora           = 55
	ChannelTypeReplicate      = 56
	ChannelTypeCodex          = 57
	ChannelTypeAdvancedCustom = 58
	ChannelTypeSub2API        = 59
	ChannelTypeNewAPI         = 60
	ChannelTypeTaskPlugin     = 61
	ChannelTypeVLLM           = 62
	ChannelTypeSGLang         = 63
	ChannelTypeDummy          // this one is only for count, do not add any channel after this

	ChannelTypeGenericVideo   = 10001
	ChannelTypeTurboVideo     = 10020
	ChannelTypeVVDance        = 10021
	ChannelTypeECloudDance    = 10022
	ChannelTypeBytePlusDance  = 10023
	ChannelTypeSeedanceBearer = 10025
	ChannelTypeAIPing         = 10026
	ChannelTypeDXSeedance     = 10027
	ChannelTypeSophnet        = 10028
	ChannelTypeMLSVNEX        = 10029
	ChannelTypeLumlum         = 10030

	// 独立模型协议适配器保留段，避免与官方渠道和 10001+ 统一视频渠道冲突。
	ChannelTypeVolcSeedAudio = 1003
	ChannelTypeTripo         = 1004
)

var ChannelBaseURLs = map[int]string{
	ChannelTypeOpenAI:         "https://api.openai.com",
	ChannelTypeMidjourney:     "https://oa.api2d.net",
	ChannelTypeAzure:          "",
	ChannelTypeOllama:         "http://localhost:11434",
	ChannelTypeMidjourneyPlus: "https://api.openai-sb.com",
	ChannelTypeOpenAIMax:      "https://api.openaimax.com",
	ChannelTypeOhMyGPT:        "https://api.ohmygpt.com",
	ChannelTypeCustom:         "",
	ChannelTypeAILS:           "https://api.caipacity.com",
	ChannelTypeAIProxy:        "https://api.aiproxy.io",
	ChannelTypePaLM:           "",
	ChannelTypeAPI2GPT:        "https://api.api2gpt.com",
	ChannelTypeAIGC2D:         "https://api.aigc2d.com",
	ChannelTypeAnthropic:      "https://api.anthropic.com",
	ChannelTypeBaidu:          "https://aip.baidubce.com",
	ChannelTypeZhipu:          "https://open.bigmodel.cn",
	ChannelTypeAli:            "https://dashscope.aliyuncs.com",
	ChannelTypeXunfei:         "",
	ChannelType360:            "https://api.360.cn",
	ChannelTypeOpenRouter:     "https://openrouter.ai/api",
	ChannelTypeAIProxyLibrary: "https://api.aiproxy.io",
	ChannelTypeFastGPT:        "https://fastgpt.run/api/openapi",
	ChannelTypeTencent:        "https://hunyuan.tencentcloudapi.com",
	ChannelTypeGemini:         "https://generativelanguage.googleapis.com",
	ChannelTypeMoonshot:       "https://api.moonshot.cn",
	ChannelTypeZhipu_v4:       "https://open.bigmodel.cn",
	ChannelTypePerplexity:     "https://api.perplexity.ai",
	ChannelTypeLingYiWanWu:    "https://api.lingyiwanwu.com",
	ChannelTypeAws:            "",
	ChannelTypeCohere:         "https://api.cohere.ai",
	ChannelTypeMiniMax:        "https://api.minimax.chat",
	ChannelTypeSunoAPI:        "",
	ChannelTypeDify:           "https://api.dify.ai",
	ChannelTypeJina:           "https://api.jina.ai",
	ChannelCloudflare:         "https://api.cloudflare.com",
	ChannelTypeSiliconFlow:    "https://api.siliconflow.cn",
	ChannelTypeVertexAi:       "",
	ChannelTypeMistral:        "https://api.mistral.ai",
	ChannelTypeDeepSeek:       "https://api.deepseek.com",
	ChannelTypeMokaAI:         "https://api.moka.ai",
	ChannelTypeVolcEngine:     "https://ark.cn-beijing.volces.com",
	ChannelTypeBaiduV2:        "https://qianfan.baidubce.com",
	ChannelTypeXinference:     "",
	ChannelTypeXai:            "https://api.x.ai",
	ChannelTypeCoze:           "https://api.coze.cn",
	ChannelTypeKling:          "https://api.klingai.com",
	ChannelTypeJimeng:         "https://visual.volcengineapi.com",
	ChannelTypeVidu:           "https://api.vidu.cn",
	ChannelTypeSubmodel:       "https://llm.submodel.ai",
	ChannelTypeDoubaoVideo:    "https://ark.cn-beijing.volces.com",
	ChannelTypeSora:           "https://api.openai.com",
	ChannelTypeReplicate:      "https://api.replicate.com",
	ChannelTypeCodex:          "https://chatgpt.com",
	ChannelTypeAdvancedCustom: "",
	ChannelTypeSub2API:        "",
	ChannelTypeNewAPI:         "",
	ChannelTypeGenericVideo:   "",
	ChannelTypeTurboVideo:     "https://turbo-api.com",
	ChannelTypeVVDance:        "",
	ChannelTypeECloudDance:    "",
	ChannelTypeBytePlusDance:  "https://ark.ap-southeast.bytepluses.com/api/v3",
	ChannelTypeSeedanceBearer: "",
	ChannelTypeAIPing:         "",
	ChannelTypeDXSeedance:     "",
	ChannelTypeSophnet:        "",
	ChannelTypeMLSVNEX:        "",
	ChannelTypeLumlum:         "",

	ChannelTypeVolcSeedAudio: "https://openspeech.bytedance.com",
	ChannelTypeTripo:         "https://openapi.tripo3d.com",
}

// GetChannelBaseURL returns the built-in base URL for a channel type.
// Custom channel records continue to override it through Channel.BaseURL.
func GetChannelBaseURL(channelType int) string {
	return ChannelBaseURLs[channelType]
}

var ChannelTypeNames = map[int]string{
	ChannelTypeUnknown:        "Unknown",
	ChannelTypeOpenAI:         "OpenAI",
	ChannelTypeMidjourney:     "Midjourney",
	ChannelTypeAzure:          "Azure",
	ChannelTypeOllama:         "Ollama",
	ChannelTypeMidjourneyPlus: "MidjourneyPlus",
	ChannelTypeOpenAIMax:      "OpenAIMax",
	ChannelTypeOhMyGPT:        "OhMyGPT",
	ChannelTypeCustom:         "Custom",
	ChannelTypeAILS:           "AILS",
	ChannelTypeAIProxy:        "AIProxy",
	ChannelTypePaLM:           "PaLM",
	ChannelTypeAPI2GPT:        "API2GPT",
	ChannelTypeAIGC2D:         "AIGC2D",
	ChannelTypeAnthropic:      "Anthropic",
	ChannelTypeBaidu:          "Baidu",
	ChannelTypeZhipu:          "Zhipu",
	ChannelTypeAli:            "Ali",
	ChannelTypeXunfei:         "Xunfei",
	ChannelType360:            "360",
	ChannelTypeOpenRouter:     "OpenRouter",
	ChannelTypeAIProxyLibrary: "AIProxyLibrary",
	ChannelTypeFastGPT:        "FastGPT",
	ChannelTypeTencent:        "Tencent",
	ChannelTypeGemini:         "Gemini",
	ChannelTypeMoonshot:       "Moonshot",
	ChannelTypeZhipu_v4:       "ZhipuV4",
	ChannelTypePerplexity:     "Perplexity",
	ChannelTypeLingYiWanWu:    "LingYiWanWu",
	ChannelTypeAws:            "AWS",
	ChannelTypeCohere:         "Cohere",
	ChannelTypeMiniMax:        "MiniMax",
	ChannelTypeSunoAPI:        "SunoAPI",
	ChannelTypeDify:           "Dify",
	ChannelTypeJina:           "Jina",
	ChannelCloudflare:         "Cloudflare",
	ChannelTypeSiliconFlow:    "SiliconFlow",
	ChannelTypeVertexAi:       "VertexAI",
	ChannelTypeMistral:        "Mistral",
	ChannelTypeDeepSeek:       "DeepSeek",
	ChannelTypeMokaAI:         "MokaAI",
	ChannelTypeVolcEngine:     "VolcEngine",
	ChannelTypeBaiduV2:        "BaiduV2",
	ChannelTypeXinference:     "Xinference",
	ChannelTypeXai:            "xAI",
	ChannelTypeCoze:           "Coze",
	ChannelTypeKling:          "Kling",
	ChannelTypeJimeng:         "Jimeng",
	ChannelTypeVidu:           "Vidu",
	ChannelTypeSubmodel:       "Submodel",
	ChannelTypeDoubaoVideo:    "Doubao",
	ChannelTypeSora:           "Sora",
	ChannelTypeReplicate:      "Replicate",
	ChannelTypeCodex:          "ChatGPT Subscription (Codex)",
	ChannelTypeAdvancedCustom: "Advanced Custom",
	ChannelTypeSub2API:        "Sub2API",
	ChannelTypeNewAPI:         "New API",
	ChannelTypeTaskPlugin:     "Task Plugin",
	ChannelTypeGenericVideo:   "GenericVideo",
	ChannelTypeTurboVideo:     "TurboVideo",
	ChannelTypeVVDance:        "VVDance",
	ChannelTypeECloudDance:    "ECloudDance",
	ChannelTypeBytePlusDance:  "Ark Seedance",
	ChannelTypeSeedanceBearer: "Seedance",
	ChannelTypeAIPing:         "AI-Ping",
	ChannelTypeDXSeedance:     "DX Seedance",
	ChannelTypeSophnet:        "Sophnet Seedance",
	ChannelTypeMLSVNEX:        "MLSLabs Seedance",
	ChannelTypeLumlum:         "Lumlum Seedance",

	ChannelTypeVolcSeedAudio: "Volcengine Seed Audio",
	ChannelTypeTripo:         "Tripo",
}

func GetChannelTypeName(channelType int) string {
	if name, ok := ChannelTypeNames[channelType]; ok {
		return name
	}
	return "Unknown"
}

type ChannelSpecialBase struct {
	ClaudeBaseURL string
	OpenAIBaseURL string
}

var ChannelSpecialBases = map[string]ChannelSpecialBase{
	"glm-coding-plan": {
		ClaudeBaseURL: "https://open.bigmodel.cn/api/anthropic",
		OpenAIBaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
	},
	"glm-coding-plan-international": {
		ClaudeBaseURL: "https://api.z.ai/api/anthropic",
		OpenAIBaseURL: "https://api.z.ai/api/coding/paas/v4",
	},
	"kimi-coding-plan": {
		ClaudeBaseURL: "https://api.kimi.com/coding",
		OpenAIBaseURL: "https://api.kimi.com/coding/v1",
	},
	"doubao-coding-plan": {
		ClaudeBaseURL: "https://ark.cn-beijing.volces.com/api/coding",
		OpenAIBaseURL: "https://ark.cn-beijing.volces.com/api/coding/v3",
	},
}

// IsAdvancedCustomChannel includes named channels backed by route presets.
func IsAdvancedCustomChannel(channelType int) bool {
	switch channelType {
	case ChannelTypeAdvancedCustom, ChannelTypeVLLM, ChannelTypeSGLang:
		return true
	default:
		return false
	}
}
