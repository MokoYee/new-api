package middleware

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	arkMaterialSignatureAlgorithm = "HMAC-SHA256"
	arkMaterialRegion             = "cn-beijing"
	arkMaterialService            = "ark"
	arkMaterialCredentialTerminal = "request"
	arkMaterialTimestampLayout    = "20060102T150405Z"
	arkMaterialSignatureMaxSkew   = 15 * time.Minute
	arkMaterialAuthorizationLimit = 4096
)

var requiredArkMaterialSignedHeaders = map[string]struct{}{
	"content-type":     {},
	"host":             {},
	"x-content-sha256": {},
	"x-date":           {},
}

type arkMaterialAuthorization struct {
	accessKey     string
	credentialDay string
	region        string
	service       string
	terminal      string
	signedHeaders []string
	signature     []byte
}

type arkMaterialAuthError struct {
	statusCode int
	code       string
	message    string
}

func (e *arkMaterialAuthError) Error() string {
	if e == nil {
		return ""
	}
	return e.code
}

// VideoMaterialAuthDispatch 为 Ark Action 素材接口选择 Bearer 或 AK/SK 认证。
// 两种凭证认证成功后都会进入同一统一素材链路，并复用同一套 Token 权限语义。
func VideoMaterialAuthDispatch() gin.HandlerFunc {
	return func(c *gin.Context) {
		authorizationValues := c.Request.Header.Values("Authorization")
		if len(authorizationValues) != 1 {
			abortInvalidVideoMaterialAuthorization(c)
			return
		}
		authorization := strings.TrimSpace(authorizationValues[0])
		fields := strings.Fields(authorization)
		if len(fields) < 2 {
			abortInvalidVideoMaterialAuthorization(c)
			return
		}

		switch {
		case strings.EqualFold(fields[0], "Bearer"):
			if len(fields) != 2 || strings.ContainsAny(fields[1], ",\r\n") {
				abortInvalidVideoMaterialAuthorization(c)
				return
			}
			common.SetContextKey(c, constant.ContextKeyUnifiedVideoMaterial, true)
			TokenAuth()(c)
		case strings.EqualFold(fields[0], arkMaterialSignatureAlgorithm):
			if authErr := authenticateArkVideoMaterial(c, authorization, time.Now()); authErr != nil {
				abortArkMaterialAuth(c, authErr)
				return
			}
			if c.IsAborted() {
				return
			}
			common.SetContextKey(c, constant.ContextKeyUnifiedVideoMaterial, true)
			common.SetContextKey(c, constant.ContextKeyVolcArkVideoMaterial, true)
			c.Next()
		default:
			abortInvalidVideoMaterialAuthorization(c)
		}
	}
}

func abortInvalidVideoMaterialAuthorization(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
		"error": gin.H{
			"message": "invalid authorization scheme",
			"type":    "authentication_error",
		},
	})
}

func authenticateArkVideoMaterial(c *gin.Context, authorization string, now time.Time) *arkMaterialAuthError {
	parsed, authErr := parseArkMaterialAuthorization(authorization)
	if authErr != nil {
		return authErr
	}
	// Region 参与 HMAC 作用域计算，并用于统一素材渠道路由。客户端传入值只
	// 保存在本次请求上下文中，不能作为上游请求头或 Body 参数透传。
	common.SetContextKey(c, constant.ContextKeyVideoMaterialRequestRegion, parsed.region)

	credential, err := model.GetArkCredentialByAccessKey(parsed.accessKey)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newArkMaterialAuthError(http.StatusUnauthorized, "InvalidAccessKey", "The Access Key is invalid.")
		}
		common.SysLog("Ark material credential lookup failed: " + err.Error())
		return newArkMaterialAuthError(http.StatusInternalServerError, "InternalError", "The authentication service is temporarily unavailable.")
	}
	if credential == nil || credential.TokenId <= 0 || credential.SecretKey == "" {
		return newArkMaterialAuthError(http.StatusUnauthorized, "InvalidAccessKey", "The Access Key is invalid.")
	}

	if authErr = verifyArkMaterialSignature(c, parsed, credential.SecretKey, now); authErr != nil {
		return authErr
	}

	token, err := model.ValidateUserTokenById(credential.TokenId)
	if err != nil {
		if errors.Is(err, model.ErrDatabase) {
			common.SysLog("Ark material token lookup failed: " + err.Error())
			return newArkMaterialAuthError(http.StatusInternalServerError, "InternalError", "The authentication service is temporarily unavailable.")
		}
		return newArkMaterialAuthError(http.StatusUnauthorized, "InvalidAccessKey", "The Access Key is invalid.")
	}
	if token == nil || token.UserId != credential.UserId {
		return newArkMaterialAuthError(http.StatusUnauthorized, "InvalidAccessKey", "The Access Key is invalid.")
	}

	if failure := setupAuthenticatedTokenContext(c, token); failure != nil {
		if failure.statusCode >= http.StatusInternalServerError {
			return newArkMaterialAuthError(failure.statusCode, "InternalError", "The authentication service is temporarily unavailable.")
		}
		return newArkMaterialAuthError(failure.statusCode, "AccessDenied", failure.message)
	}
	if c.IsAborted() {
		// 共享 Token 上下文若已经终止并写出响应，调用方只需停止链路，禁止再次写 Ark 错误信封。
		return nil
	}
	return nil
}

