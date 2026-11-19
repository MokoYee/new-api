package ali

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	rootconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	relayhelper "github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	types "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAliMultipartEditsUseValidatedProviderQuantity(t *testing.T) {
	for _, model := range []string{
		"qwen-image-edit-plus", "wan2.7-image", "wan2.7-image-pro",
		"wan3.0-image", "wan2.5-i2i-preview",
	} {
		t.Run(model, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("model", model))
			require.NoError(t, writer.WriteField("n", "2"))
			require.NoError(t, writer.WriteField("parameters", `{"n":3,"prompt_extend":false}`))
			part, err := writer.CreateFormFile("image", "input.png")
			require.NoError(t, err)
			_, err = part.Write([]byte("fixture image"))
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			common.SetContextKey(c, rootconstant.ContextKeyChannelType, rootconstant.ChannelTypeAli)
			request, err := relayhelper.GetAndValidOpenAIImageRequest(c, constant.RelayModeImagesEdits)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{
				Request: request, RelayMode: constant.RelayModeImagesEdits,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: model},
			}
			convertedValue, err := (&Adaptor{}).ConvertImageRequest(c, info, *request)
			require.NoError(t, err)
			converted, ok := convertedValue.(*AliImageRequest)
			require.True(t, ok)
			require.NotNil(t, converted.Parameters.N)
			assert.Equal(t, uint(3), *converted.Parameters.N)
			require.NotNil(t, converted.Parameters.PromptExtend)
			assert.False(t, *converted.Parameters.PromptExtend)
			assert.Equal(t, uint(2), *request.N, "conversion must preserve the incoming request")
		})
	}
}

func TestConvertOpenAIRequestFiltersThinkingBudgetByUpstreamModel(t *testing.T) {
	tests := []struct {
		name          string
		requestModel  string
		upstreamModel string
		budget        string
		wantBudget    bool
		wantValue     int64
	}{
		{
			name:          "qwen",
			requestModel:  "qwen-plus",
			upstreamModel: "qwen-plus",
			budget:        "128",
			wantBudget:    true,
			wantValue:     128,
		},
		{
			name:          "qwq explicit zero",
			requestModel:  "qwq-32b",
			upstreamModel: "qwq-32b",
			budget:        "0",
			wantBudget:    true,
			wantValue:     0,
		},
		{
			name:          "unsupported upstream overrides qwen request",
			requestModel:  "qwen-plus",
			upstreamModel: "deepseek-r1",
			budget:        "128",
			wantBudget:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := &dto.GeneralOpenAIRequest{
				Model:          tt.requestModel,
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: json.RawMessage(tt.budget),
			}
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: tt.upstreamModel,
				},
			}

			convertedValue, err := (&Adaptor{}).ConvertOpenAIRequest(nil, info, request)
			require.NoError(t, err)
			converted, ok := convertedValue.(*dto.GeneralOpenAIRequest)
			require.True(t, ok)

			if tt.wantBudget {
				assert.Equal(t, tt.budget, string(converted.ThinkingBudget))
			} else {
				assert.Nil(t, converted.ThinkingBudget)
			}

			encoded, err := common.Marshal(converted)
			require.NoError(t, err)

			assert.True(t, ojson.GetBytes(encoded, "enable_thinking").Bool())
			value := ojson.GetBytes(encoded, "thinking_budget")
			assert.Equal(t, tt.wantBudget, value.Exists())
			if tt.wantBudget {
				assert.Equal(t, tt.wantValue, value.Int())
			}
		})
	}
}

