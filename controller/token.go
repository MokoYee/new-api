package controller

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type tokenAutoGroupsInput struct {
	Set    bool
	Groups []string
}

func (input *tokenAutoGroupsInput) UnmarshalJSON(data []byte) error {
	input.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		input.Groups = nil
		return nil
	}
	return common.Unmarshal(data, &input.Groups)
}

type tokenRequest struct {
	model.Token
	AutoGroups tokenAutoGroupsInput `json:"auto_groups"`
	// 指针区分“未传”和显式 false：新建时未传即开启，更新时未传则保留原值。
	AllowUserQuotaQuery *bool `json:"allow_user_quota_query"`
}

func maxTokenQuota() int {
	quota, err := common.WalletQuotaFromDecimalStrict(
		decimal.NewFromInt(1_000_000_000).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
	if err != nil {
		return common.MaxWalletQuota
	}
	return quota
}

// tokenUpdateRequest 使用指针区分“未传字段”和“显式写入零值”。
// API Key 更新允许只修改单个配置，不会因缺少字段覆盖现有值。
type tokenUpdateRequest struct {
	Name               *string              `json:"name"`
	Status             *int                 `json:"status"`
	ExpiredTime        *int64               `json:"expired_time"`
	UnlimitedQuota     *bool                `json:"unlimited_quota"`
	ModelLimitsEnabled *bool                `json:"model_limits_enabled"`
	ModelLimits        *string              `json:"model_limits"`
	AllowIps           *string              `json:"allow_ips"`
	Group              *string              `json:"group"`
	CrossGroupRetry    *bool                `json:"cross_group_retry"`
	AutoGroups         tokenAutoGroupsInput `json:"auto_groups"`
}

type tokenResponse struct {
	*model.Token
	AutoGroups []string `json:"auto_groups"`
}

const tokenLogCursorVersion = 1

type tokenLogCursorEnvelope struct {
	Version int   `json:"version"`
	ID      int64 `json:"id"`
}

func buildMaskedTokenResponse(token *model.Token) *tokenResponse {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	autoGroups, err := token.GetAutoGroups()
	if err != nil {
		common.SysError(common.LogText("failed to parse auto groups for token %d: %v", token.Id, err))
		autoGroups = nil
	}
	if len(autoGroups) == 0 {
		autoGroups = nil
	}
	return &tokenResponse{Token: &maskedToken, AutoGroups: autoGroups}
}

func buildMaskedTokenResponses(tokens []*model.Token) []*tokenResponse {
	maskedTokens := make([]*tokenResponse, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func buildTokenUsageData(token *model.Token) gin.H {
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	return gin.H{
		"object":               "token_usage",
		"name":                 token.Name,
		"total_granted":        token.RemainQuota + token.UsedQuota,
		"total_used":           token.UsedQuota,
		"total_available":      token.RemainQuota,
		"unlimited_quota":      token.UnlimitedQuota,
		"model_limits":         token.GetModelLimitsMap(),
		"model_limits_enabled": token.ModelLimitsEnabled,
		"expires_at":           expiredAt,
	}
}

func getOwnedTokenFromPath(c *gin.Context) (*model.Token, bool) {
	tokenID, err := strconv.Atoi(c.Param("id"))
	if err != nil || tokenID <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return nil, false
	}
	token, err := model.GetTokenByIds(tokenID, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return nil, false
	}
	return token, true
}

func encodeTokenLogCursor(cursor model.TokenLogCursor) (string, error) {
	payload, err := common.Marshal(tokenLogCursorEnvelope{
		Version: tokenLogCursorVersion,
		ID:      cursor.ID,
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeTokenLogCursor(raw string) (model.TokenLogCursor, error) {
	if strings.TrimSpace(raw) == "" {
		return model.TokenLogCursor{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return model.TokenLogCursor{}, fmt.Errorf("invalid cursor")
	}
	var envelope tokenLogCursorEnvelope
	if err := common.Unmarshal(payload, &envelope); err != nil || envelope.Version != tokenLogCursorVersion || envelope.ID <= 0 {
		return model.TokenLogCursor{}, fmt.Errorf("invalid cursor")
	}
	return model.TokenLogCursor{ID: envelope.ID}, nil
}

func parseTokenLogTimestamp(c *gin.Context, name string) (int64, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return 0, true
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": name + " must be a positive Unix timestamp"})
		return 0, false
	}
	return value, true
}

func getTokenRequestUserGroup(c *gin.Context) (string, error) {
	if userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup); userGroup != "" {
		return userGroup, nil
	}
	if userGroup := c.GetString("group"); userGroup != "" {
		return userGroup, nil
	}
	return model.GetUserGroup(c.GetInt("id"), false)
}

func setTokenAutoGroups(c *gin.Context, token *model.Token, groups []string) bool {
	if len(groups) == 0 {
		if err := token.SetAutoGroups(nil); err != nil {
			common.ApiError(c, err)
			return false
		}
		return true
	}

	maxCount := setting.GetMaxTokenAutoGroups()
	if len(groups) > maxCount {
		common.ApiErrorT(c, "A token can select at most {{max}} Auto groups", map[string]any{"max": maxCount})
		return false
	}

	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if _, ok := seen[group]; ok {
			common.ApiErrorT(c, "Auto group {{group}} is duplicated", map[string]any{"group": group})
			return false
		}
		seen[group] = struct{}{}
		if !service.IsUserSelectableGroup(userGroup, group) {
			common.ApiErrorT(c, "Auto group {{group}} is unavailable or unauthorized", map[string]any{"group": group})
			return false
		}
	}

	if err := token.SetAutoGroups(groups); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountVisibleUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenAutoGroups(c *gin.Context) {
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"groups":    service.GetUserAutoGroup(userGroup),
		"max_count": setting.GetMaxTokenAutoGroups(),
	})
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

type arkCredentialStatusResponse struct {
	Exists      bool   `json:"exists"`
	AccessKey   string `json:"access_key,omitempty"`
	CreatedTime int64  `json:"created_time,omitempty"`
}

type arkCredentialCreateResponse struct {
	AccessKey   string `json:"access_key"`
	SecretKey   string `json:"secret_key"`
	CreatedTime int64  `json:"created_time"`
}

type arkCredentialRotateRequest struct {
	AccessKey string `json:"access_key"`
}

// GetTokenArkCredential 返回令牌关联的 Ark AccessKey；SecretKey 永不支持二次读取。
func GetTokenArkCredential(c *gin.Context) {
	tokenId, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil || tokenId <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if _, err := model.GetTokenByIds(tokenId, userId); err != nil {
		common.ApiError(c, err)
		return
	}
	credential, err := model.GetArkCredentialByTokenAndUser(tokenId, userId)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiSuccess(c, arkCredentialStatusResponse{Exists: false})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, arkCredentialStatusResponse{
		Exists:      true,
		AccessKey:   credential.AccessKey,
		CreatedTime: credential.CreatedTime,
	})
}

// CreateTokenArkCredential 只允许首次签发，并仅在本次响应中返回 SecretKey。
func CreateTokenArkCredential(c *gin.Context) {
	tokenId, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil || tokenId <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	credential, err := model.CreateArkCredentialForToken(tokenId, userId)
	if errors.Is(err, model.ErrArkCredentialExists) {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, arkCredentialCreateResponse{
		AccessKey:   credential.AccessKey,
		SecretKey:   credential.SecretKey,
		CreatedTime: credential.CreatedTime,
	})
}

// RotateTokenArkCredential 原子轮换令牌关联的 AK/SK，并仅在本次响应中返回新 SecretKey。
func RotateTokenArkCredential(c *gin.Context) {
	tokenId, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	var request arkCredentialRotateRequest
	if err != nil || tokenId <= 0 || c.ShouldBindJSON(&request) != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	request.AccessKey = strings.TrimSpace(request.AccessKey)
	if request.AccessKey == "" || len(request.AccessKey) > 64 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	credential, err := model.RotateArkCredentialForToken(tokenId, userId, request.AccessKey)
	if errors.Is(err, model.ErrArkCredentialChanged) {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUserSecurityAudit(c, userId, "user.ark_credential_rotate", map[string]interface{}{
		"token_id": tokenId,
	})
	common.ApiSuccess(c, arkCredentialCreateResponse{
		AccessKey:   credential.AccessKey,
		SecretKey:   credential.SecretKey,
		CreatedTime: credential.CreatedTime,
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError(common.LogText("failed to get token by key: %s", err.Error()))
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data":    buildTokenUsageData(token),
	})
}

// GetManagedTokenUsage 返回当前用户指定 API Key 的额度快照。
// 认证凭证是个人访问令牌或后台会话，不是被查询的 API Key。
func GetManagedTokenUsage(c *gin.Context) {
	token, ok := getOwnedTokenFromPath(c)
	if !ok {
		return
	}
	data := buildTokenUsageData(token)
	data["token_id"] = token.Id
	common.ApiSuccess(c, data)
}

// GetManagedTokenLogs 按 token_id 返回当前用户 API Key 的用量明细。
// 使用游标分页，不执行 COUNT(*)，单次最多返回 100 条。
func GetManagedTokenLogs(c *gin.Context) {
	token, ok := getOwnedTokenFromPath(c)
	if !ok {
		return
	}
	limit := 50
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > 100 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "limit must be between 1 and 100"})
			return
		}
		limit = parsed
	}
	startTimestamp, ok := parseTokenLogTimestamp(c, "start_timestamp")
	if !ok {
		return
	}
	endTimestamp, ok := parseTokenLogTimestamp(c, "end_timestamp")
	if !ok {
		return
	}
	if startTimestamp != 0 && endTimestamp != 0 && startTimestamp > endTimestamp {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "start_timestamp must not be greater than end_timestamp"})
		return
	}
	cursor, err := decodeTokenLogCursor(c.Query("cursor"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	page, err := model.GetTokenLogsByUserAndID(c.GetInt("id"), token.Id, startTimestamp, endTimestamp, cursor, limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	nextCursor := ""
	if page.HasMore {
		nextCursor, err = encodeTokenLogCursor(page.NextCursor)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	common.ApiSuccess(c, gin.H{
		"items":           page.Logs,
		"limit":           limit,
		"has_more":        page.HasMore,
		"next_cursor":     nextCursor,
		"token_id":        token.Id,
		"start_timestamp": startTimestamp,
		"end_timestamp":   endTimestamp,
	})
}

func AddToken(c *gin.Context) {
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	params := tokenAuditParams(c)
	params["name"] = token.Name
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		common.ApiErrorT(c, "Maximum number of tokens reached ({{max}})", map[string]any{"max": maxTokens})
		return
	}
	if token.Group == "auto" {
		if !setTokenAutoGroups(c, &token, request.AutoGroups.Groups) {
			return
		}
	} else {
		token.CrossGroupRetry = false
		_ = token.SetAutoGroups(nil)
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorT(c, "Failed to generate token")
		common.SysLog(common.LogText("failed to generate token key: %s", err.Error()))
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
		CrossGroupRetry:    token.CrossGroupRetry,
		AutoGroups:         token.AutoGroups,
	}
	cleanToken.AllowUserQuotaQuery = request.AllowUserQuotaQuery == nil || *request.AllowUserQuotaQuery
	err = cleanToken.Insert()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["id"] = cleanToken.Id
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"token_id": cleanToken.Id,
		},
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	err = token.Delete()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	params := tokenAuditParams(c)
	if token.Id > 0 {
		params["id"] = token.Id
	}
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["name"] = cleanToken.Name
	previous := *cleanToken
	if token.Status == common.TokenStatusEnabled {
		if cleanToken.Status == common.TokenStatusExpired && cleanToken.ExpiredTime <= common.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			common.ApiErrorT(c, "Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
			return
		}
		if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !cleanToken.UnlimitedQuota {
			common.ApiErrorT(c, "Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
			return
		}
	}
	if statusOnly != "" {
		cleanToken.Status = token.Status
	} else {
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.RemainQuota = token.RemainQuota
		cleanToken.UnlimitedQuota = token.UnlimitedQuota
		cleanToken.ModelLimitsEnabled = token.ModelLimitsEnabled
		cleanToken.ModelLimits = token.ModelLimits
		cleanToken.AllowIps = token.AllowIps
		if request.AllowUserQuotaQuery != nil {
			cleanToken.AllowUserQuotaQuery = *request.AllowUserQuotaQuery
		}
		cleanToken.Group = token.Group
		cleanToken.CrossGroupRetry = token.CrossGroupRetry
		if token.Group != "auto" {
			cleanToken.CrossGroupRetry = false
			_ = cleanToken.SetAutoGroups(nil)
		} else if request.AutoGroups.Set {
			if !setTokenAutoGroups(c, cleanToken, request.AutoGroups.Groups) {
				return
			}
		}
	}
	err = cleanToken.Update()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["name"] = cleanToken.Name
	if statusOnly != "" {
		params["from"], params["to"] = previous.Status, cleanToken.Status
	} else {
		changedFields := []string{}
		for _, field := range []struct {
			name    string
			changed bool
		}{
			{"name", previous.Name != cleanToken.Name},
			{"expired_time", previous.ExpiredTime != cleanToken.ExpiredTime},
			{"remain_quota", previous.RemainQuota != cleanToken.RemainQuota},
			{"unlimited_quota", previous.UnlimitedQuota != cleanToken.UnlimitedQuota},
			{"model_limits_enabled", previous.ModelLimitsEnabled != cleanToken.ModelLimitsEnabled},
			{"model_limits", previous.ModelLimits != cleanToken.ModelLimits},
			{"allow_ips", (previous.AllowIps == nil) != (cleanToken.AllowIps == nil) ||
				(previous.AllowIps != nil && cleanToken.AllowIps != nil && *previous.AllowIps != *cleanToken.AllowIps)},
			{"allow_user_quota_query", previous.AllowUserQuotaQuery != cleanToken.AllowUserQuotaQuery},
			{"group", previous.Group != cleanToken.Group},
			{"cross_group_retry", previous.CrossGroupRetry != cleanToken.CrossGroupRetry},
			{"auto_groups", previous.AutoGroups != cleanToken.AutoGroups},
		} {
			if field.changed {
				changedFields = append(changedFields, field.name)
			}
		}
		params["changed_fields"] = changedFields
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

// UpdateTokenConfig 只更新请求中显式出现的字段，供个人访问令牌驱动的外部系统使用。
// 额度的 increase/decrease 不在此接口内执行，避免把原子操作误当成普通配置覆盖。
func UpdateTokenConfig(c *gin.Context) {
	request := tokenUpdateRequest{}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	cleanToken, ok := getOwnedTokenFromPath(c)
	if !ok {
		return
	}
	if request.Name != nil && len(*request.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	if request.Status != nil && *request.Status != common.TokenStatusEnabled && *request.Status != common.TokenStatusDisabled {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "status must be enabled or disabled"})
		return
	}
	updateFields := make([]string, 0, 12)
	effectiveUnlimitedQuota := cleanToken.UnlimitedQuota
	if request.UnlimitedQuota != nil {
		effectiveUnlimitedQuota = *request.UnlimitedQuota
	}
	effectiveExpiredTime := cleanToken.ExpiredTime
	if request.ExpiredTime != nil {
		effectiveExpiredTime = *request.ExpiredTime
	}
	effectiveStatus := cleanToken.Status
	if request.Status != nil {
		effectiveStatus = *request.Status
	}
	if effectiveStatus == common.TokenStatusEnabled {
		if cleanToken.Status == common.TokenStatusExpired && effectiveExpiredTime <= common.GetTimestamp() && effectiveExpiredTime != -1 {
			common.ApiErrorI18n(c, i18n.MsgTokenExpiredCannotEnable)
			return
		}
		if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !effectiveUnlimitedQuota {
			common.ApiErrorI18n(c, i18n.MsgTokenExhaustedCannotEable)
			return
		}
	}
	if request.Status != nil {
		cleanToken.Status = *request.Status
		updateFields = append(updateFields, "status")
	}
	if request.Name != nil {
		cleanToken.Name = *request.Name
		updateFields = append(updateFields, "name")
	}
	if request.ExpiredTime != nil {
		cleanToken.ExpiredTime = *request.ExpiredTime
		updateFields = append(updateFields, "expired_time")
	}
	if request.UnlimitedQuota != nil {
		cleanToken.UnlimitedQuota = *request.UnlimitedQuota
		updateFields = append(updateFields, "unlimited_quota")
	}
	if request.ModelLimitsEnabled != nil {
		cleanToken.ModelLimitsEnabled = *request.ModelLimitsEnabled
		updateFields = append(updateFields, "model_limits_enabled")
	}
	if request.ModelLimits != nil {
		cleanToken.ModelLimits = *request.ModelLimits
		updateFields = append(updateFields, "model_limits")
	}
	if request.AllowIps != nil {
		cleanToken.AllowIps = request.AllowIps
		updateFields = append(updateFields, "allow_ips")
	}
	if request.Group != nil {
		cleanToken.Group = *request.Group
		updateFields = append(updateFields, "group")
	}
	if request.CrossGroupRetry != nil {
		cleanToken.CrossGroupRetry = *request.CrossGroupRetry
		updateFields = append(updateFields, "cross_group_retry")
	}
	if cleanToken.Group != "auto" {
		if request.Group != nil || request.CrossGroupRetry != nil || request.AutoGroups.Set {
			cleanToken.CrossGroupRetry = false
			_ = cleanToken.SetAutoGroups(nil)
			if request.CrossGroupRetry == nil {
				updateFields = append(updateFields, "cross_group_retry")
			}
			updateFields = append(updateFields, "auto_groups")
		}
	} else if request.AutoGroups.Set {
		if !setTokenAutoGroups(c, cleanToken, request.AutoGroups.Groups) {
			return
		}
		updateFields = append(updateFields, "auto_groups")
	}
	if len(updateFields) > 0 {
		if err := cleanToken.UpdateFields(updateFields...); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(cleanToken))
}

type tokenQuotaOperationRequest struct {
	Action string `json:"action"`
	Amount *int   `json:"amount"`
}

// UpdateTokenQuota 执行当前用户指定 API Key 的原子额度操作。
// 增加和扣减都必须携带幂等键，避免外部系统重试造成重复改额。
func UpdateTokenQuota(c *gin.Context) {
	token, ok := getOwnedTokenFromPath(c)
	if !ok {
		return
	}
	values := c.Request.Header.Values("Idempotency-Key")
	if len(values) != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Idempotency-Key must be provided exactly once"})
		return
	}
	idempotencyKey := strings.TrimSpace(values[0])
	if idempotencyKey == "" || len(idempotencyKey) > 128 || strings.IndexFunc(idempotencyKey, unicode.IsControl) >= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Idempotency-Key must contain 1 to 128 non-control characters"})
		return
	}
	var request tokenQuotaOperationRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Amount == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "action and amount are required"})
		return
	}
	result, err := model.ApplyTokenQuotaOperation(c.GetInt("id"), token.Id, request.Action, *request.Amount, idempotencyKey)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrTokenQuotaOperationConflict):
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
		case errors.Is(err, model.ErrTokenQuotaOperationInsufficient):
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "insufficient token quota"})
		case errors.Is(err, model.ErrTokenQuotaOperationInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		case errors.Is(err, model.ErrTokenQuotaOperationUnavailable):
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": err.Error()})
		default:
			common.ApiError(c, err)
		}
		return
	}
	common.ApiSuccess(c, gin.H{
		"token_id":     token.Id,
		"action":       result.Operation.Action,
		"amount":       result.Operation.Amount,
		"before_quota": result.Operation.BeforeQuota,
		"after_quota":  result.Operation.AfterQuota,
		"replayed":     result.Replayed,
		"operation_id": result.Operation.ID,
	})
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["count"] = count
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	returnedIDs := make([]int, 0, len(tokens))
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
		returnedIDs = append(returnedIDs, t.Id)
	}
	params["count"] = len(tokens)
	params["returned_ids"] = returnedIDs
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}
