package billing_setting

import (
	"runtime"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestBillingSettingPublishesModeAndExpressionTogether(t *testing.T) {
	setting := newBillingSetting()

	require.NoError(t, setting.LoadConfigMap(map[string]string{
		BillingModeField: `{"model-a":"tiered_expr"}`,
		BillingExprField: `{"model-a":"tier(\"base\", p * 2 + c * 8)"}`,
	}))

	config := setting.getModelBillingConfig("model-a")
	require.Equal(t, BillingModeTieredExpr, config.Mode)
	require.True(t, config.HasExpression)
	require.Equal(t, `tier("base", p * 2 + c * 8)`, config.Expression)
}

func TestValidateConfigJSONRejectsTieredModelWithoutExpression(t *testing.T) {
	err := ValidateConfigJSON(
		`{"model-a":"tiered_expr"}`,
		`{}`,
	)

	require.ErrorContains(t, err, "model model-a is configured as tiered_expr but has no billing expression")
}

func TestValidateConfigJSONAcceptsDisabledExpression(t *testing.T) {
	require.NoError(t, ValidateConfigJSON(
		`{}`,
		`{"model-a":"tier(\"base\", p * 2 + c * 8)"}`,
	))
}

func TestValidateConfigJSONAcceptsPerSecondVideoExpression(t *testing.T) {
	expression := `param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))`
	modes, err := common.Marshal(map[string]string{"wan2.7-i2v": BillingModeTieredExpr})
	require.NoError(t, err)
	expressions, err := common.Marshal(map[string]string{"wan2.7-i2v": expression})
	require.NoError(t, err)

	require.NoError(t, ValidateConfigJSON(string(modes), string(expressions)))
}

func TestBillingSettingRejectsPartialInvalidUpdateWithoutPublishingIt(t *testing.T) {
	setting := newBillingSetting()
	require.NoError(t, setting.LoadConfigMap(map[string]string{
		BillingModeField: `{"model-a":"tiered_expr"}`,
		BillingExprField: `{"model-a":"tier(\"base\", p * 2 + c * 8)"}`,
	}))

	err := setting.LoadConfigMap(map[string]string{
		BillingModeField: `{"model-b":"tiered_expr"}`,
	})

	require.ErrorContains(t, err, "model model-b is configured as tiered_expr but has no billing expression")
	config := setting.getModelBillingConfig("model-a")
	require.Equal(t, BillingModeTieredExpr, config.Mode)
	require.True(t, config.HasExpression)
	require.Equal(t, BillingModeRatio, setting.getModelBillingConfig("model-b").Mode)
}

func TestValidateConfigJSONRejectsNullMaps(t *testing.T) {
	require.ErrorContains(t, ValidateConfigJSON(`null`, `{}`), "billing modes must be a JSON object")
	require.ErrorContains(t, ValidateConfigJSON(`{}`, `null`), "billing expressions must be a JSON object")
}

func TestBillingSettingConcurrentReadersObserveCompleteSnapshots(t *testing.T) {
	setting := newBillingSetting()
	configs := []map[string]string{
		{
			BillingModeField: `{"model-a":"tiered_expr"}`,
			BillingExprField: `{"model-a":"tier(\"first\", p * 2 + c * 8)"}`,
		},
		{
			BillingModeField: `{"model-a":"tiered_expr"}`,
			BillingExprField: `{"model-a":"tier(\"second\", p * 3 + c * 9)"}`,
		},
	}
	require.NoError(t, setting.LoadConfigMap(configs[0]))

	var wg sync.WaitGroup
	errors := make(chan string, 1)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 64; i++ {
			if err := setting.LoadConfigMap(configs[i%len(configs)]); err != nil {
				select {
				case errors <- err.Error():
				default:
				}
				return
			}
			runtime.Gosched()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 64; i++ {
			config := setting.getModelBillingConfig("model-a")
			if config.Mode != BillingModeTieredExpr || !config.HasExpression ||
				(config.Expression != `tier("first", p * 2 + c * 8)` && config.Expression != `tier("second", p * 3 + c * 9)`) {
				select {
				case errors <- "reader observed a partial billing snapshot":
				default:
				}
				return
			}
			runtime.Gosched()
		}
	}()
	wg.Wait()
	close(errors)
	for err := range errors {
		require.Fail(t, err)
	}
}
