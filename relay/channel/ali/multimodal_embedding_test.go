package ali

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestQwen3VLEmbeddingUsesNativeEndpoint(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		RelayMode: constant.RelayModeEmbeddings,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "qwen3-vl-embedding",
			ChannelBaseUrl:    "https://dashscope.aliyuncs.com",
		},
	}

	url, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://dashscope.aliyuncs.com/api/v1/services/embeddings/multimodal-embedding/multimodal-embedding", url)
}

func TestConvertQwen3VLEmbeddingRequest(t *testing.T) {
	dimension := 1024
	enableFusion := true
	fps := 0.5
	instruct := "Represent this content for retrieval."
	outputType := "dense"
	request := dto.EmbeddingRequest{
		Model: "qwen3-vl-embedding",
		Input: map[string]any{
			"contents": []any{
				"一只猫",
				map[string]any{"text": "猫在窗边"},
				map[string]any{"image": "https://example.com/cat.png"},
				map[string]any{"video": "https://example.com/cat.mp4"},
			},
		},
		Parameters: &dto.EmbeddingParameters{
			Dimension:    &dimension,
			EnableFusion: &enableFusion,
			FPS:          &fps,
			Instruct:     &instruct,
			OutputType:   &outputType,
		},
	}

	converted, err := convertAliMultimodalEmbeddingRequest(request, "qwen3-vl-embedding")
	require.NoError(t, err)
	assert.Equal(t, "qwen3-vl-embedding", converted.Model)
	assert.Len(t, converted.Input.Contents, 4)
	require.NotNil(t, converted.Parameters)
	assert.Equal(t, dimension, *converted.Parameters.Dimension)
	assert.True(t, *converted.Parameters.EnableFusion)
	assert.Equal(t, fps, *converted.Parameters.FPS)
	assert.Equal(t, instruct, *converted.Parameters.Instruct)
	assert.Equal(t, outputType, *converted.Parameters.OutputType)
	assert.Equal(t, "一只猫", converted.Input.Contents[0].Text)
	assert.Equal(t, "猫在窗边", converted.Input.Contents[1].Text)
	assert.Equal(t, "https://example.com/cat.png", converted.Input.Contents[2].Image)
	assert.Equal(t, "https://example.com/cat.mp4", converted.Input.Contents[3].Video)
	assert.Equal(t, []string{"一只猫", "猫在窗边"}, request.ParseInput())
}

func TestQwen3VLEmbeddingRejectsUnsupportedMultiImages(t *testing.T) {
	_, err := parseAliMultimodalEmbeddingContents(map[string]any{
		"contents": []any{map[string]any{"multi_images": []any{"https://example.com/1.png"}}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "multi_images")
}

func TestQwen3VLEmbeddingContentLimits(t *testing.T) {
	image := map[string]any{"image": "https://example.com/image.png"}
	video := map[string]any{"video": "https://example.com/video.mp4"}

	_, err := parseAliMultimodalEmbeddingContents(map[string]any{
		"contents": []any{image, image, image, image, image, image, image, image, image, image, image},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most 10 images")

	contents := []any{image, image, image, image, image, image, image, image, image, image}
	contents = append(contents, video)
	parsed, err := parseAliMultimodalEmbeddingContents(map[string]any{"contents": contents})
	require.NoError(t, err)
	assert.Len(t, parsed, 11)

	contents = []any{video, video}
	_, err = parseAliMultimodalEmbeddingContents(map[string]any{"contents": contents})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most 1 video")

	contents = make([]any, 0, 21)
	for range 20 {
		contents = append(contents, "text")
	}
	parsed, err = parseAliMultimodalEmbeddingContents(map[string]any{"contents": contents})
	require.NoError(t, err)
	assert.Len(t, parsed, 20)
	contents = append(contents, "text")
	_, err = parseAliMultimodalEmbeddingContents(map[string]any{"contents": contents})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most 20 input contents")

	textInputs := make([]string, 20)
	for i := range textInputs {
		textInputs[i] = "text"
	}
	parsed, err = parseAliMultimodalEmbeddingContents(textInputs)
	require.NoError(t, err)
	assert.Len(t, parsed, 20)
	textInputs = append(textInputs, "text")
	_, err = parseAliMultimodalEmbeddingContents(textInputs)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most 20 input contents")

	_, err = parseAliMultimodalEmbeddingContents([]string{"valid", ""})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "input[1] must not be empty")
}

func TestAliMultimodalEmbeddingHandlerConvertsResponseAndUsage(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "qwen3-vl-embedding"}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(`{
          "output": {"embeddings": [
            {"index": 0, "type": "text", "embedding": [0.1, 0.2]},
            {"index": 1, "type": "vl", "embedding": [0.3, 0.4]}
          ]},
          "usage": {"input_tokens": 12, "image_tokens": 34, "total_tokens": 46},
          "request_id": "req-test"
        }`)),
	}

	usage, apiErr := aliMultimodalEmbeddingHandler(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 46, usage.PromptTokens)
	assert.Equal(t, 46, usage.TotalTokens)
	assert.Equal(t, 12, usage.PromptTokensDetails.TextTokens)
	assert.Equal(t, 34, usage.PromptTokensDetails.ImageTokens)

	assert.Equal(t, "list", gjson.Get(recorder.Body.String(), "object").String())
	assert.Equal(t, "qwen3-vl-embedding", gjson.Get(recorder.Body.String(), "model").String())
	assert.Equal(t, 2, len(gjson.Get(recorder.Body.String(), "data").Array()))
	assert.Equal(t, 46, int(gjson.Get(recorder.Body.String(), "usage.total_tokens").Int()))
}

func TestAliMultimodalEmbeddingUsageDefaultsTotalTokens(t *testing.T) {
	inputTokens, imageTokens := 10, 20
	usage, err := aliMultimodalEmbeddingUsageToOpenAI(aliMultimodalEmbeddingUsage{
		InputTokens: &inputTokens,
		ImageTokens: &imageTokens,
	})
	require.NoError(t, err)
	assert.Equal(t, 30, usage.PromptTokens)
	assert.Equal(t, 30, usage.TotalTokens)

	encoded, err := common.Marshal(usage)
	require.NoError(t, err)
	assert.Equal(t, int64(30), gjson.GetBytes(encoded, "prompt_tokens").Int())
}

func TestAliMultimodalEmbeddingUsageRejectsInvalidCounts(t *testing.T) {
	inputTokens, imageTokens, total := 10, 20, 31
	for _, tc := range []struct {
		name  string
		usage aliMultimodalEmbeddingUsage
	}{
		{name: "missing text count", usage: aliMultimodalEmbeddingUsage{ImageTokens: &imageTokens}},
		{name: "missing image count", usage: aliMultimodalEmbeddingUsage{InputTokens: &inputTokens}},
		{name: "negative text count", usage: aliMultimodalEmbeddingUsage{InputTokens: common.GetPointer(-1), ImageTokens: &imageTokens}},
		{name: "negative image count", usage: aliMultimodalEmbeddingUsage{InputTokens: &inputTokens, ImageTokens: common.GetPointer(-1)}},
		{name: "inconsistent total", usage: aliMultimodalEmbeddingUsage{InputTokens: &inputTokens, ImageTokens: &imageTokens, TotalTokens: &total}},
		{name: "sum overflow", usage: aliMultimodalEmbeddingUsage{InputTokens: common.GetPointer(int(^uint(0) >> 1)), ImageTokens: common.GetPointer(1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := aliMultimodalEmbeddingUsageToOpenAI(tc.usage)
			require.Error(t, err)
		})
	}
}
