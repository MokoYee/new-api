package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestGetStripePayMoney_AppliesAmountDiscount(t *testing.T) {
	originalUnitPrice := setting.StripeUnitPrice
	originalQuotaDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	originalDiscounts := make(map[int]float64, len(operation_setting.GetPaymentSetting().AmountDiscount))
	for k, v := range operation_setting.GetPaymentSetting().AmountDiscount {
		originalDiscounts[k] = v
	}
	originalTopupGroupRatio := common.TopupGroupRatio2JSONString()

	t.Cleanup(func() {
		setting.StripeUnitPrice = originalUnitPrice
		operation_setting.GetGeneralSetting().QuotaDisplayType = originalQuotaDisplayType
		operation_setting.GetPaymentSetting().AmountDiscount = originalDiscounts
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(originalTopupGroupRatio))
	})

	setting.StripeUnitPrice = 1
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{100: 0.85}
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"default":1}`))

	require.InDelta(t, 85, getStripePayMoney(100, "default"), 0.000001)
}

func TestNewStripeCheckoutLineItem_UsesDiscountedPayMoney(t *testing.T) {
	lineItem, err := newStripeCheckoutLineItem(100, 85, &stripePriceTemplate{
		currency:  "usd",
		productId: "prod_test",
	})
	require.NoError(t, err)
	require.NotNil(t, lineItem)
	require.NotNil(t, lineItem.PriceData)
	require.NotNil(t, lineItem.PriceData.UnitAmount)
	require.NotNil(t, lineItem.PriceData.Currency)
	require.NotNil(t, lineItem.PriceData.Product)
	require.NotNil(t, lineItem.Quantity)
	require.Equal(t, int64(8500), *lineItem.PriceData.UnitAmount)
	require.Equal(t, "usd", *lineItem.PriceData.Currency)
	require.Equal(t, "prod_test", *lineItem.PriceData.Product)
	require.Equal(t, int64(1), *lineItem.Quantity)
}

func TestNewStripeCheckoutLineItem_CreatesProductDataWhenTemplateHasNoProduct(t *testing.T) {
	lineItem, err := newStripeCheckoutLineItem(100, 85, &stripePriceTemplate{currency: "usd"})
	require.NoError(t, err)
	require.NotNil(t, lineItem.PriceData.ProductData)
	require.NotNil(t, lineItem.PriceData.ProductData.Name)
	require.Equal(t, "Recharge 100 credits", *lineItem.PriceData.ProductData.Name)
}
