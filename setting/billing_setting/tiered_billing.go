package billing_setting

import (
	"fmt"
	"maps"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/tripo"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"
)

const (
	BillingModeRatio        = "ratio"
	BillingModeTieredExpr   = "tiered_expr"
	BillingModeField        = "billing_mode"
	BillingExprField        = "billing_expr"
	PluginBillingExprOption = "billing_setting.plugin_billing_expr"
	maxTaskExprSmokeTests   = 64
)

type billingSnapshot struct {
	billingMode       map[string]string
	billingExpr       map[string]string
	pluginBillingExpr map[string]string
}

// BillingSetting 通过不可变快照保证模式与表达式始终以同一版本对请求可见。
type BillingSetting struct {
	updateMu sync.Mutex
	snapshot atomic.Pointer[billingSnapshot]
}

type ModelBillingConfig struct {
	Mode          string
	Expression    string
	HasExpression bool
}

var billingSetting = newBillingSetting()

func newBillingSetting() *BillingSetting {
	setting := &BillingSetting{}
	setting.snapshot.Store(&billingSnapshot{
		billingMode:       map[string]string{},
		billingExpr:       map[string]string{},
		pluginBillingExpr: map[string]string{},
	})
	return setting
}

func init() {
	config.GlobalConfig.Register("billing_setting", billingSetting)
}

func (s *BillingSetting) current() *billingSnapshot {
	if snapshot := s.snapshot.Load(); snapshot != nil {
		return snapshot
	}
	return &billingSnapshot{
		billingMode:       map[string]string{},
		billingExpr:       map[string]string{},
		pluginBillingExpr: map[string]string{},
	}
}

// LoadConfigMap 实现 config.MapCodec。两个字段在一次调用中解析完成后再整体发布。
func (s *BillingSetting) LoadConfigMap(values map[string]string) error {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()

	current := s.current()
	nextModes := lo.Assign(current.billingMode)
	nextExprs := lo.Assign(current.billingExpr)
	nextPlugins := lo.Assign(current.pluginBillingExpr)
	if raw, ok := values["plugin_billing_expr"]; ok {
		parsed, err := parseStringMap(raw, "plugin billing expressions")
		if err != nil {
			return err
		}
		nextPlugins = parsed
	}

	if raw, ok := values[BillingModeField]; ok {
		parsed, err := parseStringMap(raw, "billing modes")
		if err != nil {
			return err
		}
		nextModes = parsed
	}
	if raw, ok := values[BillingExprField]; ok {
		parsed, err := parseStringMap(raw, "billing expressions")
		if err != nil {
			return err
		}
		nextExprs = parsed
	}
	s.snapshot.Store(&billingSnapshot{
		billingMode:       nextModes,
		billingExpr:       nextExprs,
		pluginBillingExpr: nextPlugins,
	})
	return nil
}

// ExportConfigMap 实现 config.MapCodec，并始终导出同一份快照中的两个字段。
func (s *BillingSetting) ExportConfigMap() (map[string]string, error) {
	snapshot := s.current()
	modeJSON, err := common.Marshal(snapshot.billingMode)
	if err != nil {
		return nil, fmt.Errorf("marshal billing modes: %w", err)
	}
	exprJSON, err := common.Marshal(snapshot.billingExpr)
	if err != nil {
		return nil, fmt.Errorf("marshal billing expressions: %w", err)
	}
	pluginJSON, err := common.Marshal(snapshot.pluginBillingExpr)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"plugin_billing_expr": string(pluginJSON),
		BillingModeField:      string(modeJSON),
		BillingExprField:      string(exprJSON),
	}, nil
}

// ValidateConfigJSON 校验准备持久化的完整动态计费配置。
// 允许暂时存在未启用的表达式，但每个已启用模型必须有可执行表达式。
func ValidateConfigJSON(modeJSON, exprJSON string) error {
	modes, err := parseStringMap(modeJSON, "billing modes")
	if err != nil {
		return err
	}
	expressions, err := parseStringMap(exprJSON, "billing expressions")
	if err != nil {
		return err
	}
	return validateConfig(modes, expressions)
}

func parseStringMap(raw, name string) (map[string]string, error) {
	values := map[string]string{}
	if err := common.UnmarshalJsonStr(raw, &values); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	if values == nil {
		return nil, fmt.Errorf("%s must be a JSON object", name)
	}
	return values, nil
}

