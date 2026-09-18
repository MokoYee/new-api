package model

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMigrateDBStopsOnOptionPrimaryKeyFailure(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previousDB := DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMain, previousLog)
		initCol()
		require.NoError(t, sqlDB.Close())
	})
	DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	initCol()
	var version string
	require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
	t.Logf("SQLite %s", version)

	// 同名视图令重建表创建失败，验证真实数据库错误会中止后续 AutoMigrate。
	require.NoError(t, db.Exec("CREATE TABLE options (`key` text, `value` text)").Error)
	require.NoError(t, db.Create(&Option{Key: "SystemName", Value: "existing-site"}).Error)
	require.NoError(t, db.Exec("CREATE VIEW options_pk_tmp AS SELECT `key`, `value` FROM options").Error)
	for range 2 {
		require.ErrorContains(t, migrateDB(), "migrate options primary key:")
		assert.False(t, db.Migrator().HasTable(&Channel{}), "迁移失败不得继续创建业务表")
		var rows []Option
		require.NoError(t, db.Find(&rows).Error)
		assert.Equal(t, []Option{{Key: "SystemName", Value: "existing-site"}}, rows)
	}
}

func TestUpdateOptionsBulkCommitsBillingPairTogether(t *testing.T) {
	originalDB := DB
	originalOptionMap := common.OptionMap
	originalRedisEnabled := common.RedisEnabled
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalModes, originalExpressions := billing_setting.GetBillingConfigCopies()
	t.Cleanup(func() {
		DB = originalDB
		common.OptionMap = originalOptionMap
		common.RedisEnabled = originalRedisEnabled
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		modeJSON, err := common.Marshal(originalModes)
		require.NoError(t, err)
		exprJSON, err := common.Marshal(originalExpressions)
		require.NoError(t, err)
		require.NoError(t, billing_setting.ReplaceFromJSON(string(modeJSON), string(exprJSON)))
	})

	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	initCol()
	common.RedisEnabled = false
	common.OptionMap = map[string]string{}
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	require.NoError(t, db.AutoMigrate(&Option{}))
	t.Cleanup(func() {
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	modeJSON := `{"model-a":"tiered_expr"}`
	exprJSON := `{"model-a":"tier(\"base\", p * 2 + c * 8)"}`
	require.NoError(t, UpdateOptionsBulk(map[string]string{
		billingModeOptionKey: modeJSON,
		billingExprOptionKey: exprJSON,
	}))

	config := billing_setting.GetModelBillingConfig("model-a")
	require.Equal(t, billing_setting.BillingModeTieredExpr, config.Mode)
	require.Equal(t, `tier("base", p * 2 + c * 8)`, config.Expression)
	require.Equal(t, modeJSON, common.OptionMap[billingModeOptionKey])
	require.Equal(t, exprJSON, common.OptionMap[billingExprOptionKey])

	var persisted []Option
	require.NoError(t, db.Where(commonKeyCol+" IN ?", []string{billingModeOptionKey, billingExprOptionKey}).Find(&persisted).Error)
	require.Len(t, persisted, 2)

	err = UpdateOptionsBulk(map[string]string{
		billingModeOptionKey: `{"model-b":"tiered_expr"}`,
		billingExprOptionKey: `{}`,
	})
	require.ErrorContains(t, err, "model model-b is configured as tiered_expr but has no billing expression")
	require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("model-a"))

	var persistedMode Option
	require.NoError(t, db.First(&persistedMode, commonKeyCol+" = ?", billingModeOptionKey).Error)
	require.Equal(t, modeJSON, persistedMode.Value)

	// 兼容缓存中的旧前端：先写不完整模式必须拒绝，先写表达式仍可安全完成两步更新。
	err = UpdateOption(billingModeOptionKey, `{"model-b":"tiered_expr"}`)
	require.ErrorContains(t, err, "billing expression is required")
	require.NoError(t, UpdateOption(billingExprOptionKey, `{"model-a":"tier(\"base\", p * 2 + c * 8)","model-b":"tier(\"base\", p * 3 + c * 9)"}`))
	require.NoError(t, UpdateOption(billingModeOptionKey, `{"model-a":"tiered_expr","model-b":"tiered_expr"}`))
	require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("model-b"))

	// 历史不完整数据必须保持显式错误状态，禁止静默退回普通倍率造成少扣费。
	require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", billingModeOptionKey).Update("value", `{"legacy-model":"tiered_expr"}`).Error)
	require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", billingExprOptionKey).Update("value", `{}`).Error)
	require.NoError(t, loadOptionsFromDatabase())
	legacyConfig := billing_setting.GetModelBillingConfig("legacy-model")
	require.Equal(t, billing_setting.BillingModeTieredExpr, legacyConfig.Mode)
	require.False(t, legacyConfig.HasExpression)
}