func TestConvertOpenAIRequestPreservesExplicitZeroForMappedQwenModel(t *testing.T) {
	const (
		clientModel   = "customer-model"
		upstreamModel = "Qwen/Qwen3-235B-A22B-Thinking-2507"
	)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("model_mapping", `{"customer-model":"Qwen/Qwen3-235B-A22B-Thinking-2507"}`)

	request := &dto.GeneralOpenAIRequest{
		Model:          clientModel,
		EnableThinking: json.RawMessage(`true`),
		ThinkingBudget: json.RawMessage(`0`),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: clientModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: clientModel,
		},
	}

	err := relayhelper.ModelMappedHelper(c, info, request)
	require.NoError(t, err)
	assert.True(t, info.IsModelMapped)
	assert.Equal(t, upstreamModel, info.UpstreamModelName)
	assert.Equal(t, upstreamModel, request.Model)

	convertedValue, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, request)
	require.NoError(t, err)
	converted, ok := convertedValue.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	assert.Equal(t, json.RawMessage(`0`), converted.ThinkingBudget)

	encoded, err := common.Marshal(converted)
	require.NoError(t, err)

	value := ojson.GetBytes(encoded, "thinking_budget")
	assert.True(t, value.Exists())
	assert.Equal(t, int64(0), value.Int())
}

func TestMappedAliImageModelUsesUpstreamProtocol(t *testing.T) {
	for _, tc := range []struct {
		model string
		sync  bool
	}{
		{"qwen-image-3.0-pro", true},
		{"wan2.7-image", true},
		{"wan2.7-image-pro", true},
		{"wan3.0-image", true},
		{"wan3.0-image-pro", true},
		{"wanx2.1-t2i-turbo", false},
	} {
		t.Run(tc.model, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			info := &relaycommon.RelayInfo{
				RelayMode: constant.RelayModeImagesGenerations, OriginModelName: "customer-image-model",
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelBaseUrl: "https://dashscope.aliyuncs.com", UpstreamModelName: tc.model,
				},
			}
			adaptor := &Adaptor{}
			url, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			path := "text2image/image-synthesis"
			if tc.sync {
				path = "multimodal-generation/generation"
			}
			assert.Equal(t, "https://dashscope.aliyuncs.com/api/v1/services/aigc/"+path, url)
			header := http.Header{}
			require.NoError(t, adaptor.SetupRequestHeader(c, &header, info))
			assert.Equal(t, !tc.sync, header.Get("X-DashScope-Async") == "enable")
			converted, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
				Model: info.UpstreamModelName, Prompt: "poster",
			})
			require.NoError(t, err)
			assert.Equal(t, tc.sync, adaptor.IsSyncImageModel)
			encoded, err := common.Marshal(converted)
			require.NoError(t, err)
			if tc.sync {
				assert.Equal(t, "poster", gjson.GetBytes(encoded, "input.messages.0.content.0.text").String())
			} else {
				assert.Equal(t, "poster", gjson.GetBytes(encoded, "input.prompt").String())
			}
		})
	}
}

