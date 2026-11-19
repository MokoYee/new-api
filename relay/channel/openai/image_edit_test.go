package openai

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConvertImageEditRequestMultipart 验证预解析和请求体重放都保留表单字段、图片及可选标注文件。
func TestConvertImageEditRequestMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newMultipartContext := func(t *testing.T, prompt string, withMarkup bool) *gin.Context {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("model", "gpt-image-1"))
		require.NoError(t, writer.WriteField("prompt", prompt))
		require.NoError(t, writer.WriteField("stream", "true"))
		require.NoError(t, writer.WriteField("partial_images", "3"))
		part, err := writer.CreateFormFile("image", "input.png")
		require.NoError(t, err)
		_, err = part.Write([]byte("fake image"))
		require.NoError(t, err)
		if withMarkup {
			require.NoError(t, writer.WriteField("output_format", "svg"))
			require.NoError(t, writer.WriteField("complexity", "low"))
			for _, name := range []string{"mask", "markup"} {
				part, err := writer.CreateFormFile(name, name+".png")
				require.NoError(t, err)
				_, err = part.Write([]byte("fake " + name))
				require.NoError(t, err)
			}
		}
		require.NoError(t, writer.Close())

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return c
	}

	convertAndReplay := func(t *testing.T, c *gin.Context, prompt string, withMarkup bool) {
		info := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeImagesEdits,
		}
		request := dto.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: prompt,
			Stream: common.GetPointer(true),
		}

		converted, err := (&Adaptor{}).ConvertImageRequest(c, info, request)
		require.NoError(t, err)
		convertedBody, ok := converted.(*bytes.Buffer)
		require.True(t, ok)

		replayedRequest := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(convertedBody.Bytes()))
		replayedRequest.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		require.NoError(t, replayedRequest.ParseMultipartForm(32<<20))

		require.Equal(t, "gpt-image-1", replayedRequest.PostForm.Get("model"))
		require.Equal(t, prompt, replayedRequest.PostForm.Get("prompt"))
		require.Equal(t, "true", replayedRequest.PostForm.Get("stream"))
		require.Equal(t, "3", replayedRequest.PostForm.Get("partial_images"))
		require.Len(t, replayedRequest.MultipartForm.File["image"], 1)
		if !withMarkup {
			assert.Empty(t, replayedRequest.PostForm.Get("complexity"))
			assert.Empty(t, replayedRequest.MultipartForm.File["mask"])
			assert.Empty(t, replayedRequest.MultipartForm.File["markup"])
		} else {
			require.Equal(t, "low", replayedRequest.PostForm.Get("complexity"))
			require.Len(t, replayedRequest.MultipartForm.File["mask"], 1)
			require.Len(t, replayedRequest.MultipartForm.File["markup"], 1)
		}

		file, err := replayedRequest.MultipartForm.File["image"][0].Open()
		require.NoError(t, err)
		defer file.Close()
		fileBytes, err := io.ReadAll(file)
		require.NoError(t, err)
		require.Equal(t, []byte("fake image"), fileBytes)

		if !withMarkup {
			return
		}
		assert.Equal(t, "svg", replayedRequest.PostForm.Get("output_format"))
		assert.Equal(t, "low", replayedRequest.PostForm.Get("complexity"))
		for _, name := range []string{"mask", "markup"} {
			files := replayedRequest.MultipartForm.File[name]
			require.Len(t, files, 1)
			assert.Equal(t, name+".png", files[0].Filename)
			assert.Equal(t, "image/png", files[0].Header.Get("Content-Type"))
			file, err := files[0].Open()
			require.NoError(t, err)
			contents, readErr := io.ReadAll(file)
			closeErr := file.Close()
			require.NoError(t, readErr)
			require.NoError(t, closeErr)
			assert.Equal(t, []byte("fake "+name), contents)
		}
	}

	for _, withMarkup := range []bool{false, true} {
		t.Run("with pre-parsed form", func(t *testing.T) {
			prompt := "edit this image"
			c := newMultipartContext(t, prompt, withMarkup)
			require.NoError(t, c.Request.ParseMultipartForm(32<<20))

			convertAndReplay(t, c, prompt, withMarkup)
		})

		t.Run("re-parses reusable body when form is missing", func(t *testing.T) {
			prompt := "edit without pre-parsed form"
			c := newMultipartContext(t, prompt, withMarkup)

			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			c.Request.Body = io.NopCloser(storage)
			c.Request.MultipartForm = nil
			c.Request.PostForm = nil

			convertAndReplay(t, c, prompt, withMarkup)
		})
	}
}

// TestConvertImageRequestGPTImage26JSON 验证新增参数经过入口校验和上游转换后不丢失，旧请求不注入新字段。
func TestConvertImageRequestGPTImage26JSON(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "svg",
			body: `{"model":"gpt-image-2.6-flare","prompt":"p","n":1,"output_format":"svg","complexity":"low","markup":{"image_url":"https://example.com/overlay.png"},"svg":{"model":"gpt-5.4-mini"}}`,
		},
		{
			name: "gif",
			body: `{"model":"gpt-image-2.6-sunburst","prompt":"p","n":1,"output_format":"gif","frame_count":2,"frame_duration_ms":0}`,
		},
		{
			name: "explicit zero values",
			body: `{"model":"gpt-image-2.6-flare","prompt":"p","n":1,"frame_count":0,"frame_duration_ms":0}`,
		},
		{
			name: "legacy request without extensions",
			body: `{"model":"gpt-image-2","prompt":"p","n":1,"output_format":"png"}`,
		},
	} {
		for _, mode := range []int{relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits} {
			path := "/v1/images/generations"
			if mode == relayconstant.RelayModeImagesEdits {
				path = "/v1/images/edits"
			}
			t.Run(tc.name+path, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(tc.body))
				c.Request.Header.Set("Content-Type", "application/json")
				request, err := helper.GetAndValidOpenAIImageRequest(c, mode)
				require.NoError(t, err)

				converted, err := (&Adaptor{}).ConvertImageRequest(c, &relaycommon.RelayInfo{RelayMode: mode}, *request)
				require.NoError(t, err)
				encoded, err := common.Marshal(converted)
				require.NoError(t, err)
				assert.JSONEq(t, tc.body, string(encoded))
			})
		}
	}
}