func TestUpdateOptionMapUpdatesAutomaticTaskRetryStatusCodes(t *testing.T) {
	oldMap := common.OptionMap
	oldRanges := operation_setting.AutomaticTaskRetryStatusCodeRanges
	t.Cleanup(func() {
		common.OptionMap = oldMap
		operation_setting.AutomaticTaskRetryStatusCodeRanges = oldRanges
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("AutomaticTaskRetryStatusCodes", "429,504,524"))
	require.Equal(t, "429,504,524", common.OptionMap["AutomaticTaskRetryStatusCodes"])
	require.True(t, operation_setting.ShouldRetryTaskByStatusCode(429))
	require.True(t, operation_setting.ShouldRetryTaskByStatusCode(504))
	require.True(t, operation_setting.ShouldRetryTaskByStatusCode(524))
	require.False(t, operation_setting.ShouldRetryTaskByStatusCode(500))
}

func TestUpdateOptionMapUpdatesErrorLogSettings(t *testing.T) {
	oldMap := common.OptionMap
	oldErrorLogEnabled := constant.ErrorLogEnabled
	oldDetailEnabled := constant.ErrorLogDetailEnabled
	oldMaxBytes := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() {
		common.OptionMap = oldMap
		constant.ErrorLogEnabled = oldErrorLogEnabled
		constant.ErrorLogDetailEnabled = oldDetailEnabled
		constant.ErrorLogDetailMaxBytes = oldMaxBytes
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("ErrorLogEnabled", "true"))
	require.NoError(t, updateOptionMap("ErrorLogDetailEnabled", "true"))
	require.NoError(t, updateOptionMap("ErrorLogDetailMaxBytes", "65536"))

	require.True(t, constant.ErrorLogEnabled)
	require.True(t, constant.ErrorLogDetailEnabled)
	require.Equal(t, 65536, constant.ErrorLogDetailMaxBytes)
	require.Equal(t, strconv.FormatBool(true), common.OptionMap["ErrorLogEnabled"])
	require.Equal(t, "65536", common.OptionMap["ErrorLogDetailMaxBytes"])
}

func TestUpdateOptionMapUpdatesTurnstileKeyLookupEnabled(t *testing.T) {
	oldMap := common.OptionMap
	oldEnabled := common.TurnstileKeyLookupEnabled
	t.Cleanup(func() {
		common.OptionMap = oldMap
		common.TurnstileKeyLookupEnabled = oldEnabled
	})
	common.OptionMap = map[string]string{}
	common.TurnstileKeyLookupEnabled = false

	require.NoError(t, updateOptionMap("TurnstileKeyLookupEnabled", "true"))

	require.True(t, common.TurnstileKeyLookupEnabled)
	require.Equal(t, strconv.FormatBool(true), common.OptionMap["TurnstileKeyLookupEnabled"])
}

func TestUpdateOptionMapRejectsInvalidErrorLogDetailMaxBytes(t *testing.T) {
	oldMap := common.OptionMap
	oldMaxBytes := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() {
		common.OptionMap = oldMap
		constant.ErrorLogDetailMaxBytes = oldMaxBytes
	})
	common.OptionMap = map[string]string{}
	constant.ErrorLogDetailMaxBytes = 32768

	err := updateOptionMap("ErrorLogDetailMaxBytes", "1023")

	require.Error(t, err)
	require.Equal(t, 32768, constant.ErrorLogDetailMaxBytes)
	require.Equal(t, "32768", common.OptionMap["ErrorLogDetailMaxBytes"])
}

func TestValidateOptionValueRejectsInvalidErrorLogDetailMaxBytesBeforePersist(t *testing.T) {
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "1023"))
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "1048577"))
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "not-a-number"))
	require.NoError(t, validateOptionValue("ErrorLogDetailMaxBytes", "1024"))
	require.NoError(t, validateOptionValue("ErrorLogDetailMaxBytes", "1048576"))
}