func TestAliImageGenerationConvertsOpenAIImageInputs(t *testing.T) {
	oversizedImages := make([]string, dto.MaxImageN+1)
	for i := range oversizedImages {
		oversizedImages[i] = "https://example.com/input.png"
	}
	oversizedImageJSON, err := common.Marshal(oversizedImages)
	require.NoError(t, err)
	tests := []struct {
		name          string
		model         string
		image         string
		input         string
		isSync        bool
		wantImages    []string
		wantErrStatus int
	}{
		{
			name:       "single URL for Qwen Image 3.0 Pro",
			model:      "qwen-image-3.0-pro",
			image:      `"https://example.com/input.png"`,
			isSync:     true,
			wantImages: []string{"https://example.com/input.png"},
		},
		{
			name:       "ordered URL and Base64 array for Qwen Image 3.0",
			model:      "qwen-image-3.0",
			image:      `["https://example.com/first.png","data:image/png;base64,AAAA"]`,
			isSync:     true,
			wantImages: []string{"https://example.com/first.png", "data:image/png;base64,AAAA"},
		},
		{
			name:       "ten images for Qwen Image 2.1",
			model:      "qwen-image-2.1-pro",
			image:      `["1","2","3","4","5","6","7","8","9","10"]`,
			isSync:     true,
			wantImages: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"},
		},
		{
			name:   "text-to-image keeps text-only content",
			model:  "qwen-image-3.0-pro",
			isSync: true,
		},
		{
			name:          "reject null image",
			model:         "qwen-image-3.0-pro",
			image:         `null`,
			isSync:        true,
			wantErrStatus: http.StatusBadRequest,
		},
		{
			name:          "reject empty image array",
			model:         "qwen-image-3.0-pro",
			image:         `[]`,
			isSync:        true,
			wantErrStatus: http.StatusBadRequest,
		},
		{
			name:       "upstream validates Qwen Image 3.0 image limit",
			model:      "qwen-image-3.0-pro",
			image:      `["1","2","3","4"]`,
			isSync:     true,
			wantImages: []string{"1", "2", "3", "4"},
		},
		{
			name:       "upstream validates Qwen Image 2.1 image limit",
			model:      "qwen-image-2.1-turbo",
			image:      `["1","2","3","4","5","6","7","8","9","10","11"]`,
			isSync:     true,
			wantImages: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"},
		},
		{
			name:       "upstream validates model image capability",
			model:      "future-image-model",
			image:      `"https://example.com/input.png"`,
			isSync:     true,
			wantImages: []string{"https://example.com/input.png"},
		},
		{
			name:       "async invocation preserves image content",
			model:      "wan2.7-image-pro",
			image:      `"https://example.com/input.png"`,
			wantImages: []string{"https://example.com/input.png"},
		},
		{
			name:          "reject ambiguous image and native input",
			model:         "wan2.7-image",
			image:         `"https://example.com/input.png"`,
			input:         `{"messages":[{"role":"user","content":[{"image":"https://example.com/other.png"}]}]}`,
			wantErrStatus: http.StatusBadRequest,
		},
		{
			name:          "reject malformed image object",
			model:         "wan2.7-image",
			image:         `{"url":"https://example.com/input.png"}`,
			wantErrStatus: http.StatusBadRequest,
		},
		{
			name:          "reject platform image count overflow",
			model:         "qwen-image-3.0-pro",
			image:         string(oversizedImageJSON),
			isSync:        true,
			wantErrStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tt.model},
			}
			request := dto.ImageRequest{Model: tt.model, Prompt: "edit this image"}
			if tt.image != "" {
				request.Image = json.RawMessage(tt.image)
			}
			if tt.input != "" {
				request.Extra = map[string]json.RawMessage{"input": json.RawMessage(tt.input)}
			}

			converted, err := oaiImage2AliImageRequest(info, request, tt.isSync)
			if tt.wantErrStatus != 0 {
				require.Error(t, err)
				apiErr, ok := err.(*types.NewAPIError)
				require.True(t, ok)
				assert.Equal(t, tt.wantErrStatus, apiErr.StatusCode)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, converted)
			input, ok := converted.Input.(AliImageInput)
			require.True(t, ok)
			require.Len(t, input.Messages, 1)
			assert.Equal(t, "user", input.Messages[0].Role)
			content, ok := input.Messages[0].Content.([]AliMediaContent)
			require.True(t, ok)
			if len(tt.wantImages) == 0 {
				require.Len(t, content, 1)
				assert.Equal(t, "edit this image", content[0].Text)
				assert.Empty(t, content[0].Image)
				return
			}

			require.Len(t, content, len(tt.wantImages)+1)
			for index, image := range tt.wantImages {
				assert.Equal(t, AliMediaContent{Image: image}, content[index])
			}
			assert.Equal(t, AliMediaContent{Text: "edit this image"}, content[len(content)-1])
		})
	}
}