func validateConfig(modes, expressions map[string]string) error {
	for modelName, mode := range modes {
		if strings.TrimSpace(modelName) == "" {
			return fmt.Errorf("billing mode contains an empty model name")
		}
		if mode == BillingModeRatio {
			continue
		}
		if mode != BillingModeTieredExpr {
			return fmt.Errorf("model %s has unsupported billing mode %q", modelName, mode)
		}
		if strings.TrimSpace(expressions[modelName]) == "" {
			return fmt.Errorf("model %s is configured as tiered_expr but has no billing expression", modelName)
		}
	}

	for modelName, expression := range expressions {
		if strings.TrimSpace(modelName) == "" {
			return fmt.Errorf("billing expression contains an empty model name")
		}
		if strings.TrimSpace(expression) == "" {
			return fmt.Errorf("model %s has an empty billing expression", modelName)
		}
		var err error
		if tripo.IsModel(modelName) {
			err = SmokeTestTaskExpr(expression, tripo.UsageSchema())
		} else {
			err = smokeTestExpr(expression)
		}
		if err != nil {
			return fmt.Errorf("model %s billing expression is invalid: %w", modelName, err)
		}
	}
	return nil
}

// ReplaceFromJSON 同时替换数据库中的完整模式与表达式快照。
// 保存入口必须先调用 ValidateConfigJSON；数据库重载允许发布历史不完整配置，
// 让对应模型继续明确报错，而不是静默退回普通倍率造成少扣费。
func ReplaceFromJSON(modeJSON, exprJSON string) error {
	modes, err := parseStringMap(modeJSON, "billing modes")
	if err != nil {
		return err
	}
	expressions, err := parseStringMap(exprJSON, "billing expressions")
	if err != nil {
		return err
	}
	billingSetting.updateMu.Lock()
	billingSetting.snapshot.Store(&billingSnapshot{
		billingMode:       modes,
		billingExpr:       expressions,
		pluginBillingExpr: billingSetting.current().pluginBillingExpr,
	})
	billingSetting.updateMu.Unlock()
	return nil
}

func GetBillingMode(model string) string {
	return GetModelBillingConfig(model).Mode
}

func GetBillingExpr(model string) (string, bool) {
	config := GetModelBillingConfig(model)
	return config.Expression, config.HasExpression
}

// GetBuiltinBillingExpr returns the built-in expression for a model, if any.
func GetBuiltinBillingExpr(model string) (string, bool) {
	expression, ok := builtinBillingExpr[model]
	return expression, ok
}

func GetBuiltinBillingExprCopy() map[string]string {
	return lo.Assign(builtinBillingExpr)
}

// GetModelBillingConfig 从同一快照读取模式与表达式，供单次请求全程复用。
func GetModelBillingConfig(model string) ModelBillingConfig {
	return billingSetting.getModelBillingConfig(model)
}

func (s *BillingSetting) getModelBillingConfig(model string) ModelBillingConfig {
	return s.current().getModelBillingConfig(model)
}

func (snapshot *billingSnapshot) getModelBillingConfig(model string) ModelBillingConfig {
	mode, ok := snapshot.billingMode[model]
	if !ok {
		mode = BillingModeRatio
	}
	expression, hasExpression := snapshot.billingExpr[model]
	if !ok {
		if _, builtin := builtinBillingExpr[model]; builtin && !ratio_setting.HasConfiguredModelRatio(model) {
			if _, hasPrice := ratio_setting.GetModelPrice(model, false); !hasPrice {
				mode = BillingModeTieredExpr
			}
		}
	}
	if !hasExpression && mode == BillingModeTieredExpr {
		expression, hasExpression = builtinBillingExpr[model]
	}
	return ModelBillingConfig{
		Mode:          mode,
		Expression:    expression,
		HasExpression: hasExpression,
	}
}

func GetBillingModeCopy() map[string]string {
	return lo.Assign(billingSetting.current().billingMode)
}

func GetBillingExprCopy() map[string]string {
	return lo.Assign(billingSetting.current().billingExpr)
}

// GetBillingConfigCopies 从同一个不可变快照复制完整配置，供需要同时使用两张表的调用方使用。
func GetBillingConfigCopies() (map[string]string, map[string]string) {
	snapshot := billingSetting.current()
	return lo.Assign(snapshot.billingMode), lo.Assign(snapshot.billingExpr)
}

func PluginBillingExprKey(pluginKey, model string) string {
	return pluginKey + "::" + model
}

func SplitPluginBillingExprKey(key string) (plugin, model string, ok bool) {
	plugin, model, ok = strings.Cut(key, "::")
	if !ok || !jsplugin.ValidPluginKey(plugin) || strings.TrimSpace(model) == "" {
		return "", "", false
	}
	return plugin, model, true
}

func GetPluginBillingExprCopy() map[string]string {
	return maps.Clone(billingSetting.current().pluginBillingExpr)
}

