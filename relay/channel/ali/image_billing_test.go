package ali

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aliPerImageBillingExpr = `out_img_large > 0 ? tier("2k", fixed(in_img * 0.0029411764705882353 + out_img * 0.07352941176470588)) : tier("1k", fixed(in_img * 0.0029411764705882353 + out_img * 0.03676470588235294))`

func runAliImageBillingResponse(t *testing.T, body string) *dto.Usage {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	info := &relaycommon.RelayInfo{
		StartTime: time.Now(),
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			ExprString:                 aliPerImageBillingExpr,
			EstimatedOutputImages:      1,
			EstimatedLargeOutputImages: 1,
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}

	newAPIError, usage := aliImageHandler(&Adaptor{IsSyncImageModel: true}, c, resp, info)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.NotNil(t, usage.ImageBilling)
	params := service.BuildTieredTokenParams(usage, false, billingexpr.UsedVars(aliPerImageBillingExpr))
	assert.Equal(t, float64(usage.ImageBilling.OutputCount), params.OutImg)
	assert.Equal(t, float64(usage.ImageBilling.LargeOutputCount), params.OutImgLarge)
	return usage
}

func TestAliImageHandlerMapsOfficialOneKUsageForTieredSettlement(t *testing.T) {
	body := `{"output":{"choices":[{"message":{"content":[{"image":"https://example.com/1k.png"}],"role":"assistant"},"finish_reason":"stop"}]},"usage":{"output_height":1024,"output_width":1024,"input_image_count":0,"input_image_type":"qima_input_1k","output_image_count":1,"output_image_type":"qima_output_1k"}}`

	usage := runAliImageBillingResponse(t, body)

	assert.Zero(t, usage.ImageBilling.InputCount)
	assert.Equal(t, 1, usage.ImageBilling.OutputCount)
	assert.Zero(t, usage.ImageBilling.LargeOutputCount)
	assert.Equal(t, []string{"1024x1024"}, usage.ImageBilling.OutputSizes)

	params := service.BuildTieredTokenParams(usage, false, billingexpr.UsedVars(aliPerImageBillingExpr))
	cost, trace, err := billingexpr.RunExpr(aliPerImageBillingExpr, params)
	require.NoError(t, err)
	assert.Equal(t, "1k", trace.MatchedTier)
	assert.InDelta(t, 0.03676470588235294, cost/1_000_000, 0.000000000001)
}

func TestBuildAliImageUsageMapsTwoKAndExplicitZeroOutput(t *testing.T) {
	info := &relaycommon.RelayInfo{TieredBillingSnapshot: &billingexpr.BillingSnapshot{
		ExprString:            aliPerImageBillingExpr,
		EstimatedInputImages:  2,
		EstimatedOutputImages: 1,
	}}

	t.Run("2k output", func(t *testing.T) {
		usage := buildAliImageUsage(info, AliUsage{
			OutputImageCount: intPointer(1),
			OutputWidth:      intPointer(2048),
			OutputHeight:     intPointer(1024),
			OutputImageType:  "qima_output_2k",
		}, 1)

		assert.Equal(t, 2, usage.ImageBilling.InputCount)
		assert.Equal(t, 1, usage.ImageBilling.OutputCount)
		assert.Equal(t, 1, usage.ImageBilling.LargeOutputCount)
		assert.Equal(t, []string{"2048x1024"}, usage.ImageBilling.OutputSizes)

		params := service.BuildTieredTokenParams(usage, false, billingexpr.UsedVars(aliPerImageBillingExpr))
		cost, trace, err := billingexpr.RunExpr(aliPerImageBillingExpr, params)
		require.NoError(t, err)
		assert.Equal(t, "2k", trace.MatchedTier)
		assert.InDelta(t, 0.07941176470588235, cost/1_000_000, 0.000000000001)
	})

	t.Run("explicit zero output", func(t *testing.T) {
		usage := buildAliImageUsage(info, AliUsage{OutputImageCount: intPointer(0)}, 1)

		assert.Zero(t, usage.ImageBilling.OutputCount)
		assert.Zero(t, usage.ImageBilling.LargeOutputCount)
		assert.Empty(t, usage.ImageBilling.OutputSizes)
	})
}

func TestBuildAliImageUsageUsesTierHintOrConservativeFallbackWithoutDimensions(t *testing.T) {
	info := &relaycommon.RelayInfo{TieredBillingSnapshot: &billingexpr.BillingSnapshot{
		ExprString: aliPerImageBillingExpr,
	}}

	tests := []struct {
		name            string
		outputImageType string
		wantLarge       int
	}{
		{name: "official 1k hint", outputImageType: "qima_output_1k", wantLarge: 0},
		{name: "official 2k hint", outputImageType: "qima_output_2k", wantLarge: 1},
		{name: "missing hint", wantLarge: 1},
		{name: "unknown hint", outputImageType: "future_output_auto", wantLarge: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			usage := buildAliImageUsage(info, AliUsage{
				OutputImageCount: intPointer(1),
				OutputImageType:  test.outputImageType,
			}, 1)

			assert.Equal(t, test.wantLarge, usage.ImageBilling.LargeOutputCount)
		})
	}
}

func intPointer(value int) *int {
	return &value
}