func TestAliImageEditsConvertOpenAIImageInputs(t *testing.T) {
	for _, tc := range []struct {
		model      string
		imageCount int
		async      bool
		legacy     bool
	}{
		{"qwen-image-edit", 1, false, false},
		{"qwen-image-edit-plus", 3, false, false},
		{"qwen-image-edit-plus-2025-12-15", 4, false, false},
		{"qwen-image-edit-max", 3, false, false},
		{"qwen-image-edit-max-2026-01-16", 4, false, false},
		{"qwen-image-2.0-pro", 4, false, false},
		{"qwen-image-3.0-pro", 4, false, false},
		{"qwen-image-2.1-pro", 11, false, false},
		{"future-image-model", 5, false, false},
		{"wan2.6-image", 3, true, false},
		{"wan2.7-image", 4, true, false},
		{"wan2.7-image-pro", 4, true, false},
		{"wan2.7-image", 0, true, false},
		{"aliyun/wan2.7-image-pro", 1, true, false},
		{"wan3.0-image", 5, true, false},
		{"wan3.0-image-pro", 5, true, false},
		{"wan2.5-i2i-preview", 1, true, true},
		{"wanx2.1-imageedit", 1, true, true},
		{"aliyun/wan2.5-i2i-preview", 1, true, true},
	} {
		t.Run(fmt.Sprintf("%s/%d images", tc.model, tc.imageCount), func(t *testing.T) {
			images := make([]string, tc.imageCount)
			for i := range images {
				images[i] = fmt.Sprintf("https://example.com/input-%d.png", i)
			}
			if len(images) > 1 {
				images[1] = "data:image/png;base64,AAAA"
			}
			imageJSON, err := common.Marshal(images)
			require.NoError(t, err)
			if len(images) == 0 {
				imageJSON = nil
			} else if len(images) == 1 {
				imageJSON, err = common.Marshal(images[0])
				require.NoError(t, err)
			}
			body, err := common.Marshal(dto.ImageRequest{
				Model: "customer-image-model", Prompt: "将背景改成蓝色", Image: imageJSON,
				N: common.GetPointer(uint(1)), Size: "1024x1024", ResponseFormat: "url",
			})
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, rootconstant.ContextKeyChannelType, rootconstant.ChannelTypeAli)
			c.Set("model_mapping", fmt.Sprintf(`{"customer-image-model":%q}`, tc.model))
			request, err := relayhelper.GetAndValidOpenAIImageRequest(c, constant.RelayModeImagesEdits)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{
				RelayMode: constant.RelayModeImagesEdits, OriginModelName: request.Model,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: rootconstant.ChannelTypeAli, ChannelBaseUrl: "https://dashscope.aliyuncs.com",
					UpstreamModelName: request.Model,
				},
			}
			// 覆盖模型映射后的真实编辑入口，防止转换函数的单测遗漏端点回归。
			require.NoError(t, relayhelper.ModelMappedHelper(c, info, request))
			adaptor := &Adaptor{}
			converted, err := adaptor.ConvertImageRequest(c, info, *request)
			require.NoError(t, err)
			assert.Equal(t, !tc.async, adaptor.IsSyncImageModel)
			url, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			path := "multimodal-generation/generation"
			if tc.legacy {
				path = "image2image/image-synthesis"
			} else if tc.async {
				path = "image-generation/generation"
			}
			assert.Equal(t, "https://dashscope.aliyuncs.com/api/v1/services/aigc/"+path, url)
			header := http.Header{}
			require.NoError(t, adaptor.SetupRequestHeader(c, &header, info))
			assert.Equal(t, "application/json", header.Get("Content-Type"))
			assert.Equal(t, tc.async, header.Get("X-DashScope-Async") == "enable")
			encoded, err := common.Marshal(converted)
			require.NoError(t, err)
			assert.Equal(t, tc.model, gjson.GetBytes(encoded, "model").String())
			assert.Equal(t, int64(1), gjson.GetBytes(encoded, "parameters.n").Int())
			assert.Equal(t, "1024*1024", gjson.GetBytes(encoded, "parameters.size").String())
			assert.Equal(t, "url", gjson.GetBytes(encoded, "response_format").String())
			if tc.legacy {
				assert.Equal(t, request.Prompt, gjson.GetBytes(encoded, "input.prompt").String())
				assert.Equal(t, images[0], gjson.GetBytes(encoded, "input.images.0").String())
				assert.False(t, gjson.GetBytes(encoded, "input.messages").Exists())
				return
			}
			content := gjson.GetBytes(encoded, "input.messages.0.content").Array()
			require.Len(t, content, len(images)+1)
			for i, image := range images {
				assert.Equal(t, image, content[i].Get("image").String())
			}
			assert.Equal(t, request.Prompt, content[len(images)].Get("text").String())
		})
	}
}

