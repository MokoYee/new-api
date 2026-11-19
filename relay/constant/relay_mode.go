package constant

import (
	"strings"
)

const (
	// OfficialVideoTaskPath 是现有统一视频任务协议对外公开的集合路由。
	OfficialVideoTaskPath = "/api/v3/contents/generations/tasks"
	// VolcArkVideoTaskPath 是严格遵循火山方舟任务响应契约的独立集合路由。
	VolcArkVideoTaskPath = "/ark/api/v3/contents/generations/tasks"
)

const (
	RelayModeUnknown = iota
	RelayModeChatCompletions
	RelayModeCompletions
	RelayModeEmbeddings
	RelayModeModerations
	RelayModeImagesGenerations
	RelayModeImagesEdits
	RelayModeEdits

	RelayModeMidjourneyImagine
	RelayModeMidjourneyDescribe
	RelayModeMidjourneyBlend
	RelayModeMidjourneyChange
	RelayModeMidjourneySimpleChange
	RelayModeMidjourneyNotify
	RelayModeMidjourneyTaskFetch
	RelayModeMidjourneyTaskImageSeed
	RelayModeMidjourneyTaskFetchByCondition
	RelayModeMidjourneyAction
	RelayModeMidjourneyModal
	RelayModeMidjourneyShorten
	RelayModeSwapFace
	RelayModeMidjourneyUpload
	RelayModeMidjourneyVideo
	RelayModeMidjourneyEdits

	RelayModeAudioSpeech        // tts
	RelayModeAudioTranscription // whisper
	RelayModeAudioTranslation   // whisper

	RelayModeVideoFetchByID
	RelayModeVideoSubmit

	RelayModeRerank

	RelayModeResponses

	RelayModeRealtime

	RelayModeGemini

	RelayModeResponsesCompact

	RelayModeAlphaSearch
	RelayModeToolsSearch
	RelayModeToolsFetch
	RelayModeSunoFetch
	RelayModeSunoFetchByID
)

func Path2RelayMode(path string) int {
	relayMode := RelayModeUnknown
	if strings.HasPrefix(path, "/v1/chat/completions") || strings.HasPrefix(path, "/pg/chat/completions") {
		relayMode = RelayModeChatCompletions
	} else if strings.HasPrefix(path, "/v1/completions") {
		relayMode = RelayModeCompletions
	} else if strings.HasPrefix(path, "/v1/embeddings") {
		relayMode = RelayModeEmbeddings
	} else if strings.HasSuffix(path, "embeddings") {
		relayMode = RelayModeEmbeddings
	} else if strings.HasPrefix(path, "/v1/moderations") {
		relayMode = RelayModeModerations
	} else if strings.HasPrefix(path, "/v1/images/generations") {
		relayMode = RelayModeImagesGenerations
	} else if strings.HasPrefix(path, "/v1/images/edits") {
		relayMode = RelayModeImagesEdits
	} else if strings.HasPrefix(path, "/v1/edits") {
		relayMode = RelayModeEdits
	} else if strings.HasPrefix(path, "/v1/responses/compact") {
		relayMode = RelayModeResponsesCompact
	} else if strings.HasPrefix(path, "/v1/responses") {
		relayMode = RelayModeResponses
	} else if strings.HasPrefix(path, "/v1/alpha/search") {
		relayMode = RelayModeAlphaSearch
	} else if strings.HasPrefix(path, "/v1/tools/search") {
		relayMode = RelayModeToolsSearch
	} else if strings.HasPrefix(path, "/v1/tools/fetch") {
		relayMode = RelayModeToolsFetch
	} else if strings.HasPrefix(path, "/v1/audio/speech") {
		relayMode = RelayModeAudioSpeech
	} else if strings.HasPrefix(path, "/v1/audio/transcriptions") {
		relayMode = RelayModeAudioTranscription
	} else if strings.HasPrefix(path, "/v1/audio/translations") {
		relayMode = RelayModeAudioTranslation
	} else if strings.HasPrefix(path, "/v1/rerank") {
		relayMode = RelayModeRerank
	} else if strings.HasPrefix(path, "/v1/realtime") {
		relayMode = RelayModeRealtime
	} else if IsOfficialVideoTaskCollectionPath(path) {
		relayMode = RelayModeVideoSubmit
	} else if IsMiniMaxVideoTaskCollectionPath(path) {
		relayMode = RelayModeVideoSubmit
	} else if IsOfficialVideoTaskDetailPath(path) {
		relayMode = RelayModeVideoFetchByID
	} else if strings.HasPrefix(path, "/v1beta/models") || strings.HasPrefix(path, "/v1/models") {
		relayMode = RelayModeGemini
	} else if strings.HasPrefix(path, "/mj") {
		relayMode = Path2RelayModeMidjourney(path)
	}
	return relayMode
}