func parseArkMaterialAuthorization(value string) (*arkMaterialAuthorization, *arkMaterialAuthError) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > arkMaterialAuthorizationLimit || strings.ContainsAny(value, "\r\n") {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header is invalid.")
	}
	algorithm, attributes, found := strings.Cut(value, " ")
	if !found || !strings.EqualFold(algorithm, arkMaterialSignatureAlgorithm) || strings.TrimSpace(attributes) == "" {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header is invalid.")
	}

	parts := strings.Split(attributes, ",")
	if len(parts) != 3 {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header is invalid.")
	}
	values := make(map[string]string, len(parts))
	for _, part := range parts {
		name, fieldValue, ok := strings.Cut(strings.TrimSpace(part), "=")
		name = strings.TrimSpace(name)
		fieldValue = strings.TrimSpace(fieldValue)
		if !ok || fieldValue == "" || strings.ContainsAny(fieldValue, " \t") {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header is invalid.")
		}
		if name != "Credential" && name != "SignedHeaders" && name != "Signature" {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header contains unsupported attributes.")
		}
		if _, duplicate := values[name]; duplicate {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header contains duplicate attributes.")
		}
		values[name] = fieldValue
	}
	if len(values) != 3 {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The Authorization header is incomplete.")
	}

	credentialParts := strings.Split(values["Credential"], "/")
	if len(credentialParts) != 5 || len(credentialParts[0]) < 4 || len(credentialParts[0]) > 128 {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidCredential", "The credential scope is invalid.")
	}
	for _, part := range credentialParts {
		if part == "" {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidCredential", "The credential scope is invalid.")
		}
	}
	credentialDay := credentialParts[1]
	if len(credentialDay) != 8 || !isArkMaterialDecimal(credentialDay) {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidCredential", "The credential scope date is invalid.")
	}
	if !isArkMaterialRegion(credentialParts[2]) {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The credential scope region is invalid.")
	}

	signedHeaders := strings.Split(values["SignedHeaders"], ";")
	if len(signedHeaders) == 0 {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "SignedHeaders is required.")
	}
	seen := make(map[string]struct{}, len(signedHeaders))
	for _, header := range signedHeaders {
		if !validArkMaterialSignedHeaderName(header) {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "SignedHeaders contains an invalid header name.")
		}
		if _, duplicate := seen[header]; duplicate {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "SignedHeaders contains duplicate headers.")
		}
		seen[header] = struct{}{}
	}
	sortedHeaders := append([]string(nil), signedHeaders...)
	sort.Strings(sortedHeaders)
	if strings.Join(sortedHeaders, ";") != values["SignedHeaders"] {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "SignedHeaders must be lowercase, unique, and sorted.")
	}
	for required := range requiredArkMaterialSignedHeaders {
		if _, ok := seen[required]; !ok {
			return nil, newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "Required signed request headers are missing.")
		}
	}

	signature, err := hex.DecodeString(values["Signature"])
	if err != nil || len(signature) != sha256.Size {
		return nil, newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "The request signature is invalid.")
	}

	return &arkMaterialAuthorization{
		accessKey:     credentialParts[0],
		credentialDay: credentialDay,
		region:        credentialParts[2],
		service:       credentialParts[3],
		terminal:      credentialParts[4],
		signedHeaders: signedHeaders,
		signature:     signature,
	}, nil
}