func TestAliImageCountMatchesLegacyReservation(t *testing.T) {
	saved := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"z-image":0.04}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(saved)) })
	for _, tc := range []struct {
		name, body string
		count      int
		multiplier float64
	}{
		{"provider override", `{"model":"z-image","n":2,"parameters":{"n":4}}`, 4, 1},
		{"empty parameters inherit top-level", `{"model":"z-image","n":2,"parameters":{}}`, 2, 1},
		{"null count inherits top-level", `{"model":"z-image","n":2,"parameters":{"n":null}}`, 2, 1},
		{"default count", `{"model":"z-image"}`, 1, 1},
		{"prompt extension", `{"model":"z-image","parameters":{"n":3,"prompt_extend":true}}`, 3, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, rootconstant.ContextKeyChannelType, rootconstant.ChannelTypeAli)
			request, err := relayhelper.GetAndValidOpenAIImageRequest(c, constant.RelayModeImagesGenerations)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{Request: request, OriginModelName: request.Model, UserGroup: "default", UsingGroup: "default"}
			price, err := relayhelper.ModelPriceHelper(c, info, 0, request.GetTokenCountMeta())
			require.NoError(t, err)
			assert.Equal(t, common.QuotaFromFloat(0.04*float64(tc.count)*tc.multiplier*common.QuotaPerUnit), price.QuotaToPreConsume)
			info.ChannelMeta = &relaycommon.ChannelMeta{ChannelType: rootconstant.ChannelTypeAli, UpstreamModelName: request.Model}
			converted, err := oaiImage2AliImageRequest(info, *request, true)
			require.NoError(t, err)
			encoded, err := common.Marshal(converted)
			require.NoError(t, err)
			assert.Equal(t, int64(tc.count), gjson.GetBytes(encoded, "parameters.n").Int())
		})
	}
}