// IsOfficialVideoTaskCollectionPath 判断请求是否命中统一视频任务创建路由。
func IsOfficialVideoTaskCollectionPath(path string) bool {
	return isVideoTaskCollectionPath(path, OfficialVideoTaskPath) ||
		isVideoTaskCollectionPath(path, VolcArkVideoTaskPath)
}

// IsMiniMaxVideoTaskCollectionPath 判断 MiniMax 原生视频创建路由。
func IsMiniMaxVideoTaskCollectionPath(path string) bool {
	return path == "/v2/video_generation" || path == "/v2/video_generation/"
}

// IsOfficialVideoTaskDetailPath 判断请求是否命中统一视频任务详情路由。
func IsOfficialVideoTaskDetailPath(path string) bool {
	return isVideoTaskDetailPath(path, OfficialVideoTaskPath) ||
		isVideoTaskDetailPath(path, VolcArkVideoTaskPath)
}

// IsVolcArkVideoTaskCollectionPath 判断请求是否命中火山方舟兼容任务创建路由。
func IsVolcArkVideoTaskCollectionPath(path string) bool {
	return isVideoTaskCollectionPath(path, VolcArkVideoTaskPath)
}

// IsVolcArkVideoTaskDetailPath 判断请求是否命中火山方舟兼容任务查询路由。
func IsVolcArkVideoTaskDetailPath(path string) bool {
	return isVideoTaskDetailPath(path, VolcArkVideoTaskPath)
}

func isVideoTaskCollectionPath(path string, collectionPath string) bool {
	return path == collectionPath || path == collectionPath+"/"
}

func isVideoTaskDetailPath(path string, collectionPath string) bool {
	return strings.HasPrefix(path, collectionPath+"/") && !isVideoTaskCollectionPath(path, collectionPath)
}

func Path2RelayModeMidjourney(path string) int {
	relayMode := RelayModeUnknown
	if strings.HasSuffix(path, "/mj/submit/action") {
		// midjourney plus
		relayMode = RelayModeMidjourneyAction
	} else if strings.HasSuffix(path, "/mj/submit/modal") {
		// midjourney plus
		relayMode = RelayModeMidjourneyModal
	} else if strings.HasSuffix(path, "/mj/submit/shorten") {
		// midjourney plus
		relayMode = RelayModeMidjourneyShorten
	} else if strings.HasSuffix(path, "/mj/insight-face/swap") {
		// midjourney plus
		relayMode = RelayModeSwapFace
	} else if strings.HasSuffix(path, "/submit/upload-discord-images") {
		// midjourney plus
		relayMode = RelayModeMidjourneyUpload
	} else if strings.HasSuffix(path, "/mj/submit/imagine") {
		relayMode = RelayModeMidjourneyImagine
	} else if strings.HasSuffix(path, "/mj/submit/video") {
		relayMode = RelayModeMidjourneyVideo
	} else if strings.HasSuffix(path, "/mj/submit/edits") {
		relayMode = RelayModeMidjourneyEdits
	} else if strings.HasSuffix(path, "/mj/submit/blend") {
		relayMode = RelayModeMidjourneyBlend
	} else if strings.HasSuffix(path, "/mj/submit/describe") {
		relayMode = RelayModeMidjourneyDescribe
	} else if strings.HasSuffix(path, "/mj/notify") {
		relayMode = RelayModeMidjourneyNotify
	} else if strings.HasSuffix(path, "/mj/submit/change") {
		relayMode = RelayModeMidjourneyChange
	} else if strings.HasSuffix(path, "/mj/submit/simple-change") {
		relayMode = RelayModeMidjourneyChange
	} else if strings.HasSuffix(path, "/fetch") {
		relayMode = RelayModeMidjourneyTaskFetch
	} else if strings.HasSuffix(path, "/image-seed") {
		relayMode = RelayModeMidjourneyTaskImageSeed
	} else if strings.HasSuffix(path, "/list-by-condition") {
		relayMode = RelayModeMidjourneyTaskFetchByCondition
	}
	return relayMode
}