func verifyArkMaterialSignature(c *gin.Context, parsed *arkMaterialAuthorization, secretKey string, now time.Time) *arkMaterialAuthError {
	if c == nil || c.Request == nil || c.Request.URL == nil || parsed == nil || secretKey == "" {
		return newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "Required signed request information is missing.")
	}
	if parsed.service != arkMaterialService || parsed.terminal != arkMaterialCredentialTerminal {
		return newArkMaterialAuthError(http.StatusBadRequest, "InvalidCredential", "The credential scope is invalid.")
	}

	xDate, headerErr := uniqueArkMaterialHeader(c.Request.Header, "X-Date")
	if headerErr != nil {
		return headerErr
	}
	payloadHashHeader, headerErr := uniqueArkMaterialHeader(c.Request.Header, "X-Content-Sha256")
	if headerErr != nil {
		return headerErr
	}
	if _, headerErr = uniqueArkMaterialHeader(c.Request.Header, "Content-Type"); headerErr != nil {
		return headerErr
	}

	timestamp, err := time.Parse(arkMaterialTimestampLayout, xDate)
	if err != nil || parsed.credentialDay != xDate[:min(len(xDate), 8)] {
		return newArkMaterialAuthError(http.StatusBadRequest, "InvalidTimestamp", "The request timestamp is invalid.")
	}
	now = now.UTC()
	if timestamp.Before(now.Add(-arkMaterialSignatureMaxSkew)) || timestamp.After(now.Add(arkMaterialSignatureMaxSkew)) {
		return newArkMaterialAuthError(http.StatusBadRequest, "InvalidTimestamp", "The request timestamp has expired.")
	}

	storage, err := common.GetBodyStorage(c)
	if err != nil {
		if common.IsRequestBodyTooLargeError(err) {
			return newArkMaterialAuthError(http.StatusRequestEntityTooLarge, "InvalidParameter", "The request body is too large.")
		}
		return newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "The request body could not be read.")
	}
	if _, err = storage.Seek(0, io.SeekStart); err != nil {
		return newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "The request body could not be read.")
	}
	payloadDigest := sha256.New()
	if _, err = io.Copy(payloadDigest, storage); err != nil {
		return newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "The request body could not be read.")
	}
	if _, err = storage.Seek(0, io.SeekStart); err != nil {
		return newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "The request body could not be restored.")
	}
	c.Request.Body = io.NopCloser(storage)

	providedPayloadHash, err := hex.DecodeString(payloadHashHeader)
	if err != nil || len(providedPayloadHash) != sha256.Size || !hmac.Equal(providedPayloadHash, payloadDigest.Sum(nil)) {
		return newArkMaterialAuthError(http.StatusUnauthorized, "SignatureDoesNotMatch", "The request payload hash does not match.")
	}

	canonicalHeaders, authErr := canonicalArkMaterialHeaders(c.Request, parsed.signedHeaders)
	if authErr != nil {
		return authErr
	}
	canonicalURI := c.Request.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalRequest := strings.Join([]string{
		strings.ToUpper(strings.TrimSpace(c.Request.Method)),
		canonicalURI,
		canonicalArkMaterialQuery(c.Request.URL.Query()),
		canonicalHeaders,
		strings.Join(parsed.signedHeaders, ";"),
		payloadHashHeader,
	}, "\n")
	credentialScope := strings.Join([]string{
		parsed.credentialDay,
		parsed.region,
		parsed.service,
		parsed.terminal,
	}, "/")
	canonicalDigest := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		arkMaterialSignatureAlgorithm,
		xDate,
		credentialScope,
		hex.EncodeToString(canonicalDigest[:]),
	}, "\n")

	dateKey := arkMaterialHMACSHA256([]byte(secretKey), parsed.credentialDay)
	regionKey := arkMaterialHMACSHA256(dateKey, parsed.region)
	serviceKey := arkMaterialHMACSHA256(regionKey, parsed.service)
	signingKey := arkMaterialHMACSHA256(serviceKey, parsed.terminal)
	expectedSignature := arkMaterialHMACSHA256(signingKey, stringToSign)
	if !hmac.Equal(expectedSignature, parsed.signature) {
		return newArkMaterialAuthError(http.StatusUnauthorized, "SignatureDoesNotMatch", "The request signature does not match.")
	}
	return nil
}