// Claude clients reach DashScope two ways: models on the Anthropic-compatible
// list keep Claude Messages and get the cc_entrypoint marker block (block
// form verified live 2026-10-05; a plain string system did not search) and
// the agent billing key; other models are converted to compatible-mode Chat,
// where hosted web search becomes enable_search / search_options and a forced
// search is billed as one turbo call.
func TestConvertClaudeRequestWebSearch(t *testing.T) {
	t.Setenv(aliAnthropicMessagesModelsEnv, defaultAliAnthropicMessagesModels)
	const (
		chatModel      = "llama-4-scout"
		anthropicModel = "qwen3.8-flash"
		marker         = `{"type":"text","text":"x-anthropic-billing-header: cc_entrypoint=cli;"}`
		messages       = `"messages":[{"role":"user","content":"Weather?"}]`
		searchTool     = `{"type":"web_search_20250305","name":"web_search"}`
		forcedChoice   = `"tool_choice":{"type":"tool","name":"web_search"},`
	)
	domains := make([]string, 26)
	for i := range domains {
		domains[i] = fmt.Sprintf("d%d.example", i)
	}
	tooManyDomains, err := common.Marshal(domains)
	require.NoError(t, err)

	tests := []struct {
		name      string
		model     string
		body      string            // Claude request fields after model and max_tokens
		want      map[string]string // gjson path -> raw JSON; "" means absent
		wantCodes []string
		noCodes   []string
		wantTurbo int
	}{
		{
			name:  "auto search on Chat",
			model: chatModel,
			body:  messages + `,"tools":[` + searchTool + `]`,
			want:  map[string]string{"enable_search": "true", "search_options": "", "tool_choice": "", "web_search_options": ""},
		},
		{
			name:      "forced search on Chat",
			model:     chatModel,
			body:      forcedChoice + messages + `,"tools":[` + searchTool + `]`,
			want:      map[string]string{"enable_search": "true", "search_options": `{"forced_search":true}`, "tool_choice": "", "web_search_options": ""},
			wantTurbo: 1,
		},
		{
			name:    "allowed domains become assigned_site_list",
			model:   chatModel,
			body:    messages + `,"tools":[{"type":"web_search_20250305","name":"web_search","allowed_domains":["a.example","b.example"]}]`,
			want:    map[string]string{"search_options": `{"assigned_site_list":["a.example","b.example"]}`},
			noCodes: []string{"unsupported_domain_filter"},
		},
		{
			name:      "more than 25 allowed domains are dropped",
			model:     chatModel,
			body:      messages + `,"tools":[{"type":"web_search_20250305","name":"web_search","allowed_domains":` + string(tooManyDomains) + `}]`,
			want:      map[string]string{"enable_search": "true", "search_options": ""},
			wantCodes: []string{"unsupported_domain_filter"},
		},
		{
			name:      "search limits and excluded domains are semantic loss",
			model:     chatModel,
			body:      messages + `,"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":2,"blocked_domains":["a.example"]}]`,
			want:      map[string]string{"enable_search": "true"},
			wantCodes: []string{"unsupported_search_limit", "unsupported_domain_filter"},
		},
		{
			name:      "user location is presentation loss",
			model:     chatModel,
			body:      messages + `,"tools":[{"type":"web_search_20250305","name":"web_search","user_location":{"type":"approximate","city":"Paris"}}]`,
			want:      map[string]string{"enable_search": "true", "search_options": ""},
			wantCodes: []string{"unsupported_search_tuning"},
		},
		{
			name:  "marker without system",
			model: anthropicModel,
			body:  messages + `,"tools":[` + searchTool + `]`,
			want:  map[string]string{"system": `[` + marker + `]`},
		},
		{
			name:  "marker before string system",
			model: anthropicModel,
			body:  `"system":"Be brief.",` + messages + `,"tools":[` + searchTool + `]`,
			want:  map[string]string{"system": `[` + marker + `,{"type":"text","text":"Be brief."}]`},
		},
		{
			name:  "marker before array system",
			model: anthropicModel,
			body:  `"system":[{"type":"text","text":"Be brief."}],` + messages + `,"tools":[` + searchTool + `]`,
			want:  map[string]string{"system": `[` + marker + `,{"type":"text","text":"Be brief."}]`},
		},
		{
			name:  "marker for empty array system",
			model: anthropicModel,
			body:  `"system":[],` + messages + `,"tools":[` + searchTool + `]`,
			want:  map[string]string{"system": `[` + marker + `]`},
		},
		{
			name:  "marker already sent by the client",
			model: anthropicModel,
			body:  `"system":"x-anthropic-billing-header: cc_version=2.1; cc_entrypoint=cli;",` + messages + `,"tools":[` + searchTool + `]`,
			want:  map[string]string{"system": `"x-anthropic-billing-header: cc_version=2.1; cc_entrypoint=cli;"`},
		},
		{
			name:  "no marker without a search tool",
			model: anthropicModel,
			body:  `"system":"Be brief.",` + messages + `,"tools":[{"name":"f","input_schema":{"type":"object"}}]`,
			want:  map[string]string{"system": `"Be brief."`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{
				RelayFormat:     types.RelayFormatClaude,
				OriginModelName: tt.model,
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: tt.model},
			}
			adaptor := &Adaptor{}
			adaptor.Init(info)
			var request dto.ClaudeRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"model":"`+tt.model+`","max_tokens":64,`+tt.body+`}`, &request))
			var converted any
			for range 2 { // converting the same request twice adds one marker
				converted, err = adaptor.ConvertClaudeRequest(c, info, &request)
				require.NoError(t, err)
			}
			wire, err := common.Marshal(converted)
			require.NoError(t, err)
			for path, want := range tt.want {
				value := ojson.GetBytes(wire, path)
				if want == "" {
					assert.False(t, value.Exists(), "%s in %s", path, wire)
					continue
				}
				assert.JSONEq(t, want, value.Raw, path)
			}
			var codes []string
			for _, diagnostic := range info.ConversionDiagnostics() {
				codes = append(codes, diagnostic.Code)
			}
			for _, code := range tt.wantCodes {
				assert.Contains(t, codes, code)
			}
			for _, code := range tt.noCodes {
				assert.NotContains(t, codes, code)
			}
			turbo := 0
			if info.ResponsesUsageInfo != nil && info.ResponsesUsageInfo.BuiltInTools[aliSearchTurboKey] != nil {
				turbo = info.ResponsesUsageInfo.BuiltInTools[aliSearchTurboKey].CallCount
			}
			assert.Equal(t, tt.wantTurbo, turbo)
			wantKey := ""
			if tt.model == anthropicModel {
				wantKey = aliSearchAgentKey
			}
			assert.Equal(t, wantKey, info.WebSearchBillingKey)
		})
	}
}

// DashScope Responses bills web search like the agent strategy and reports
// the count in usage.x_tools; it replaces the web_search_call items counted
// under the protocol keys.
func TestAliResponsesWebSearchUsage(t *testing.T) {
	for _, raw := range []string{
		`{"status":"completed","usage":{"x_tools":{"web_search":{"count":2}}}}`,
		`{"type":"response.completed","response":{"usage":{"x_tools":{"web_search":{"count":2}}}}}`,
	} {
		info := &relaycommon.RelayInfo{
			RelayMode:   constant.RelayModeResponses,
			RelayFormat: types.RelayFormatOpenAIResponses,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://dashscope.invalid"},
		}
		adaptor := &Adaptor{}
		adaptor.Init(info)
		url, err := adaptor.GetRequestURL(info)
		require.NoError(t, err)
		assert.Equal(t, "https://dashscope.invalid/compatible-mode/v1/responses", url)

		info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		info.ApplyVendorToolUsage([]byte(raw))
		counts := map[string]int{}
		for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
			counts[name] = tool.CallCount
		}
		assert.Equal(t, map[string]int{aliSearchAgentKey: 2, dto.BuildInToolWebSearch: 0, dto.BuildInToolWebSearchPreview: 0}, counts, raw)
	}
}

// Bailian multimodal embedding models are served only by the native
// multimodal-embedding endpoint, which takes input.contents; text embedding
// models keep compatible mode and the OpenAI body.
func TestEmbeddingRequestByModel(t *testing.T) {
	const (
		base       = "https://dashscope.invalid"
		nativePath = "/api/v1/services/embeddings/multimodal-embedding/multimodal-embedding"
	)
	tests := []struct {
		model    string
		request  string // OpenAI embedding request fields after model
		wantPath string
		wantBody string // "" means a conversion error
	}{
		{
			model:    "qwen3-vl-embedding",
			request:  `"input":"a cat"`,
			wantPath: nativePath,
			wantBody: `{"model":"qwen3-vl-embedding","input":{"contents":[{"text":"a cat"}]}}`,
		},
		{
			model:    "tongyi-embedding-vision-plus-2026-03-06",
			request:  `"input":["a cat","a dog"],"dimensions":1024`,
			wantPath: nativePath,
			wantBody: `{"model":"tongyi-embedding-vision-plus-2026-03-06","input":{"contents":[{"text":"a cat"},{"text":"a dog"}]},"parameters":{"dimension":1024}}`,
		},
		{
			model: "multimodal-embedding-v1",
			request: `"input":[{"type":"text","text":"a cat"},` +
				`{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}},` +
				`{"type":"video_url","video_url":{"url":"https://example.com/cat.mp4"}}]`,
			wantPath: nativePath,
			wantBody: `{"model":"multimodal-embedding-v1","input":{"contents":[{"text":"a cat"},` +
				`{"image":"data:image/png;base64,iVBORw0KGgo="},{"video":"https://example.com/cat.mp4"}]}}`,
		},
		{
			model:    "qwen3-vl-embedding",
			request:  `"input":[{"type":"image_url","image_url":{"url":""}}]`,
			wantPath: nativePath,
		},
		{
			model:    "text-embedding-v4",
			request:  `"input":"a cat","dimensions":1024`,
			wantPath: "/compatible-mode/v1/embeddings",
			wantBody: `{"model":"text-embedding-v4","input":"a cat","dimensions":1024}`,
		},
	}
	for _, tt := range tests {
		info := &relaycommon.RelayInfo{
			RelayMode:   constant.RelayModeEmbeddings,
			RelayFormat: types.RelayFormatEmbedding,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: base, UpstreamModelName: tt.model},
		}
		url, err := (&Adaptor{}).GetRequestURL(info)
		require.NoError(t, err, tt.request)
		assert.Equal(t, base+tt.wantPath, url, tt.request)

		var request dto.EmbeddingRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"model":"`+tt.model+`",`+tt.request+`}`, &request))
		converted, err := (&Adaptor{}).ConvertEmbeddingRequest(nil, info, request)
		if tt.wantBody == "" {
			assert.Error(t, err, tt.request)
			continue
		}
		require.NoError(t, err, tt.request)
		wire, err := common.Marshal(converted)
		require.NoError(t, err)
		assert.JSONEq(t, tt.wantBody, string(wire), tt.request)
	}
}

