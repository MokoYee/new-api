package ali

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// ---------- request conversion ----------

func convertQwenTTSRequest(info *relaycommon.RelayInfo, req dto.AudioRequest) (io.Reader, error) {
	input := map[string]any{
		"text":          req.Input,
		"voice":         req.Voice,
		"language_type": "Auto",
	}
	if req.ResponseFormat != "" {
		input["response_format"] = req.ResponseFormat
	}
	if req.Speed != nil {
		input["speed"] = *req.Speed
	}
	payload := map[string]any{
		"model": info.OriginModelName,
		"input": input,
	}
	return marshalReader(payload)
}

func convertMiniMaxTTSRequest(info *relaycommon.RelayInfo, req dto.AudioRequest) (io.Reader, error) {
	format := "mp3"
	if req.ResponseFormat != "" {
		format = req.ResponseFormat
	}
	input := map[string]any{
		"text": req.Input,
		"voice_setting": map[string]any{
			"voice_id": req.Voice,
		},
		"audio_setting": map[string]any{
			"sample_rate": 32000,
			"bitrate":     128000,
			"format":      format,
			"channel":     1,
		},
		"output_format": "url",
	}
	if req.Speed != nil {
		input["voice_setting"].(map[string]any)["speed"] = *req.Speed
	}

	if len(req.Metadata) > 0 {
		if err := json.Unmarshal(req.Metadata, &input); err != nil {
			return nil, fmt.Errorf("error unmarshalling metadata to minimax input: %w", err)
		}
	}

	payload := map[string]any{
		"model": info.OriginModelName,
		"input": input,
	}
	return marshalReader(payload)
}

func marshalReader(v any) (io.Reader, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("error marshalling ali TTS request: %w", err)
	}
	return bytes.NewReader(data), nil
}

// ---------- response types ----------

type aliTTSResponse struct {
	Output    aliTTSOutput `json:"output"`
	Usage     aliTTSUsage  `json:"usage"`
	RequestID string       `json:"request_id"`
	Code      string       `json:"code,omitempty"`
	Message   string       `json:"message,omitempty"`
}

type aliTTSOutput struct {
	Audio        aliTTSAudio `json:"audio"`
	FinishReason string      `json:"finish_reason"`
}

type aliTTSAudio struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Data      string `json:"data"`
	ExpiresAt int64  `json:"expires_at"`
}

type aliTTSUsage struct {
	Characters int `json:"characters"`
}

// bailian wraps MiniMax TTS in: output.data.audio, output.base_resp.status_code
type aliMiniMaxTTSResponse struct {
	Output    aliMiniMaxOutput `json:"output"`
	Usage     aliTTSUsage      `json:"usage"`
	RequestID string           `json:"request_id"`
}

type aliMiniMaxOutput struct {
	Data      aliMiniMaxData  `json:"data"`
	BaseResp  aliMiniMaxBase  `json:"base_resp"`
	ExtraInfo aliMiniMaxExtra `json:"extra_info,omitempty"`
}

type aliMiniMaxData struct {
	Audio  string `json:"audio"`
	Status int    `json:"status"`
}

type aliMiniMaxBase struct {
	StatusCode int64  `json:"status_code"`
	StatusMsg  string `json:"status_msg"`
}

type aliMiniMaxExtra struct {
	UsageCharacters int64 `json:"usage_characters"`
}

// ---------- response handling ----------
// All handlers return (err, usage) to match existing ali adaptor convention.

func handleAliTTSResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.Usage) {
	body, readErr := io.ReadAll(resp.Body)
	defer resp.Body.Close()
	if readErr != nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("failed to read ali TTS response: %w", readErr),
			types.ErrorCodeReadResponseBodyFailed,
			http.StatusInternalServerError,
		), nil
	}

	model := info.OriginModelName
	if strings.HasPrefix(model, "MiniMax/speech-") {
		return handleMiniMaxTTSResponse(c, body, info)
	}
	return handleQwenTTSResponse(c, body, info)
}

func handleQwenTTSResponse(c *gin.Context, body []byte, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.Usage) {
	var ttsResp aliTTSResponse
	if unmarshalErr := json.Unmarshal(body, &ttsResp); unmarshalErr != nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("failed to unmarshal ali TTS response: %w", unmarshalErr),
			types.ErrorCodeBadResponseBody,
			http.StatusInternalServerError,
		), nil
	}

	if ttsResp.Code != "" && ttsResp.Code != "Success" {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("ali TTS error: %s - %s", ttsResp.Code, ttsResp.Message),
			types.ErrorCodeBadResponse,
			http.StatusBadRequest,
		), nil
	}

	audioURL := ttsResp.Output.Audio.URL
	if audioURL == "" {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("no audio URL in ali TTS response"),
			types.ErrorCodeBadResponse,
			http.StatusBadRequest,
		), nil
	}

	c.Redirect(http.StatusFound, audioURL)

	return nil, &dto.Usage{
		PromptTokens:     info.GetEstimatePromptTokens(),
		CompletionTokens: 0,
		TotalTokens:      ttsResp.Usage.Characters,
	}
}

func handleMiniMaxTTSResponse(c *gin.Context, body []byte, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.Usage) {
	var mmResp aliMiniMaxTTSResponse
	if unmarshalErr := json.Unmarshal(body, &mmResp); unmarshalErr != nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("failed to unmarshal ali MiniMax TTS response: %w", unmarshalErr),
			types.ErrorCodeBadResponseBody,
			http.StatusInternalServerError,
		), nil
	}

	if mmResp.Output.BaseResp.StatusCode != 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("ali MiniMax TTS error: %d - %s", mmResp.Output.BaseResp.StatusCode, mmResp.Output.BaseResp.StatusMsg),
			types.ErrorCodeBadResponse,
			http.StatusBadRequest,
		), nil
	}

	audio := mmResp.Output.Data.Audio
	if audio == "" {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("no audio data in ali MiniMax TTS response"),
			types.ErrorCodeBadResponse,
			http.StatusBadRequest,
		), nil
	}

	if strings.HasPrefix(audio, "http") {
		c.Redirect(http.StatusFound, audio)
	} else {
		c.Data(http.StatusOK, "audio/mpeg", []byte(audio))
	}

	return nil, &dto.Usage{
		PromptTokens:     info.GetEstimatePromptTokens(),
		CompletionTokens: 0,
		TotalTokens:      int(mmResp.Output.ExtraInfo.UsageCharacters),
	}
}