func uniqueArkMaterialHeader(header http.Header, name string) (string, *arkMaterialAuthError) {
	values := header.Values(name)
	if len(values) == 0 || strings.TrimSpace(values[0]) == "" {
		return "", newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", fmt.Sprintf("The %s header is required.", name))
	}
	if len(values) != 1 || strings.ContainsAny(values[0], "\r\n") {
		return "", newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", fmt.Sprintf("The %s header must be provided exactly once.", name))
	}
	return strings.TrimSpace(values[0]), nil
}

func canonicalArkMaterialHeaders(request *http.Request, signedHeaders []string) (string, *arkMaterialAuthError) {
	var builder strings.Builder
	for _, name := range signedHeaders {
		var values []string
		if name == "host" {
			host := strings.TrimSpace(request.Host)
			if host == "" && request.URL != nil {
				host = strings.TrimSpace(request.URL.Host)
			}
			if host == "" || strings.ContainsAny(host, "\r\n,") {
				return "", newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", "The Host header is required.")
			}
			values = []string{strings.ToLower(host)}
		} else {
			values = request.Header.Values(name)
			if len(values) == 0 {
				return "", newArkMaterialAuthError(http.StatusBadRequest, "MissingRequestInfo", fmt.Sprintf("The signed header %s is missing.", name))
			}
		}
		canonicalValues := make([]string, 0, len(values))
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				return "", newArkMaterialAuthError(http.StatusBadRequest, "InvalidAuthorization", "A signed header contains an invalid value.")
			}
			canonicalValues = append(canonicalValues, strings.Join(strings.Fields(value), " "))
		}
		builder.WriteString(name)
		builder.WriteByte(':')
		builder.WriteString(strings.Join(canonicalValues, ","))
		builder.WriteByte('\n')
	}
	return builder.String(), nil
}

func canonicalArkMaterialQuery(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(values))
	for _, key := range keys {
		items := append([]string(nil), values[key]...)
		sort.Strings(items)
		for _, value := range items {
			parts = append(parts, arkMaterialQueryEscape(key)+"="+arkMaterialQueryEscape(value))
		}
	}
	return strings.Join(parts, "&")
}

func arkMaterialQueryEscape(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func arkMaterialHMACSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

func validArkMaterialSignedHeaderName(name string) bool {
	if name == "" || name == "authorization" {
		return false
	}
	for _, char := range name {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' {
			continue
		}
		return false
	}
	return true
}

func isArkMaterialDecimal(value string) bool {
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func isArkMaterialRegion(value string) bool {
	if len(value) < 1 || len(value) > 63 || value != strings.ToLower(value) {
		return false
	}
	for index := 0; index < len(value); index++ {
		char := value[index]
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || (index > 0 && char == '-') {
			continue
		}
		return false
	}
	return true
}

func newArkMaterialAuthError(statusCode int, code, message string) *arkMaterialAuthError {
	return &arkMaterialAuthError{statusCode: statusCode, code: code, message: message}
}

func abortArkMaterialAuth(c *gin.Context, authErr *arkMaterialAuthError) {
	if authErr == nil {
		authErr = newArkMaterialAuthError(http.StatusInternalServerError, "InternalError", "The authentication service is temporarily unavailable.")
	}
	requestID := strings.TrimSpace(c.GetString(common.RequestIdKey))
	if requestID == "" {
		requestID = common.NewRequestId()
		c.Set(common.RequestIdKey, requestID)
	}
	action := strings.TrimSpace(c.Query("Action"))
	version := strings.TrimSpace(c.Query("Version"))
	if version == "" {
		version = "2024-01-01"
	}
	region := common.GetContextKeyString(c, constant.ContextKeyVideoMaterialRequestRegion)
	if region == "" {
		region = arkMaterialRegion
	}
	payload := dto.VolcArkErrorResponse{ResponseMetadata: dto.VolcArkResponseMetadata{
		RequestID: requestID,
		Action:    action,
		Version:   version,
		Service:   arkMaterialService,
		Region:    region,
		Error: &dto.VolcArkResponseError{
			Code:    authErr.code,
			Message: authErr.message,
		},
	}}
	body, err := common.Marshal(payload)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"ResponseMetadata": gin.H{
				"RequestId": requestID,
				"Action":    action,
				"Version":   version,
				"Service":   arkMaterialService,
				"Region":    region,
				"Error": gin.H{
					"Code":    "InternalError",
					"Message": common.TranslateMessage(c, i18n.MsgDatabaseError),
				},
			},
		})
		return
	}
	c.Data(authErr.statusCode, "application/json; charset=utf-8", body)
	c.Abort()
}