func GetPluginBillingExpr(pluginKey, model string) (string, bool) {
	expression, ok := billingSetting.current().pluginBillingExpr[PluginBillingExprKey(pluginKey, model)]
	return expression, ok
}

// ResolveTaskBillingExpr selects the executing plugin's override before the
// model expression, retaining the model alias fallback and explicit modes.
func ResolveTaskBillingExpr(pluginKey, model, mappedModel string) (expression string, overridden, ok bool) {
	snapshot := billingSetting.current()
	if pluginKey != "" {
		if expr, ok := snapshot.pluginBillingExpr[PluginBillingExprKey(pluginKey, model)]; ok {
			return expr, true, true
		}
		if mappedModel != "" && mappedModel != model {
			if expr, ok := snapshot.pluginBillingExpr[PluginBillingExprKey(pluginKey, mappedModel)]; ok {
				return expr, true, true
			}
		}
	}
	if config := snapshot.getModelBillingConfig(model); config.Mode == BillingModeTieredExpr {
		return config.Expression, false, config.HasExpression
	}
	if mappedModel != "" && mappedModel != model {
		config := snapshot.getModelBillingConfig(mappedModel)
		if config.Mode == BillingModeTieredExpr {
			return config.Expression, false, config.HasExpression && strings.TrimSpace(config.Expression) != ""
		}
	}
	return "", false, false
}

// TaskExprCompatible checks the schema contract even for usage references in
// branches that the current request would not evaluate. Chat request
// quantities never price a task: tasks have none, so token counts would read 0
// and image_count 1.
func TaskExprCompatible(expression string, schema map[string]jsplugin.UsageFieldSchema) bool {
	if strings.TrimSpace(expression) == "" {
		return false
	}
	if _, err := billingexpr.CompileFromCache(expression); err != nil {
		return false
	}
	for key := range billingexpr.UsedUsageKeys(expression) {
		if _, exists := schema[key]; !exists {
			return false
		}
	}
	return !billingexpr.UsesFixedPricing(expression) && !billingexpr.UsesChatQuantities(expression)
}

// TaskPriceExpr reports whether expression can be a plugin's task price. An
// expression reading chat request quantities cannot. A plugin's own price
// always is one; a model-level expression without u() is the chat price of a
// model the plugin also relays, so that plugin's tasks need their own price.
func TaskPriceExpr(expression string, overridden, relaysModel bool) bool {
	if billingexpr.UsesChatQuantities(expression) {
		return false
	}
	return overridden || !relaysModel || billingexpr.UsedVars(expression)["u"]
}

func GetPricingSyncData(base map[string]any) map[string]any {
	extra := make(map[string]any, 2)
	if modes := GetBillingModeCopy(); len(modes) > 0 {
		extra[BillingModeField] = modes
	}
	if exprs := GetBillingExprCopy(); len(exprs) > 0 {
		extra[BillingExprField] = exprs
	}
	return lo.Assign(base, extra)
}

// ---------------------------------------------------------------------------
// Smoke test (called externally for validation before save)
// ---------------------------------------------------------------------------

func SmokeTestExpr(exprStr string) error {
	return smokeTestExpr(exprStr)
}

func smokeTestExpr(exprStr string) error {
	if _, err := billingexpr.CompileFromCache(exprStr); err != nil {
		return err
	}
	usageKeys := billingexpr.UsedUsageKeys(exprStr)
	if len(usageKeys) > 0 {
		sortedKeys := make([]string, 0, len(usageKeys))
		for key := range usageKeys {
			sortedKeys = append(sortedKeys, key)
		}
		sort.Strings(sortedKeys)
		return fmt.Errorf("expression references usage keys %v but the model has no task plugin usage schema", sortedKeys)
	}

	vectors := []billingexpr.TokenParams{
		{P: 0, C: 0, Len: 0},
		{P: 1000, C: 1000, Len: 1000},
		{P: 100000, C: 100000, Len: 100000},
		{P: 1000000, C: 1000000, Len: 1000000},
		{P: 300, C: 100, Len: 1000, CR: 100, Img: 400, ImgCR: 200},
		{P: 800, C: 50, Len: 1000, AI: 200, AO: 50},
		{Len: math.MaxInt32, ImgCR: math.MaxInt32},
	}

	for _, v := range vectors {
		for _, request := range billingExprSmokeRequests() {
			result, _, err := billingexpr.RunExprWithRequest(exprStr, v, request)
			if err != nil {
				return fmt.Errorf("vector {p=%g, c=%g}: run failed: %w", v.P, v.C, err)
			}
			if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
				return fmt.Errorf("vector {p=%g, c=%g}: result must be finite and non-negative, got %f", v.P, v.C, result)
			}
		}
	}
	return nil
}