func TestValidateOptionValueChecksRetryPolicySettings(t *testing.T) {
	require.NoError(t, validateOptionValue("AutomaticRetryStatusCodes", "200,413,504,524"))
	require.NoError(t, validateOptionValue("AutomaticTaskRetryStatusCodes", "429,500-503"))
	require.Error(t, validateOptionValue("AutomaticTaskRetryStatusCodes", "99,600"))
	require.NoError(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "0"))
	require.NoError(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "3600"))
	require.Error(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "3601"))
	require.Error(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "not-a-number"))
	require.NoError(t, validateOptionValue("retry_policy_setting.safety_enabled", "true"))
	require.Error(t, validateOptionValue("retry_policy_setting.safety_enabled", "enabled"))
}

func TestUpdateOptionMapUpdatesCustomerServiceSettings(t *testing.T) {
	oldMap := common.OptionMap
	oldSetting := system_setting.GetCustomerServiceSettings()
	t.Cleanup(func() {
		common.OptionMap = oldMap
		system_setting.SetCustomerServiceEnabled(oldSetting.Enabled)
		system_setting.SetCustomerServiceWorkTime(oldSetting.WorkTime)
		system_setting.SetCustomerServiceTelegramQRCodeURL(oldSetting.TelegramQRCodeURL)
		system_setting.SetCustomerServiceTelegramAccount(oldSetting.TelegramAccount)
		system_setting.SetCustomerServiceTelegramContactURL(oldSetting.TelegramContactURL)
		system_setting.SetCustomerServiceWhatsAppQRCodeURL(oldSetting.WhatsAppQRCodeURL)
		system_setting.SetCustomerServiceWhatsAppPhone(oldSetting.WhatsAppPhone)
		system_setting.SetCustomerServiceWhatsAppContactURL(oldSetting.WhatsAppContactURL)
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("CustomerServiceEnabled", "true"))
	require.NoError(t, updateOptionMap("CustomerServiceWorkTime", "09:30-23:30"))
	require.NoError(t, updateOptionMap("CustomerServiceTelegramQRCodeURL", "https://example.com/tg.png"))
	require.NoError(t, updateOptionMap("CustomerServiceTelegramAccount", "ipdeep_service"))
	require.NoError(t, updateOptionMap("CustomerServiceTelegramContactURL", "https://t.me/ipdeep_service"))
	require.NoError(t, updateOptionMap("CustomerServiceWhatsAppQRCodeURL", "https://example.com/wa.png"))
	require.NoError(t, updateOptionMap("CustomerServiceWhatsAppPhone", "85254636218"))
	require.NoError(t, updateOptionMap("CustomerServiceWhatsAppContactURL", "https://wa.me/85254636218"))

	setting := system_setting.GetCustomerServiceSettings()
	require.True(t, setting.Enabled)
	require.Equal(t, "09:30-23:30", setting.WorkTime)
	require.Equal(t, "https://example.com/tg.png", setting.TelegramQRCodeURL)
	require.Equal(t, "ipdeep_service", setting.TelegramAccount)
	require.Equal(t, "https://t.me/ipdeep_service", setting.TelegramContactURL)
	require.Equal(t, "https://example.com/wa.png", setting.WhatsAppQRCodeURL)
	require.Equal(t, "85254636218", setting.WhatsAppPhone)
	require.Equal(t, "https://wa.me/85254636218", setting.WhatsAppContactURL)
	require.Equal(t, "true", common.OptionMap["CustomerServiceEnabled"])
}

func TestValidateOptionValueChecksCustomerServiceURLs(t *testing.T) {
	require.NoError(t, validateOptionValue("CustomerServiceTelegramQRCodeURL", ""))
	require.NoError(t, validateOptionValue("CustomerServiceTelegramQRCodeURL", "https://example.com/qr.png"))
	require.Error(t, validateOptionValue("CustomerServiceTelegramQRCodeURL", "http://example.com/qr.png"))
	require.Error(t, validateOptionValue("CustomerServiceTelegramContactURL", "javascript:alert(1)"))
	require.Error(t, validateOptionValue("CustomerServiceWhatsAppContactURL", "not-a-url"))
}
