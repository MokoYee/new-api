package ssoprovider

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/personalcredential"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type fixture struct {
	t        *testing.T
	p        *Provider
	db       *gorm.DB
	engine   *gin.Engine
	user     *model.User
	identity service.AuthIdentity
	bearer   string
	client   Client
	secret   string
}

// newFixture 只使用进程内 SQLite 验证行为，不连接开发机或部署环境的数据库。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("SSO_ISSUER", "https://newapi.example/oauth2")
	t.Setenv("SSO_KEY_ENCRYPTION_SECRET", strings.Repeat("s", 32))
	previousDB, previousLogDB, previousRedis, previousMaster, previousCritical := model.DB, model.LOG_DB, common.RedisEnabled, common.IsMasterNode, common.CriticalRateLimitEnable
	previousSecret := common.SessionSecret
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	common.IsMasterNode = true
	common.CriticalRateLimitEnable = false
	common.SessionSecret = strings.Repeat("a", 32)
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.IsMasterNode = previousMaster
		common.CriticalRateLimitEnable = previousCritical
		common.SessionSecret = previousSecret
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.AuthFlow{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.AuditLog{}, &model.UserAccessToken{}))
	require.NoError(t, Migrate(db))
	user := &model.User{Username: "zhangsan", Password: "unused", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	require.NoError(t, db.Create(user).Error)
	now := time.Now().Unix()
	session := model.UserSession{SID: uuid.NewString(), UserID: user.Id, Version: 1, UserAuthVersion: 1, Status: model.UserSessionStatusActive, RefreshHash: digest("unused"), LoginMethod: "password", CreatedAt: now - 60, LastActiveAt: now, ExpiresAt: now + 3600}
	require.NoError(t, db.Create(&session).Error)
	identity := service.AuthIdentity{UserID: user.Id, SessionID: session.SID, SessionVersion: 1, UserAuthVersion: 1}
	bearer, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	secret, err := randomSecret()
	require.NoError(t, err)
	redirects, err := common.Marshal([]string{"https://sub.example/callback"})
	require.NoError(t, err)
	client := Client{ID: "sso_test", Name: "Test application", Description: "Test application", Homepage: "https://sub.example", RedirectURIs: string(redirects), Enabled: true, Revision: 1, SecretHash: digest(secret), CreateKey: uuid.NewString()}
	require.NoError(t, db.Create(&client).Error)
	p := &Provider{db: func() *gorm.DB { return db }}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	p.register(engine.Group(""), engine.Group("/api"))
	return &fixture{t: t, p: p, db: db, engine: engine, user: user, identity: identity, bearer: bearer, client: client, secret: secret}
}
func (f *fixture) request(method, path, contentType, body, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	req.Header.Set("User-Agent", "incremental-sso-test")
	req.RemoteAddr = "192.0.2.10:1234"
	rec := httptest.NewRecorder()
	f.engine.ServeHTTP(rec, req)
	return rec
}
func (f *fixture) start(overrides url.Values) (string, *http.Cookie, string) {
	f.t.Helper()
	verifier := strings.Repeat("v", 43)
	hash := sha256.Sum256([]byte(verifier))
	q := url.Values{"client_id": {f.client.ID}, "redirect_uri": {"https://sub.example/callback"}, "response_type": {"code"}, "scope": {"user"}, "state": {"client-state"}, "nonce": {"client-nonce"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "code_challenge_method": {"S256"}}
	for k, v := range overrides {
		q[k] = v
	}
	rec := f.request("GET", basePath+"/authorize?"+q.Encode(), "", "", "", nil)
	require.Equal(f.t, 302, rec.Code, rec.Body.String())
	target, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(f.t, err)
	cookies := rec.Result().Cookies()
	require.NotEmpty(f.t, cookies)
	require.Equal(f.t, "/oauth2/consent", target.Path)
	assert.Equal(f.t, "/", cookies[0].Path)
	return target.Query().Get("request"), cookies[0], verifier
}
func (f *fixture) consent(raw string, cookie *http.Cookie, allow bool) string {
	f.t.Helper()
	info := f.request("GET", "/api/sso/interaction/"+raw, "", "", f.bearer, cookie)
	require.Equal(f.t, 200, info.Code, info.Body.String())
	var response struct {
		Data struct {
			CSRF     string `json:"csrf_token"`
			Username string `json:"username"`
		}
	}
	require.NoError(f.t, common.Unmarshal(info.Body.Bytes(), &response))
	assert.Equal(f.t, f.user.Username, response.Data.Username)
	body, err := common.Marshal(map[string]any{"allow": allow, "csrf_token": response.Data.CSRF})
	require.NoError(f.t, err)
	decided := f.request("POST", "/api/sso/interaction/"+raw, "application/json", string(body), f.bearer, cookie)
	require.Equal(f.t, 200, decided.Code, decided.Body.String())
	var redirect struct {
		Data struct {
			URI string `json:"redirect_uri"`
		}
	}
	require.NoError(f.t, common.Unmarshal(decided.Body.Bytes(), &redirect))
	return redirect.Data.URI
}
func (f *fixture) exchange(code, verifier string) *httptest.ResponseRecorder {
	values := url.Values{"grant_type": {"authorization_code"}, "client_id": {f.client.ID}, "client_secret": {f.secret}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {"https://sub.example/callback"}}
	return f.request("POST", basePath+"/token", "application/x-www-form-urlencoded", values.Encode(), "", nil)
}

func TestAuthorizationCodeFlowIssuesVerifiedIdentityAndRevokesOnReplay(t *testing.T) {
	f := newFixture(t)
	discovery := f.request("GET", "/oauth2/.well-known/openid-configuration", "", "", "", nil)
	require.Equal(t, http.StatusOK, discovery.Code)
	var metadata struct {
		Issuer        string   `json:"issuer"`
		Authorization string   `json:"authorization_endpoint"`
		Token         string   `json:"token_endpoint"`
		Userinfo      string   `json:"userinfo_endpoint"`
		JWKS          string   `json:"jwks_uri"`
		Scopes        []string `json:"scopes_supported"`
	}
	require.NoError(t, common.Unmarshal(discovery.Body.Bytes(), &metadata))
	assert.Equal(t, "https://newapi.example/oauth2", metadata.Issuer)
	assert.Equal(t, "https://newapi.example/oauth2/authorize", metadata.Authorization)
	assert.Equal(t, "https://newapi.example/oauth2/token", metadata.Token)
	assert.Equal(t, []string{"user", "personal_token"}, metadata.Scopes)
	assert.Empty(t, metadata.Userinfo, "业务用户信息结构不声明为标准 OIDC UserInfo")
	assert.Equal(t, "https://newapi.example/oauth2/jwks", metadata.JWKS)
	assert.Equal(t, http.StatusOK, f.request("GET", "/oauth2/jwks", "", "", "", nil).Code)
	raw, cookie, verifier := f.start(nil)
	redirect, err := url.Parse(f.consent(raw, cookie, true))
	require.NoError(t, err)
	assert.Equal(t, "client-state", redirect.Query().Get("state"))
	assert.Equal(t, "https://newapi.example/oauth2", redirect.Query().Get("iss"))
	code := redirect.Query().Get("code")
	require.NotEmpty(t, code)
	result := f.exchange(code, verifier)
	require.Equal(t, 200, result.Code, result.Body.String())
	var tokens struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
		Scope       string `json:"scope"`
	}
	require.NoError(t, common.Unmarshal(result.Body.Bytes(), &tokens))
	require.NotEmpty(t, tokens.AccessToken)
	assert.Equal(t, "user", tokens.Scope)
	key, kid, err := f.p.signingKey()
	require.NoError(t, err)
	parsed, err := jwt.Parse(tokens.IDToken, func(token *jwt.Token) (any, error) {
		assert.Equal(t, kid, token.Header["kid"])
		return &key.PublicKey, nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("https://newapi.example/oauth2"), jwt.WithAudience(f.client.ID), jwt.WithExpirationRequired())
	require.NoError(t, err)
	claims := parsed.Claims.(jwt.MapClaims)
	assert.Equal(t, subject(f.user.Id), claims["sub"])
	assert.Equal(t, "client-nonce", claims["nonce"])
	assert.Equal(t, "zhangsan", claims["username"])
	assert.NotContains(t, claims, "preferred_username")
	info := f.request("GET", basePath+"/userinfo", "", "", tokens.AccessToken, nil)
	require.Equal(t, 200, info.Code)
	assert.JSONEq(t, `{"id":1,"username":"zhangsan"}`, info.Body.String())
	// 新实例读取相同持久化密钥，重启不会使已有 ID Token 的公钥失效。
	second := &Provider{db: f.p.db}
	_, secondKid, err := second.signingKey()
	require.NoError(t, err)
	assert.Equal(t, kid, secondKid)
	replay := f.exchange(code, verifier)
	assert.Equal(t, 400, replay.Code)
	assert.Equal(t, 401, f.request("GET", basePath+"/userinfo", "", "", tokens.AccessToken, nil).Code)
	var events []Event
	require.NoError(t, f.db.Order("id").Find(&events).Error)
	actions := []string{}
	for _, event := range events {
		actions = append(actions, event.Action)
		assert.Equal(t, f.client.ID, event.ClientID)
		assert.Equal(t, f.user.Id, event.UserID)
		assert.Equal(t, "192.0.2.10", event.IP)
	}
	assert.Equal(t, []string{"consent_viewed", "consent_approved", "token_issued", "code_replayed"}, actions)
	var audits []model.AuditLog
	require.NoError(t, f.db.Find(&audits).Error)
	require.Len(t, audits, 1)
	assert.Equal(t, model.AuditCategorySecurity, audits[0].Category)
	assert.Equal(t, "user.oauth_authorize", audits[0].Action)
	assert.Equal(t, f.user.Id, audits[0].UserId)
	assert.Equal(t, f.user.Role, audits[0].ActorRole)
	assert.Equal(t, "192.0.2.10", audits[0].Ip)
	assert.Equal(t, "incremental-sso-test", audits[0].UserAgent)
	require.NotNil(t, audits[0].Other.Op)
	params, err := common.Marshal(audits[0].Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, `{"client_id":"sso_test","client_name":"Test application"}`, string(params))
	auditJSON, err := common.Marshal(audits)
	require.NoError(t, err)
	for _, sensitive := range []string{code, raw, f.secret, tokens.AccessToken, tokens.IDToken} {
		assert.NotContains(t, string(auditJSON), sensitive)
	}
	encoded, err := common.Marshal(events)
	require.NoError(t, err)
	for _, sensitive := range []string{code, raw, f.secret, tokens.AccessToken, tokens.IDToken} {
		assert.NotContains(t, string(encoded), sensitive)
	}
}

func TestAuthorizationRejectsUnsafeRequests(t *testing.T) {
	f := newFixture(t)
	for _, test := range []struct{ name, key, value string }{
		{"unregistered callback", "redirect_uri", "https://evil.example/callback"},
		{"callback suffix", "redirect_uri", "https://sub.example/callback/evil"},
		{"implicit flow", "response_type", "token"},
		{"PKCE downgrade", "code_challenge_method", "plain"},
		{"missing PKCE", "code_challenge", ""},
		{"unknown scope", "scope", "user admin"},
		{"missing scope", "scope", ""},
		{"missing user permission", "scope", "personal_token"},
		{"old openid scope", "scope", "openid"},
		{"old profile scope", "scope", "profile"},
		{"old combined scopes", "scope", "openid profile"},
		{"personal token permission disabled", "scope", "user personal_token"},
		{"missing state", "state", ""},
		{"unsupported request object", "request", "signed-request"},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifier := strings.Repeat("v", 43)
			sum := sha256.Sum256([]byte(verifier))
			q := url.Values{"client_id": {f.client.ID}, "redirect_uri": {"https://sub.example/callback"}, "response_type": {"code"}, "scope": {"user"}, "state": {"client-state"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
			q.Set(test.key, test.value)
			rec := f.request("GET", basePath+"/authorize?"+q.Encode(), "", "", "", nil)
			assert.Equal(t, 400, rec.Code)
			assert.Empty(t, rec.Header().Get("Location"))
		})
	}
}

func TestConsentRequiresBoundBrowserSessionAndCSRFAndSupportsDenial(t *testing.T) {
	f := newFixture(t)
	raw, cookie, _ := f.start(nil)
	assert.Equal(t, 401, f.request("GET", "/api/sso/interaction/"+raw, "", "", "", cookie).Code)
	assert.Equal(t, 400, f.request("GET", "/api/sso/interaction/"+raw, "", "", f.bearer, nil).Code)
	require.Equal(t, 200, f.request("GET", "/api/sso/interaction/"+raw, "", "", f.bearer, cookie).Code)
	assert.Equal(t, 400, f.request("POST", "/api/sso/interaction/"+raw, "application/json", `{"allow":true,"csrf_token":"bad"}`, f.bearer, cookie).Code)
	req := httptest.NewRequest("POST", "/api/sso/interaction/"+raw, bytes.NewBufferString(`{"allow":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.bearer)
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(cookie)
	blocked := httptest.NewRecorder()
	f.engine.ServeHTTP(blocked, req)
	assert.Equal(t, 403, blocked.Code)
	target, err := url.Parse(f.consent(raw, cookie, false))
	require.NoError(t, err)
	assert.Equal(t, "access_denied", target.Query().Get("error"))
	assert.Empty(t, target.Query().Get("code"))
	assert.Equal(t, 400, f.request("GET", "/api/sso/interaction/"+raw, "", "", f.bearer, cookie).Code)
	var count int64
	require.NoError(t, f.db.Model(&model.AuditLog{}).Count(&count).Error)
	assert.Zero(t, count, "failed and denied authorizations must not create a success audit")
}

func TestTokenExchangeRejectsWrongBindingsExpiryAndRevokedSession(t *testing.T) {
	for _, scenario := range []string{"verifier", "redirect", "expiry", "session", "disabled", "client revision", "client secret"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			raw, cookie, verifier := f.start(nil)
			target, err := url.Parse(f.consent(raw, cookie, true))
			require.NoError(t, err)
			code := target.Query().Get("code")
			switch scenario {
			case "verifier":
				verifier = strings.Repeat("w", 43)
			case "redirect":
				require.NoError(t, f.db.Model(&Flow{}).Where("code_hash = ?", digest(code)).Update("redirect_uri", "https://other.example").Error)
			case "expiry":
				require.NoError(t, f.db.Model(&Flow{}).Where("code_hash = ?", digest(code)).Update("expires_at", time.Now().Unix()-1).Error)
			case "session":
				require.NoError(t, f.db.Model(&model.UserSession{}).Where("sid = ?", f.identity.SessionID).Update("revoked_at", time.Now().Unix()).Error)
			case "disabled":
				require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("enabled", false).Error)
			case "client revision":
				require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("revision", 2).Error)
			case "client secret":
				f.secret = strings.Repeat("x", 43)
			}
			result := f.exchange(code, verifier)
			assert.Contains(t, []int{400, 401}, result.Code)
			var count int64
			require.NoError(t, f.db.Model(&AccessToken{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestApplicationManagementUsesRevisionAndDoesNotRevealStoredSecret(t *testing.T) {
	f := newFixture(t)
	body := `{"name":"Another app","description":"","homepage":"https://other.example","logo_url":"","redirect_uris":["https://other.example/callback"],"enabled":true}`
	request := func(method, path, body, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.bearer)
		req.Header.Set("Idempotency-Key", key)
		if method == "POST" || method == "PUT" {
			clientID, action := "", "create"
			if strings.HasSuffix(path, "/secret") {
				clientID = strings.TrimSuffix(strings.TrimPrefix(path, "/api/sso/admin/clients/"), "/secret")
				action = "rotate"
			} else if method == "PUT" {
				clientID = strings.TrimPrefix(path, "/api/sso/admin/clients/")
				action = "update"
			}
			req.Header.Set("X-Security-Proof", f.proof(body, clientID, action))
		}
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		return rec
	}
	key := uuid.NewString()
	created := request("POST", "/api/sso/admin/clients", body, key)
	require.Equal(t, 200, created.Code, created.Body.String())
	var payload struct {
		Data struct {
			Client Client `json:"client"`
			Secret string `json:"client_secret"`
		}
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &payload))
	assert.True(t, strings.HasPrefix(payload.Data.Client.ID, "oauth_"))
	assert.Len(t, payload.Data.Secret, 43)
	replay := request("POST", "/api/sso/admin/clients", body, key)
	require.Equal(t, 200, replay.Code)
	assert.NotContains(t, replay.Body.String(), payload.Data.Secret)
	list := request("GET", "/api/sso/admin/clients", "", "")
	assert.NotContains(t, list.Body.String(), payload.Data.Secret)
	assert.NotContains(t, list.Body.String(), digest(payload.Data.Secret))
	var count int64
	require.NoError(t, f.db.Model(&Client{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
	updated := strings.TrimSuffix(body, "}") + `,"revision":1}`
	assert.Equal(t, 200, request("PUT", "/api/sso/admin/clients/"+payload.Data.Client.ID, updated, "").Code)
	assert.Equal(t, 409, request("PUT", "/api/sso/admin/clients/"+payload.Data.Client.ID, updated, "").Code)
	rotationKey := uuid.NewString()
	first := request("POST", "/api/sso/admin/clients/"+f.client.ID+"/secret", `{}`, rotationKey)
	require.Equal(t, 200, first.Code)
	repeated := request("POST", "/api/sso/admin/clients/"+f.client.ID+"/secret", `{}`, rotationKey)
	require.Equal(t, 200, repeated.Code)
	require.NoError(t, common.Unmarshal(first.Body.Bytes(), &payload))
	assert.NotContains(t, repeated.Body.String(), payload.Data.Secret)
	require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.user.Id).Update("role", common.RoleCommonUser).Error)
	assert.Equal(t, 403, request("GET", "/api/sso/admin/clients", "", "").Code)
}

// 本期只开放管理员授权日志；个人授权管理接口不注册。
func TestAdminEventsAreFilteredAndPersonalEndpointsAreUnavailable(t *testing.T) {
	f := newFixture(t)
	now := time.Now().Unix()
	require.NoError(t, f.db.Create(&[]Event{
		{ClientID: f.client.ID, UserID: f.user.Id, Username: f.user.Username, Action: "consent_approved", CreatedAt: now},
		{ClientID: "another_client", UserID: 999, Username: "other", Action: "consent_denied", CreatedAt: now},
	}).Error)
	all := f.request("GET", "/api/sso/admin/events", "", "", f.bearer, nil)
	require.Equal(t, http.StatusOK, all.Code)
	assert.Contains(t, all.Body.String(), `"username":"other"`)
	filtered := f.request("GET", "/api/sso/admin/events?client_id="+f.client.ID+"&username="+f.user.Username+"&action=consent_approved", "", "", f.bearer, nil)
	require.Equal(t, http.StatusOK, filtered.Code)
	assert.Contains(t, filtered.Body.String(), `"username":"zhangsan"`)
	assert.NotContains(t, filtered.Body.String(), `"username":"other"`)
	assert.Equal(t, http.StatusNotFound, f.request("GET", "/api/sso/self/events", "", "", f.bearer, nil).Code)
	assert.Equal(t, http.StatusNotFound, f.request("POST", "/api/sso/self/clients/"+f.client.ID+"/revoke", "application/json", "{}", f.bearer, nil).Code)
}

// proof 构造现有安全验证流程签发的真实一次性凭证，不绕过消费与绑定校验。
func (f *fixture) proof(body, clientID, action string) string {
	f.t.Helper()
	context, err := common.Marshal(service.SSOClientVerificationContext{ClientID: clientID, Action: action, PayloadHash: digest(body)})
	require.NoError(f.t, err)
	binding, err := service.BindVerificationOperation(service.VerificationOperation{Scope: service.VerificationScopeSSOClientManage, Context: context})
	require.NoError(f.t, err)
	proof, err := service.CompleteSecurityVerification(f.identity, binding, service.VerificationMethodPassword)
	require.NoError(f.t, err)
	return proof.ProofToken
}

func TestAdminWritesRequireOneUseProofBoundToExactPayloadAndClient(t *testing.T) {
	f := newFixture(t)
	body := `{"name":"Another app","description":"","homepage":"https://other.example","logo_url":"","redirect_uris":["https://other.example/callback"],"enabled":true}`
	send := func(payload, proof string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/sso/admin/clients", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.bearer)
		req.Header.Set("Idempotency-Key", uuid.NewString())
		req.Header.Set("X-Security-Proof", proof)
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		return rec
	}
	assert.Equal(t, 403, send(body, "").Code)
	proof := f.proof(body, "", "create")
	assert.Equal(t, 403, send(strings.Replace(body, "Another app", "Injected app", 1), proof).Code)
	assert.Equal(t, 200, send(body, proof).Code)
	assert.Equal(t, 403, send(body, proof).Code)
	var count int64
	require.NoError(t, f.db.Model(&Client{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}

func TestConcurrentCodeRedemptionHasOnlyOneIssuance(t *testing.T) {
	f := newFixture(t)
	raw, cookie, verifier := f.start(nil)
	target, err := url.Parse(f.consent(raw, cookie, true))
	require.NoError(t, err)
	code := target.Query().Get("code")
	results := make(chan int, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() { results <- f.exchange(code, verifier).Code })
	}
	group.Wait()
	close(results)
	statuses := []int{}
	for status := range results {
		statuses = append(statuses, status)
	}
	assert.ElementsMatch(t, []int{200, 400}, statuses)
	var rows []AccessToken
	require.NoError(t, f.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.NotZero(t, rows[0].RevokedAt, "successful concurrent replay must revoke the first issued token")
}

func TestBasicClientAuthenticationAndRFC7009Revocation(t *testing.T) {
	f := newFixture(t)
	raw, cookie, verifier := f.start(nil)
	target, err := url.Parse(f.consent(raw, cookie, true))
	require.NoError(t, err)
	exchange := url.Values{"grant_type": {"authorization_code"}, "redirect_uri": {"https://sub.example/callback"}, "code": {target.Query().Get("code")}, "code_verifier": {verifier}}
	send := func(path string, values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(f.client.ID, f.secret)
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		return rec
	}
	result := send(basePath+"/token", exchange)
	require.Equal(t, 200, result.Code, result.Body.String())
	var tokens struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	require.NoError(t, common.Unmarshal(result.Body.Bytes(), &tokens))
	assert.Equal(t, 401, f.request("GET", "/api/sso/admin/clients", "", "", tokens.AccessToken, nil).Code)
	assert.Equal(t, 401, f.request("GET", "/api/sso/admin/clients", "", "", tokens.IDToken, nil).Code)
	assert.Equal(t, 200, send(basePath+"/revoke", url.Values{"token": {tokens.AccessToken}}).Code)
	assert.Equal(t, 200, send(basePath+"/revoke", url.Values{"token": {tokens.AccessToken}}).Code)
	assert.Equal(t, 401, f.request("GET", basePath+"/userinfo", "", "", tokens.AccessToken, nil).Code)
}

// delegatedToken 使用指定权限完整经过正常登录授权与授权码交换，验证实际授予范围。
func (f *fixture) delegatedToken(scope string) string {
	f.t.Helper()
	raw, cookie, verifier := f.start(url.Values{"scope": {scope}})
	redirect, err := url.Parse(f.consent(raw, cookie, true))
	require.NoError(f.t, err)
	response := f.exchange(redirect.Query().Get("code"), verifier)
	require.Equal(f.t, 200, response.Code, response.Body.String())
	var tokens struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
		ExpiresIn   int    `json:"expires_in"`
	}
	require.NoError(f.t, common.Unmarshal(response.Body.Bytes(), &tokens))
	require.Equal(f.t, 900, tokens.ExpiresIn)
	require.Equal(f.t, scope, tokens.Scope)
	return tokens.AccessToken
}

func (f *fixture) personalRequest(path, token, key, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest("POST", basePath+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	f.engine.ServeHTTP(response, req)
	return response
}

func TestPersonalTokenRemovedEndpointsCannotChangeCredential(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("allow_personal_token", true).Error)
	token := f.delegatedToken("user personal_token")
	require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.user.Id).Update("access_token", "existing-personal-token").Error)
	assert.Equal(t, http.StatusNotFound, f.request("GET", basePath+"/personal-token", "", "", token, nil).Code)
	assert.Equal(t, http.StatusNotFound, f.personalRequest("/personal-token/regenerate", token, uuid.NewString(), "{}").Code)
	assert.Equal(t, http.StatusBadRequest, f.personalRequest("/personal-token", token, uuid.NewString(), `{"action":"regenerate"}`).Code)
	var user model.User
	require.NoError(t, f.db.First(&user, f.user.Id).Error)
	assert.Equal(t, "existing-personal-token", user.GetAccessToken())
}

func TestPersonalTokenDefaultPermissionAndOrdinaryAuthorization(t *testing.T) {
	f := newFixture(t)
	ordinary := f.delegatedToken("user")
	assert.Equal(t, 403, f.personalRequest("/personal-token", ordinary, uuid.NewString(), "{}").Code)
	require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Updates(map[string]any{"allow_personal_token": true, "revision": 2}).Error)
	// 管理员配置变更不会升级已签发的旧凭据。
	assert.Equal(t, 401, f.personalRequest("/personal-token", ordinary, uuid.NewString(), "{}").Code)
	// 管理员开通只是申请上限，仅请求 user 的授权不能获得个人令牌能力。
	infoOnly := f.delegatedToken("user")
	denied := f.personalRequest("/personal-token", infoOnly, uuid.NewString(), "{}")
	assert.Equal(t, http.StatusForbidden, denied.Code)
	assert.JSONEq(t, `{"error":"insufficient_scope"}`, denied.Body.String())
	info := f.request("GET", basePath+"/userinfo", "", "", infoOnly, nil)
	require.Equal(t, http.StatusOK, info.Code)
	assert.JSONEq(t, `{"id":1,"username":"zhangsan"}`, info.Body.String())
	var before model.User
	require.NoError(t, f.db.First(&before, f.user.Id).Error)
	assert.Empty(t, before.GetAccessToken())
	delegated := f.delegatedToken("user personal_token")
	var token AccessToken
	require.NoError(t, f.db.Where("hash = ?", digest(delegated)).First(&token).Error)
	assert.Equal(t, "user personal_token", token.Scope)
	response := f.personalRequest("/personal-token", delegated, uuid.NewString(), "{}")
	require.Equal(t, 200, response.Code, response.Body.String())
	var result personalcredential.Result
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.Len(t, result.Token, len(model.AccessTokenPrefix)+43)
	assert.True(t, strings.HasPrefix(result.Token, model.AccessTokenPrefix))
	assert.True(t, result.Created)
	assert.Equal(t, oauthPersonalTokenScopes, result.Scopes)
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	stored, err := model.FindUserAccessTokenByHash(model.AccessTokenFingerprint(result.Token))
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, f.user.Id, stored.UserId)
	assert.Zero(t, stored.ExpiresAt)
	assert.Equal(t, oauthPersonalTokenScopes, stored.GetScopes())
	second := f.personalRequest("/personal-token", delegated, uuid.NewString(), "{}")
	assert.Equal(t, http.StatusOK, second.Code, second.Body.String())
	assert.NotContains(t, second.Body.String(), result.Token)
	assert.Equal(t, 200, f.request("GET", basePath+"/userinfo", "", "", delegated, nil).Code)
}

func TestPersonalTokenCreateIdempotencyIsolationAndAudit(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("allow_personal_token", true).Error)
	token := f.delegatedToken("user personal_token")
	key := uuid.NewString()
	created := f.personalRequest("/personal-token", token, key, "{}")
	require.Equal(t, 200, created.Code, created.Body.String())
	var first struct {
		Token    string `json:"personal_token"`
		Created  bool   `json:"created"`
		Replayed bool   `json:"replayed"`
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &first))
	require.Len(t, first.Token, len(model.AccessTokenPrefix)+43)
	assert.True(t, first.Created)
	owner, err := model.FindUserAccessTokenByHash(model.AccessTokenFingerprint(first.Token))
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, f.user.Id, owner.UserId)
	replay := f.personalRequest("/personal-token", token, key, "{}")
	require.Equal(t, http.StatusConflict, replay.Code, replay.Body.String())
	assert.JSONEq(t, `{"error":"credential_unavailable"}`, replay.Body.String())
	ensure := f.personalRequest("/personal-token", token, uuid.NewString(), "{}")
	require.Equal(t, 200, ensure.Code)
	assert.NotContains(t, ensure.Body.String(), first.Token)
	assert.Equal(t, 400, f.personalRequest("/personal-token", token, "", "{}").Code)
	assert.Equal(t, 400, f.personalRequest("/personal-token", token, uuid.NewString(), `{"user_id":999}`).Code)
	assert.Equal(t, 400, f.personalRequest("/personal-token?user_id=999", token, uuid.NewString(), "{}").Code)
	other := model.User{Username: "other", AffCode: "other", Status: common.UserStatusEnabled}
	require.NoError(t, f.db.Create(&other).Error)
	var saved model.User
	require.NoError(t, f.db.First(&saved, other.Id).Error)
	assert.Empty(t, saved.GetAccessToken())
	var events []Event
	require.NoError(t, f.db.Where("action LIKE ?", "personal_token_%").Find(&events).Error)
	require.Len(t, events, 2)
	for _, event := range events {
		assert.Equal(t, f.user.Id, event.UserID)
		assert.Positive(t, event.TokenID)
		assert.Len(t, event.TokenRef, 64)
		assert.NotEmpty(t, event.IdempotencyKeyHash)
	}
	encoded, err := common.Marshal(events)
	require.NoError(t, err)
	for _, secret := range []string{first.Token, token, f.secret} {
		assert.NotContains(t, string(encoded), secret)
	}
	assert.False(t, f.db.Migrator().HasTable("sso_oauth_personal_tokens"))
	assert.False(t, f.db.Migrator().HasTable("sso_oauth_personal_token_operations"))
}

func TestPersonalTokenRechecksExpiryRevocationAndClientPermission(t *testing.T) {
	for _, scenario := range []string{"expired", "revoked", "permission", "disabled", "session", "user"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("allow_personal_token", true).Error)
			token := f.delegatedToken("user personal_token")
			switch scenario {
			case "expired":
				require.NoError(t, f.db.Model(&AccessToken{}).Where("hash = ?", digest(token)).Update("expires_at", time.Now().Unix()-1).Error)
			case "revoked":
				require.NoError(t, f.db.Model(&AccessToken{}).Where("hash = ?", digest(token)).Update("revoked_at", time.Now().Unix()).Error)
			case "permission":
				require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("allow_personal_token", false).Error)
			case "disabled":
				require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("enabled", false).Error)
			case "session":
				require.NoError(t, f.db.Model(&model.UserSession{}).Where("sid = ?", f.identity.SessionID).Update("revoked_at", time.Now().Unix()).Error)
			case "user":
				require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.user.Id).Update("status", common.UserStatusDisabled).Error)
			}
			response := f.personalRequest("/personal-token", token, uuid.NewString(), "{}")
			assert.Contains(t, []int{401, 403}, response.Code)
			var count int64
			require.NoError(t, f.db.Model(&model.UserAccessToken{}).Where("user_id = ?", f.user.Id).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestPersonalTokenConcurrentCreateUsesOneTimePlaintext(t *testing.T) {
	for _, scenario := range []string{"same key", "different keys"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("allow_personal_token", true).Error)
			token := f.delegatedToken("user personal_token")
			key := uuid.NewString()
			keys := []string{key, key}
			if scenario == "different keys" {
				keys[1] = uuid.NewString()
			}
			responses := make(chan *httptest.ResponseRecorder, 2)
			var group sync.WaitGroup
			for _, requestKey := range keys {
				group.Go(func() { responses <- f.personalRequest("/personal-token", token, requestKey, "{}") })
			}
			group.Wait()
			close(responses)
			createdTokens := []string{}
			created := 0
			for response := range responses {
				if response.Code == 200 {
					var result personalcredential.Result
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					require.Len(t, result.Token, len(model.AccessTokenPrefix)+43)
					createdTokens = append(createdTokens, result.Token)
					created++
				} else {
					assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
					assert.JSONEq(t, `{"error":"credential_unavailable"}`, response.Body.String())
				}
			}
			expectedCreated := 1
			if scenario == "different keys" {
				expectedCreated = 2
			}
			assert.Equal(t, expectedCreated, created)
			if scenario == "same key" {
				assert.Len(t, createdTokens, 1)
			}
			if scenario == "different keys" {
				assert.Len(t, createdTokens, 2)
				assert.NotEqual(t, createdTokens[0], createdTokens[1])
			}
			var count int64
			require.NoError(t, f.db.Model(&Event{}).Where("action = ?", "personal_token_create").Count(&count).Error)
			expected := 1
			if scenario == "different keys" {
				expected = 2
			}
			assert.EqualValues(t, expected, count)
		})
	}
}

func TestPersonalTokenWriteRollsBackWhenAuditFails(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.db.Model(&Client{}).Where("id = ?", f.client.ID).Update("allow_personal_token", true).Error)
	token := f.delegatedToken("user personal_token")
	require.NoError(t, f.db.Migrator().DropTable(&Event{}))
	failed := f.personalRequest("/personal-token", token, uuid.NewString(), "{}")
	assert.Equal(t, 500, failed.Code)
	var count int64
	assert.False(t, f.db.Migrator().HasTable(&Event{}))
	require.NoError(t, f.db.Model(&model.UserAccessToken{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestClientNamesAreUniqueOnCreateAndEdit(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, Migrate(f.db))
	send := func(method, id, name string, revision int64, key string) *httptest.ResponseRecorder {
		input := clientInput{Name: name, RedirectURIs: []string{"https://app.example/callback"}, Enabled: true, Revision: revision}
		body, err := common.Marshal(input)
		require.NoError(t, err)
		path, action := "/api/sso/admin/clients", "create"
		if method == "PUT" {
			path += "/" + id
			action = "update"
		}
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+f.bearer)
		request.Header.Set("Idempotency-Key", key)
		request.Header.Set("X-Security-Proof", f.proof(string(body), id, action))
		response := httptest.NewRecorder()
		f.engine.ServeHTTP(response, request)
		return response
	}
	duplicate := send("POST", "", "  "+f.client.Name+"  ", 0, uuid.NewString())
	assert.Equal(t, 409, duplicate.Code)
	assert.Contains(t, duplicate.Body.String(), "Application name already exists")
	key := uuid.NewString()
	created := send("POST", "", "Another application", 0, key)
	require.Equal(t, 200, created.Code, created.Body.String())
	// 同一创建请求仍可以幂等重试，不被重名校验误拒绝。
	assert.Equal(t, 200, send("POST", "", "Another application", 0, key).Code)
	var payload struct {
		Data struct {
			Client Client `json:"client"`
		}
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &payload))
	id := payload.Data.Client.ID
	assert.Equal(t, 200, send("PUT", id, "Another application", 1, "").Code)
	collision := send("PUT", id, f.client.Name, 2, "")
	assert.Equal(t, 409, collision.Code)
	assert.Contains(t, collision.Body.String(), "Application name already exists")
	var unchanged Client
	require.NoError(t, f.db.First(&unchanged, "id = ?", id).Error)
	assert.Equal(t, "Another application", unchanged.Name)
	assert.EqualValues(t, 2, unchanged.Revision)
	// 直接写库也不能绕过唯一约束。
	other := f.client
	other.ID = "sso_collision"
	other.CreateKey = uuid.NewString()
	assert.Error(t, f.db.Create(&other).Error)
}