// The native response becomes an OpenAI embedding list. prompt_tokens is all
// billable input and image_tokens its visual part, priced at the image ratio;
// output_tokens is not priced and never billed. A response without usage
// bills the request estimate.
func TestMultimodalEmbeddingResponse(t *testing.T) {
	tests := []struct {
		name      string
		model     string
		body      string
		estimate  int
		wantData  []dto.EmbeddingResponseItem
		wantUsage *dto.Usage // nil means an upstream error
	}{
		{
			name:  "visual tokens reported apart",
			model: "qwen3-vl-embedding",
			body: `{"output":{"embeddings":[{"index":0,"embedding":[0.1,-0.2],"type":"text"},{"index":1,"embedding":[0.3,0.4],"type":"image"}]},` +
				`"usage":{"input_tokens":43,"image_tokens":1247,"total_tokens":1290},"request_id":"r1"}`,
			wantData: []dto.EmbeddingResponseItem{
				{Object: "embedding", Index: 0, Embedding: []float64{0.1, -0.2}},
				{Object: "embedding", Index: 1, Embedding: []float64{0.3, 0.4}},
			},
			wantUsage: &dto.Usage{PromptTokens: 1290, TotalTokens: 1290,
				PromptTokensDetails: dto.InputTokenDetails{TextTokens: 43, ImageTokens: 1247}},
		},
		{
			name:  "input_tokens split in input_tokens_details",
			model: "tongyi-embedding-vision-plus",
			body: `{"output":{"embeddings":[{"index":0,"embedding":[0.5],"type":"fused"}]},` +
				`"usage":{"input_tokens":903,"input_tokens_details":{"image_tokens":896,"text_tokens":7},"output_tokens":3,"total_tokens":906},"request_id":"r2"}`,
			wantData: []dto.EmbeddingResponseItem{{Object: "embedding", Index: 0, Embedding: []float64{0.5}}},
			wantUsage: &dto.Usage{PromptTokens: 903, TotalTokens: 903,
				PromptTokensDetails: dto.InputTokenDetails{TextTokens: 7, ImageTokens: 896}},
		},
		{
			name:      "no usage bills the estimate",
			model:     "qwen3-vl-embedding",
			body:      `{"output":{"embeddings":[{"index":0,"embedding":[0.5],"type":"text"}]},"request_id":"r3"}`,
			estimate:  12,
			wantData:  []dto.EmbeddingResponseItem{{Object: "embedding", Index: 0, Embedding: []float64{0.5}}},
			wantUsage: &dto.Usage{PromptTokens: 12, TotalTokens: 12},
		},
		{
			name:  "error code in a 200 body",
			model: "qwen3-vl-embedding",
			body:  `{"code":"InvalidParameter","message":"The input is invalid.","request_id":"r4"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			info := &relaycommon.RelayInfo{
				RelayMode:   constant.RelayModeEmbeddings,
				RelayFormat: types.RelayFormatEmbedding,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tt.model},
			}
			info.SetEstimatePromptTokens(tt.estimate)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tt.body))}

			usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
			if tt.wantUsage == nil {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
				assert.Equal(t, "InvalidParameter", string(apiErr.GetErrorCode()))
				assert.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, tt.wantUsage, usage)

			var got dto.EmbeddingResponse
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &got))
			assert.Equal(t, dto.EmbeddingResponse{Object: "list", Data: tt.wantData, Model: tt.model, Usage: *tt.wantUsage}, got)
		})
	}
}
