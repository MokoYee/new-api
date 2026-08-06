package helper

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newOpenAIImageJSONContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

// TestGetAndValidOpenAIImageRequestMultipartStream verifies multipart image
// edit parsing: the stream field is parsed and validated, and the request body
// stays replayable for the upstream request.
func TestGetAndValidOpenAIImageRequestMultipartStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newContext := func(t *testing.T, streamValue string, withImage bool) (*gin.Context, string) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("model", "gpt-image-1"))
		require.NoError(t, writer.WriteField("prompt", "edit this image"))
		require.NoError(t, writer.WriteField("stream", streamValue))
		if withImage {
			part, err := writer.CreateFormFile("image", "input.png")
			require.NoError(t, err)
			_, err = part.Write([]byte("fake image"))
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())
		originalBody := body.String()

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return c, originalBody
	}

	t.Run("valid stream value keeps body replayable", func(t *testing.T) {
		c, originalBody := newContext(t, "true", true)

		req, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
		require.NoError(t, err)
		require.NotNil(t, req.Stream)
		require.True(t, *req.Stream)
		require.True(t, req.IsStream(c.Request))

		bodyAfterValidation, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, originalBody, string(bodyAfterValidation))

		form, err := common.ParseMultipartFormReusable(c)
		require.NoError(t, err)
		require.Equal(t, "true", url.Values(form.Value).Get("stream"))
		require.Len(t, form.File["image"], 1)
	})

	t.Run("invalid stream value is rejected", func(t *testing.T) {
		c, _ := newContext(t, "notabool", false)

		_, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid stream value")
	})
}

// TestGetAndValidOpenAIImageRequestNBounds guards the billing invariant that
// the image generation count can never reach quota calculation with a value
// large enough to overflow int64 into a negative charge.
func TestGetAndValidOpenAIImageRequestNBounds(t *testing.T) {
	gin.SetMode(gin.TestMode)

	boundErr := fmt.Sprintf("n must be an integer between 1 and %d", dto.MaxImageN)

	tests := []struct {
		name    string
		body    string
		wantErr string
		wantN   uint
	}{
		{
			name:    "overflowed uint64 n is rejected",
			body:    `{"model":"gpt-image-1","prompt":"a cat","n":18446744073686646784}`,
			wantErr: boundErr,
		},
		{
			name:    "n above max is rejected",
			body:    fmt.Sprintf(`{"model":"gpt-image-1","prompt":"a cat","n":%d}`, dto.MaxImageN+1),
			wantErr: boundErr,
		},
		{
			name:  "n at max is accepted",
			body:  fmt.Sprintf(`{"model":"gpt-image-1","prompt":"a cat","n":%d}`, dto.MaxImageN),
			wantN: dto.MaxImageN,
		},
		{
			name:  "explicit n is accepted",
			body:  `{"model":"gpt-image-1","prompt":"a cat","n":3}`,
			wantN: 3,
		},
		{
			name:  "zero n defaults to 1",
			body:  `{"model":"gpt-image-1","prompt":"a cat","n":0}`,
			wantN: 1,
		},
		{
			name:  "absent n defaults to 1",
			body:  `{"model":"gpt-image-1","prompt":"a cat"}`,
			wantN: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newOpenAIImageJSONContext(t, tt.body)
			req, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, req.N)
			require.Equal(t, tt.wantN, *req.N)
			require.Equal(t, float64(tt.wantN), req.GetTokenCountMeta().BillingRatios["n"])
		})
	}

	t.Run("negative multipart n is rejected", func(t *testing.T) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("model", "gpt-image-1"))
		require.NoError(t, writer.WriteField("prompt", "edit this image"))
		require.NoError(t, writer.WriteField("n", "-22904832"))
		require.NoError(t, writer.Close())

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())

		_, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
		require.Error(t, err)
		require.Contains(t, err.Error(), boundErr)
	})
}

func TestGetAndValidOpenAIImageRequestBuildsTieredImageCounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/v1/images/generations",
		bytes.NewBufferString(`{"model":"doubao-seedream-5-0-pro","prompt":"edit","image":["a","b","c"],"size":"1.5K","n":2}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")

	request, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.NoError(t, err)
	require.NotNil(t, request.GetTokenCountMeta().ImageBilling)
	require.Equal(t, 3, request.GetTokenCountMeta().ImageBilling.InputCount)
	require.Equal(t, 2, request.GetTokenCountMeta().ImageBilling.OutputCount)
	require.Zero(t, request.GetTokenCountMeta().ImageBilling.LargeOutputCount)
}

func TestGetAndValidOpenAIImageRequestReservesSequentialImageMaximum(t *testing.T) {
	tests := []struct {
		name       string
		options    string
		wantOutput int
	}{
		{
			name:       "explicit maximum",
			options:    `,"sequential_image_generation_options":{"max_images":4}`,
			wantOutput: 4,
		},
		{
			name:       "upstream default maximum",
			wantOutput: dto.DefaultSequentialImageCount,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := fmt.Sprintf(
				`{"model":"doubao-seedream-5-0-lite","prompt":"series","sequential_image_generation":"auto"%s}`,
				test.options,
			)
			request, err := GetAndValidOpenAIImageRequest(
				newOpenAIImageJSONContext(t, body),
				relayconstant.RelayModeImagesGenerations,
			)

			require.NoError(t, err)
			require.Equal(t, test.wantOutput, request.GetTokenCountMeta().ImageBilling.OutputCount)
			require.Equal(t, float64(1), request.GetTokenCountMeta().BillingRatios["n"])
		})
	}
}

func TestGetAndValidOpenAIImageRequestRejectsUnboundedSequentialImageCount(t *testing.T) {
	body := fmt.Sprintf(
		`{"model":"doubao-seedream-5-0-lite","prompt":"series","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":%d}}`,
		dto.MaxSequentialImageCount+1,
	)

	_, err := GetAndValidOpenAIImageRequest(
		newOpenAIImageJSONContext(t, body),
		relayconstant.RelayModeImagesGenerations,
	)

	require.ErrorContains(t, err, fmt.Sprintf("max_images must be an integer between 1 and %d", dto.MaxSequentialImageCount))
}

func TestOpenAIImageRequestClassifiesTieredOutputPixelBoundary(t *testing.T) {
	tests := []struct {
		name             string
		size             string
		largeOutputCount int
	}{
		{name: "exact boundary stays in standard tier", size: "2610x1000", largeOutputCount: 0},
		{name: "one pixel above boundary uses large tier", size: "2611x1000", largeOutputCount: 1},
		{name: "unknown size reserves large tier", size: "", largeOutputCount: 1},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &dto.ImageRequest{Size: test.size}

			meta := request.GetTokenCountMeta()

			require.NotNil(t, meta.ImageBilling)
			require.Equal(t, test.largeOutputCount, meta.ImageBilling.LargeOutputCount)
		})
	}
}

func TestGetAndValidOpenAIImageRequestRejectsUnboundedInputImageCount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	images := make([]string, dto.MaxImageN+1)
	for index := range images {
		images[index] = fmt.Sprintf("https://example.com/%d.png", index)
	}
	body, err := common.Marshal(map[string]interface{}{
		"model":  "doubao-seedream-5-0-pro",
		"prompt": "edit",
		"image":  images,
	})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	_, err = GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.ErrorContains(t, err, fmt.Sprintf("image count must be between 0 and %d", dto.MaxImageN))
}