// SmokeTestTaskExpr validates a task usage expression against the usage facts
// declared by its plugin. Literal u() keys must be declared; dynamic calls are
// still exercised by the generated runtime vectors when possible.
func SmokeTestTaskExpr(exprStr string, schema map[string]jsplugin.UsageFieldSchema) error {
	if _, err := billingexpr.CompileFromCache(exprStr); err != nil {
		return err
	}
	if billingexpr.UsesFixedPricing(exprStr) {
		return fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	if billingexpr.UsesChatQuantities(exprStr) {
		return fmt.Errorf("task usage expressions cannot read chat request quantities such as token counts or image_count")
	}
	for key := range billingexpr.UsedUsageKeys(exprStr) {
		if _, declared := schema[key]; !declared {
			return fmt.Errorf("usage key %q is not declared by the task plugin", key)
		}
	}

	for _, usage := range taskUsageSmokeVectors(schema) {
		for _, request := range billingExprSmokeRequests() {
			request.Usage = usage
			result, _, err := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{}, request)
			if err != nil {
				return fmt.Errorf("usage vector %v: run failed: %w", usage, err)
			}
			if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
				return fmt.Errorf("usage vector %v: result must be finite and non-negative, got %f", usage, result)
			}
		}
	}
	return nil
}

type usageSmokeDimension struct {
	name   string
	values []any
}

func taskUsageSmokeVectors(schema map[string]jsplugin.UsageFieldSchema) []map[string]any {
	names := make([]string, 0, len(schema))
	for name := range schema {
		names = append(names, name)
	}
	sort.Strings(names)

	dimensions := make([]usageSmokeDimension, 0, len(names))
	for _, name := range names {
		field := schema[name]
		if len(field.Enum) > 0 {
			values := make([]any, len(field.Enum))
			for index, value := range field.Enum {
				values[index] = value
			}
			dimensions = append(dimensions, usageSmokeDimension{name: name, values: values})
			continue
		}
		if field.Type == "boolean" {
			dimensions = append(dimensions, usageSmokeDimension{name: name, values: []any{false, true}})
			continue
		}
		limit := relaycommon.MaxTaskDurationSeconds
		if field.Unit == "count" {
			limit = dto.MaxImageN
		}
		if field.Unit == "token" || field.Unit == "credit" {
			limit = common.MaxQuota
		}
		dimensions = append(dimensions, usageSmokeDimension{
			name:   name,
			values: []any{float64(0), float64(1), float64(limit)},
		})
	}

	if usageSmokeCombinationCount(dimensions, maxTaskExprSmokeTests) > maxTaskExprSmokeTests {
		for index := range dimensions {
			field := schema[dimensions[index].name]
			if len(field.Enum) <= 2 {
				continue
			}
			dimensions[index].values = []any{field.Enum[0], field.Enum[len(field.Enum)-1]}
		}
	}

	vectors := make([]map[string]any, 0, maxTaskExprSmokeTests)
	var appendVectors func(int, map[string]any)
	appendVectors = func(index int, current map[string]any) {
		if len(vectors) >= maxTaskExprSmokeTests {
			return
		}
		if index == len(dimensions) {
			vector := make(map[string]any, len(current))
			maps.Copy(vector, current)
			vectors = append(vectors, vector)
			return
		}
		for _, value := range dimensions[index].values {
			current[dimensions[index].name] = value
			appendVectors(index+1, current)
		}
		delete(current, dimensions[index].name)
	}
	appendVectors(0, make(map[string]any, len(dimensions)))

	combinationCount := usageSmokeCombinationCount(dimensions, maxTaskExprSmokeTests)
	if combinationCount > maxTaskExprSmokeTests && len(vectors) > 0 {
		last := make(map[string]any, len(dimensions))
		for _, dimension := range dimensions {
			last[dimension.name] = dimension.values[len(dimension.values)-1]
		}
		vectors[len(vectors)-1] = last
	}
	return vectors
}

func usageSmokeCombinationCount(dimensions []usageSmokeDimension, stopAfter int) int {
	count := 1
	for _, dimension := range dimensions {
		if len(dimension.values) == 0 {
			return 0
		}
		if count > stopAfter/len(dimension.values) {
			return stopAfter + 1
		}
		count *= len(dimension.values)
	}
	return count
}

func billingExprSmokeRequests() []billingexpr.RequestInput {
	return []billingexpr.RequestInput{
		{},
		{
			Headers: map[string]string{
				"anthropic-beta": "fast-mode-2026-02-01",
			},
			Body: []byte(`{"service_tier":"fast","stream_options":{"include_usage":true},"messages":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21]}`),
		},
	}
}
