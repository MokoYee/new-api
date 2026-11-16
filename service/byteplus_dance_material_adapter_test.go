package service

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	videodto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bytePlusDanceTestChannel(baseURL string) *model.Channel {
	channel := &model.Channel{
		Id:   constant.ChannelTypeBytePlusDance,
		Type: constant.ChannelTypeBytePlusDance,
		Key:  "video-key|material-access|material-secret",
	}
	channel.SetSetting(dto.ChannelSettings{
		AssetBaseURL:     baseURL,
		AssetRegion:      "ap-southeast-1",
		AssetProjectName: "production",
	})
	return channel
}

func TestBytePlusMaterialLibraryIdentityExcludesVideoRoutingFields(t *testing.T) {
	adapter := bytePlusDanceVideoMaterialAdapter{}
	first := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
	first.Key = "video-key-2.0|material-access|material-secret"
	first.Models = "doubao-seedance-2-0"
	second := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
	second.Key = "video-key-2.5|material-access|material-secret"
	second.Models = "doubao-seedance-2-5"

	firstIdentity, err := adapter.MaterialLibraryIdentity(first)
	require.NoError(t, err)
	secondIdentity, err := adapter.MaterialLibraryIdentity(second)
	require.NoError(t, err)

	assert.NotEmpty(t, firstIdentity)
	assert.Equal(t, firstIdentity, secondIdentity)
	assert.NotContains(t, firstIdentity, "material-access")
	assert.NotContains(t, firstIdentity, "material-secret")
}

func TestBytePlusMaterialLibraryIdentityIncludesVisibilityNamespace(t *testing.T) {
	adapter := bytePlusDanceVideoMaterialAdapter{}
	base := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
	baseIdentity, err := adapter.MaterialLibraryIdentity(base)
	require.NoError(t, err)

	testCases := []struct {
		name   string
		mutate func(*model.Channel)
	}{
		{name: "material endpoint", mutate: func(channel *model.Channel) {
			channel.SetSetting(dto.ChannelSettings{
				AssetBaseURL:     "https://ark.cn-beijing.volces.com",
				AssetRegion:      "ap-southeast-1",
				AssetProjectName: "production",
			})
		}},
		{name: "region", mutate: func(channel *model.Channel) {
			channel.SetSetting(dto.ChannelSettings{
				AssetBaseURL:     "https://ark.ap-southeast-1.byteplusapi.com",
				AssetRegion:      "cn-beijing",
				AssetProjectName: "production",
			})
		}},
		{name: "project", mutate: func(channel *model.Channel) {
			channel.SetSetting(dto.ChannelSettings{
				AssetBaseURL:     "https://ark.ap-southeast-1.byteplusapi.com",
				AssetRegion:      "ap-southeast-1",
				AssetProjectName: "staging",
			})
		}},
		{name: "material access key", mutate: func(channel *model.Channel) {
			channel.Key = "video-key|other-material-access|material-secret"
		}},
		{name: "material secret key", mutate: func(channel *model.Channel) {
			channel.Key = "video-key|material-access|other-material-secret"
		}},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			candidate := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
			testCase.mutate(candidate)
			identity, identityErr := adapter.MaterialLibraryIdentity(candidate)
			require.NoError(t, identityErr)
			assert.NotEqual(t, baseIdentity, identity)
		})
	}
}

func useBytePlusMaterialTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	originalClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = originalClient })
}

func writeBytePlusMaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

type bytePlusMaterialRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f bytePlusMaterialRoundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// TestBytePlusMaterialQueryNetworkRetries 验证只读查询补偿网络故障，不重复创建或吞掉真实业务响应。
func TestBytePlusMaterialQueryNetworkRetries(t *testing.T) {
	const activeResponse = `{"ResponseMetadata":{},"Result":{"Id":"asset-upstream","Status":"Active"}}`
	for _, test := range []struct {
		name         string
		failures     int
		transportErr error
		partialBody  bool
		httpStatus   int
		body         string
		confirm      bool
		wantCalls    int
	}{
		{name: "EOF_then_active", failures: 2, transportErr: io.EOF, body: activeResponse, wantCalls: 3},
		{name: "third_retry_succeeds", failures: 3, transportErr: io.EOF, body: activeResponse, wantCalls: 4},
		{name: "connection_reset", failures: 1, transportErr: syscall.ECONNRESET, body: activeResponse, wantCalls: 2},
		{name: "network_timeout", failures: 1, transportErr: &net.DNSError{Err: "i/o timeout", IsTimeout: true}, body: activeResponse, wantCalls: 2},
		{name: "truncated_body", failures: 1, partialBody: true, body: activeResponse, wantCalls: 2},
		{name: "exhausted_without_nested_retries", failures: 20, transportErr: io.EOF, confirm: true, wantCalls: 4},
		{name: "certificate_failure", failures: 20, transportErr: x509.UnknownAuthorityError{Cert: &x509.Certificate{}}, wantCalls: 1},
		{name: "unknown_host", failures: 20, transportErr: &net.DNSError{Err: "no such host", IsNotFound: true}, wantCalls: 1},
		{name: "business_rejection", httpStatus: http.StatusBadRequest, body: `{"ResponseMetadata":{"Error":{"Code":"InputImageSensitiveContentDetected","Message":"sensitive image"}}}`, wantCalls: 1},
		{name: "not_found", httpStatus: http.StatusNotFound, body: `{"ResponseMetadata":{"Error":{"Code":"ResourceNotFound","Message":"asset not found"}}}`, wantCalls: 1},
		{name: "server_error", httpStatus: http.StatusBadGateway, body: `{"ResponseMetadata":{"Error":{"Code":"InternalError","Message":"upstream failed"}}}`, wantCalls: 1},
		{name: "invalid_response", body: `{`, wantCalls: 1},
		{name: "failed_asset", body: `{"ResponseMetadata":{},"Result":{"Id":"asset-upstream","Status":"Failed","Error":{"Code":"InputImageSensitiveContentDetected","Message":"sensitive image"}}}`, wantCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			logBuffer := captureVideoMaterialTestLogs(t)
			originalClient := httpClient
			t.Cleanup(func() { httpClient = originalClient })
			calls := 0
			httpClient = &http.Client{Transport: bytePlusMaterialRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				assert.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
				assert.NotEmpty(t, r.Header.Get("Authorization"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, r.Body.Close())
				assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
				if calls <= test.failures && !test.partialBody {
					return nil, test.transportErr
				}
				responseBody := io.NopCloser(strings.NewReader(test.body))
				if calls <= test.failures && test.partialBody {
					responseBody = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
				}
				status := test.httpStatus
				if status == 0 {
					status = http.StatusOK
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: responseBody}, nil
			})}
			ctx := context.WithValue(context.Background(), common.RequestIdKey, "query-network-retry")
			ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "GetAsset")
			adapter := bytePlusDanceVideoMaterialAdapter{}
			channel := bytePlusDanceTestChannel("https://ark.example.com")
			asset := &model.VideoAsset{UpstreamAssetID: "asset-upstream"}
			var binding *videoMaterialAssetBinding
			var adapterErr *videoMaterialAdapterError
			if test.confirm {
				binding, adapterErr = refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, asset, false)
			} else {
				binding, adapterErr = adapter.RefreshAsset(ctx, channel, asset)
			}
			assert.Equal(t, test.wantCalls, calls)
			assert.Equal(t, calls, strings.Count(logBuffer.String(), "material_upstream_response "))
			assert.NotContains(t, logBuffer.String(), "conn_acquisitions=", "新增网络诊断仅用于 CreateAsset")
			if test.body == activeResponse {
				require.Nil(t, adapterErr)
				require.NotNil(t, binding)
				assert.Equal(t, model.VideoAssetStatusCompleted, binding.Status)
				assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
				assert.Contains(t, logBuffer.String(), fmt.Sprintf("attempt=%d ", calls))
			} else if test.name == "failed_asset" {
				require.Nil(t, adapterErr)
				require.NotNil(t, binding)
				assert.Equal(t, "failed", binding.Status)
				assert.Equal(t, "InputImageSensitiveContentDetected", binding.ErrorCode)
			} else {
				require.NotNil(t, adapterErr)
				assert.Nil(t, binding)
				assert.Equal(t, test.confirm, adapterErr.QueryRetriesExhausted)
				if test.httpStatus > 0 {
					assert.Equal(t, test.httpStatus, adapterErr.StatusCode)
					assert.Equal(t, test.body, string(adapterErr.ResponseBody))
				}
			}
		})
	}
}

// TestBytePlusMaterialQuerySharesTimeout 验证重试共用截止时间，预算耗尽或客户端取消后立即停止。
func TestBytePlusMaterialQuerySharesTimeout(t *testing.T) {
	for _, scenario := range []string{"same_deadline", "parent_deadline", "client_timeout", "canceled_backoff", "already_canceled"} {
		t.Run(scenario, func(t *testing.T) {
			originalClient := httpClient
			t.Cleanup(func() { httpClient = originalClient })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if scenario == "parent_deadline" {
				var deadlineCancel context.CancelFunc
				ctx, deadlineCancel = context.WithTimeout(ctx, 20*time.Millisecond)
				defer deadlineCancel()
			}
			if scenario == "already_canceled" {
				cancel()
			}
			calls := 0
			var firstDeadline time.Time
			httpClient = &http.Client{Timeout: time.Second, Transport: bytePlusMaterialRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				require.True(t, ok)
				if calls == 1 {
					firstDeadline = deadline
				} else {
					assert.Equal(t, firstDeadline, deadline, "重试不能重新获得完整客户端超时")
				}
				if scenario == "same_deadline" && calls == 3 {
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"Result":{"Id":"asset-upstream","Status":"Active"}}`))}, nil
				}
				if scenario == "canceled_backoff" {
					cancel()
				}
				if scenario == "parent_deadline" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return nil, io.EOF
			})}
			if scenario == "client_timeout" {
				httpClient.Timeout = 20 * time.Millisecond
			}
			binding, adapterErr := (bytePlusDanceVideoMaterialAdapter{}).RefreshAsset(ctx, bytePlusDanceTestChannel("https://ark.example.com"), &model.VideoAsset{UpstreamAssetID: "asset-upstream"})
			if scenario == "same_deadline" {
				require.Nil(t, adapterErr)
				require.NotNil(t, binding)
				assert.Equal(t, 3, calls)
				return
			}
			require.NotNil(t, adapterErr)
			assert.Nil(t, binding)
			assert.True(t, adapterErr.QueryRetriesExhausted)
			if strings.Contains(scenario, "canceled") {
				assert.ErrorIs(t, adapterErr.Cause, context.Canceled)
			} else {
				assert.ErrorIs(t, adapterErr.Cause, context.DeadlineExceeded)
			}
			if scenario == "already_canceled" {
				assert.Zero(t, calls)
			} else {
				assert.Equal(t, 1, calls)
			}
			if scenario == "parent_deadline" {
				deadline, _ := ctx.Deadline()
				assert.Equal(t, deadline, firstDeadline)
			}
		})
	}
}

// TestBytePlusMaterialWriteNetworkDiagnostics 验证真实连接复用、断连诊断和原有创建语义。
func TestBytePlusMaterialWriteNetworkDiagnostics(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		reuse      bool
		disconnect bool
	}{
		{name: "fresh_connection_EOF", disconnect: true},
		{name: "reused_connection_EOF", reuse: true, disconnect: true},
		{name: "reused_connection_success", reuse: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			logBuffer := captureVideoMaterialTestLogs(t)
			var calls, callerTraceCalls atomic.Int32
			wantCalls := int32(1)
			if scenario.reuse {
				wantCalls++
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count := calls.Add(1)
				assert.Equal(t, "CreateAsset", r.URL.Query().Get("Action"))
				assert.Contains(t, r.Header.Get("Authorization"), "Credential=material-access/")
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"reference","URL":"https://source.example.com/image.png","AssetType":"Image","ProjectName":"production"}`, string(body))
				if scenario.disconnect && count == wantCalls {
					// 真实关闭连接且不发送响应，覆盖 EOF，而不是伪造 HTTP 502。
					hijacker, ok := w.(http.Hijacker)
					require.True(t, ok)
					conn, _, err := hijacker.Hijack()
					require.NoError(t, err)
					require.NoError(t, conn.Close())
					return
				}
				writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"Result":{"Id":"asset-upstream"}}`)
			}))
			t.Cleanup(server.Close)
			useBytePlusMaterialTestClient(t, server)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			t.Cleanup(cancel)
			ctx = context.WithValue(ctx, common.RequestIdKey, "material-network-diagnostics")
			ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "CreateAsset")
			ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				GotConn: func(httptrace.GotConnInfo) { callerTraceCalls.Add(1) },
			})
			adapter := bytePlusDanceVideoMaterialAdapter{}
			channel := bytePlusDanceTestChannel(server.URL)
			input := videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "reference", URL: "https://source.example.com/image.png", AssetType: "Image"}
			if scenario.reuse {
				binding, adapterErr := adapter.CreateAsset(ctx, channel, input)
				require.Nil(t, adapterErr)
				require.NotNil(t, binding)
			}
			binding, adapterErr := adapter.CreateAsset(ctx, channel, input)
			if scenario.disconnect {
				require.NotNil(t, adapterErr)
				assert.ErrorIs(t, adapterErr.Cause, io.EOF)
				assert.True(t, adapterErr.OutcomeUnknown)
				assert.Nil(t, binding)
			} else {
				require.Nil(t, adapterErr)
				require.NotNil(t, binding)
				assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
			}
			assert.Equal(t, wantCalls, calls.Load(), "诊断不能重放素材创建")
			assert.Equal(t, wantCalls, callerTraceCalls.Load(), "调用方已有的跟踪回调必须保留")
			var responseLog string
			for line := range strings.SplitSeq(logBuffer.String(), "\n") {
				if strings.Contains(line, "material_upstream_response ") {
					responseLog = line
				}
			}
			assert.Contains(t, responseLog, "material-network-diagnostics")
			assert.Contains(t, responseLog, fmt.Sprintf("attempt=%d ", wantCalls))
			assert.Contains(t, responseLog, fmt.Sprintf("conn_reused=%t ", scenario.reuse))
			assert.Contains(t, responseLog, "conn_acquisitions=1 ")
			assert.Regexp(t, `deadline_remaining_ms=\d+`, responseLog)
			if scenario.disconnect {
				assert.Contains(t, responseLog, "status_code=0 ")
				assert.Contains(t, responseLog, "first_response_byte_ms=-1 ")
			} else {
				assert.Contains(t, responseLog, "wrote_request=true ")
				assert.Regexp(t, `first_response_byte_ms=\d+`, responseLog)
			}
			for _, secret := range []string{"video-key", "material-secret", "Credential=", "Authorization"} {
				assert.NotContains(t, logBuffer.String(), secret)
			}
		})
	}
}

func TestBytePlusVisualValidationUsesOfficialArkActions(t *testing.T) {
	const bytedToken = "20260929123456C23BA26ABCDEF123456"
	logBuffer := captureVideoMaterialTestLogs(t)
	var resultCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/", r.URL.Path)
		assert.Equal(t, bytePlusMaterialVersion, r.URL.Query().Get("Version"))
		assert.Contains(t, r.Header.Get("Authorization"), "Credential=material-access/")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"CallbackURL":"https://www.example.com/callback","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"BytedToken":"`+bytedToken+`","CallbackURL":"https://www.example.com/callback","H5Link":"https://ark.example.com/verify?byted_token=`+bytedToken+`"}}`)
		case "GetVisualValidateResult":
			assert.JSONEq(t, `{"BytedToken":"`+bytedToken+`","ProjectName":"production"}`, string(body))
			switch resultCalls.Add(1) {
			case 1:
				writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"GroupId":""}}`)
			case 2:
				writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"GroupId":"group-upstream-liveness"}}`)
			default:
				writeBytePlusMaterialResponse(t, w, http.StatusNotFound, `{"ResponseMetadata":{"Error":{"Code":"NotFound.`+bytedToken+`","Message":"`+bytedToken+` not found"}}}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	adapter := bytePlusDanceVideoMaterialAdapter{}
	channel := bytePlusDanceTestChannel(server.URL)
	ctx := WithUnifiedVideoMaterialUpstreamLogging(context.Background(), "VisualValidation")

	session, adapterErr := adapter.CreateVisualValidationSession(ctx, channel, videoMaterialVisualValidationInput{
		CallbackURL: "https://www.example.com/callback", ProjectName: "default",
	})
	require.Nil(t, adapterErr)
	require.NotNil(t, session)
	assert.Equal(t, bytedToken, session.BytedToken)
	assert.Equal(t, "https://www.example.com/callback", session.CallbackURL)

	groupID, adapterErr := adapter.GetVisualValidationResult(ctx, channel, bytedToken, "")
	require.Nil(t, adapterErr)
	assert.Empty(t, groupID)
	groupID, adapterErr = adapter.GetVisualValidationResult(ctx, channel, bytedToken, "client-project")
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-upstream-liveness", groupID)

	assert.EqualValues(t, 2, resultCalls.Load())

	_, adapterErr = adapter.GetVisualValidationResult(ctx, channel, bytedToken, "production")
	require.NotNil(t, adapterErr)
	assert.Equal(t, http.StatusNotFound, adapterErr.StatusCode)
	assert.NotContains(t, adapterErr.Error(), bytedToken)
	var errorResponse bytePlusMaterialEnvelope
	require.NoError(t, common.Unmarshal(adapterErr.ResponseBody, &errorResponse))
	require.NotNil(t, errorResponse.ResponseMetadata.Error)
	assert.Equal(t, "NotFound.20260929123456C23BA26A***********", errorResponse.ResponseMetadata.Error.Code)
	assert.Empty(t, adapterErr.UpstreamCode)
	assert.Empty(t, adapterErr.UpstreamMessage)
	// 当前日志契约对独立凭证字段和错误码中的凭证脱敏，H5 链接及上游消息保留原有行为。
	assert.NotContains(t, logBuffer.String(), `"BytedToken":"`+bytedToken+`"`)
	assert.NotContains(t, logBuffer.String(), `"Code":"NotFound.`+bytedToken+`"`)
}

func TestUnifiedArkSeedanceVisualValidationRegistersTokenScopedGroup(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}))
	var resultCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"BytedToken":"ark-visual-token","H5Link":"https://ark.example.com/verify?byted_token=ark-visual-token"}}`)
		case "GetVisualValidateResult":
			resultCalls.Add(1)
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"GroupId":"upstream-visual-group"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	channel := bytePlusDanceTestChannel(server.URL)
	channel.Id = 196
	channel.Status = common.ChannelStatusEnabled
	channel.Name = "ark-seedance-material"
	channel.Group = "default"
	require.NoError(t, model.DB.Create(channel).Error)

	created, materialErr := CreateUnifiedVideoVisualValidationSession(
		newUnifiedVideoMaterialTestContext(t, 1960, "default"),
		videodto.VolcArkCreateVisualValidateSessionRequest{
			CallbackURL: "https://www.example.com/callback", ProjectName: "production",
		},
	)
	require.Nil(t, materialErr)
	require.NotNil(t, created)
	assert.Equal(t, "ark-visual-token", created.BytedToken)

	foreignResult, materialErr := GetUnifiedVideoVisualValidationResult(
		newUnifiedVideoMaterialTestContext(t, 1961, "default"),
		videodto.VolcArkGetVisualValidateResultRequest{BytedToken: created.BytedToken, ProjectName: "production"},
	)
	assert.Nil(t, foreignResult)
	require.NotNil(t, materialErr)
	assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)
	assert.Zero(t, resultCalls.Load())

	resultContext := newUnifiedVideoMaterialTestContext(t, 1960, "default")
	request := videodto.VolcArkGetVisualValidateResultRequest{BytedToken: created.BytedToken, ProjectName: "production"}
	result, materialErr := GetUnifiedVideoVisualValidationResult(resultContext, request)
	require.Nil(t, materialErr)
	require.NotNil(t, result)
	assert.True(t, strings.HasPrefix(result.GroupID, "group-"))
	assert.NotEqual(t, "upstream-visual-group", result.GroupID)
	replayed, materialErr := GetUnifiedVideoVisualValidationResult(resultContext, request)
	require.Nil(t, materialErr)
	assert.Equal(t, result.GroupID, replayed.GroupID)
	assert.EqualValues(t, 1, resultCalls.Load())

	group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(1960, result.GroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetGroupTypeLivenessFace, group.GroupType)
	assert.Equal(t, model.VideoAssetProviderBytePlusDance, group.Provider)
	assert.Equal(t, "upstream-visual-group", group.UpstreamGroupID)
}

func TestBytePlusMaterialFallbackLifecycleUsesChannelProjectName(t *testing.T) {
	var createGroupHits atomic.Int32
	var createAssetHits atomic.Int32
	var deleteAssetHits atomic.Int32
	var deleteGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, bytePlusMaterialVersion, r.URL.Query().Get("Version"))
		assert.Contains(t, r.Header.Get("Authorization"), "Credential=material-access/")
		assert.NotEmpty(t, r.Header.Get("X-Content-Sha256"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			createGroupHits.Add(1)
			var request bytePlusCreateGroupRequest
			require.NoError(t, common.Unmarshal(body, &request))
			assert.True(t, strings.HasPrefix(request.Name, "material-"))
			assert.Equal(t, model.VideoAssetGroupTypeAIGC, request.GroupType)
			assert.Equal(t, "production", request.ProjectName)
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			createAssetHits.Add(1)
			assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"first-frame","URL":"https://source.example.com/image.jpg","AssetType":"Image","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "DeleteAsset":
			deleteAssetHits.Add(1)
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-asset"},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupHits.Add(1)
			assert.JSONEq(t, `{"Id":"group-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	adapter := bytePlusDanceVideoMaterialAdapter{}

	binding, adapterErr := adapter.CreateAsset(context.Background(), bytePlusDanceTestChannel(server.URL), videoMaterialAssetInput{
		Name: "first-frame", URL: "https://source.example.com/image.jpg", AssetType: "Image",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
	assert.Equal(t, "group-upstream", binding.UpstreamRecordID)

	deleteErr := adapter.DeleteAsset(context.Background(), bytePlusDanceTestChannel(server.URL), &model.VideoAsset{
		UpstreamAssetID: "asset-upstream", UpstreamRecordID: "group-upstream", ProjectName: "client-project",
	})
	require.Nil(t, deleteErr)
	assert.EqualValues(t, 1, createGroupHits.Load())
	assert.EqualValues(t, 1, createAssetHits.Load())
	assert.EqualValues(t, 1, deleteAssetHits.Load())
	assert.EqualValues(t, 1, deleteGroupHits.Load())
}

func TestBytePlusMaterialUsesExplicitProjectAndMapsAssetFailure(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
		writeBytePlusMaterialResponse(t, w, http.StatusOK, `{
			"ResponseMetadata":{"RequestId":"req-get"},
			"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Failed","ProjectName":"production","Error":{"Code":"DOWNLOAD_FAILED","Message":"source timed out"}}
		}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	binding, adapterErr := (bytePlusDanceVideoMaterialAdapter{}).RefreshAsset(
		context.Background(),
		bytePlusDanceTestChannel(server.URL),
		&model.VideoAsset{UpstreamAssetID: "asset-upstream", ProjectName: "client-project"},
	)
	require.Nil(t, adapterErr)
	assert.Equal(t, "failed", binding.Status)
	assert.Equal(t, "DOWNLOAD_FAILED", binding.ErrorCode)
	assert.Equal(t, "source timed out", binding.Error)
}

func TestBytePlusMaterialCreateUsesExplicitProject(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			assert.JSONEq(t, `{"Name":"production-group","GroupType":"AIGC","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"first-frame","URL":"https://source.example.com/image.jpg","AssetType":"Image","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "UpdateAssetGroup":
			assert.JSONEq(t, `{"Id":"group-upstream","Name":"renamed-group","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update-group"},"Result":{}}`)
		case "UpdateAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","Name":"renamed-asset","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update-asset"},"Result":{}}`)
		case "DeleteAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-asset"},"Result":{}}`)
		case "DeleteAssetGroup":
			assert.JSONEq(t, `{"Id":"group-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	adapter := bytePlusDanceVideoMaterialAdapter{}
	channel := bytePlusDanceTestChannel(server.URL)

	groupID, groupErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{
		Name: "production-group", GroupType: model.VideoAssetGroupTypeAIGC,
	})
	require.Nil(t, groupErr)
	assert.Equal(t, "group-upstream", groupID)

	binding, assetErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID,
		Name:            "first-frame",
		URL:             "https://source.example.com/image.jpg",
		AssetType:       "Image",
	})
	require.Nil(t, assetErr)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)

	require.Nil(t, adapter.UpdateGroup(context.Background(), channel, groupID, videoMaterialGroupInput{
		Name: "renamed-group", GroupType: model.VideoAssetGroupTypeAIGC,
	}))
	require.Nil(t, adapter.UpdateAsset(context.Background(), channel, binding.UpstreamAssetID, "renamed-asset"))
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{
		UpstreamAssetID: binding.UpstreamAssetID, ProjectName: "client-project",
	}))
	require.Nil(t, adapter.DeleteGroup(context.Background(), channel, groupID))
}

func TestBytePlusMaterialServerErrorIsOutcomeUnknown(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeBytePlusMaterialResponse(t, w, http.StatusServiceUnavailable, `{
			"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"try later"}}
		}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	_, adapterErr := (bytePlusDanceVideoMaterialAdapter{}).CreateAsset(
		context.Background(),
		bytePlusDanceTestChannel(server.URL),
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "asset", URL: "https://source.example.com/a.jpg", AssetType: "Image"},
	)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.OutcomeUnknown)
	assert.Equal(t, http.StatusServiceUnavailable, adapterErr.StatusCode)
	assert.Equal(t, "ServiceUnavailable", adapterErr.UpstreamCode)
	assert.Equal(t, "try later", adapterErr.UpstreamMessage)
}

func TestBytePlusMaterialCapacityCleanupDeletesOldestSafeAssetAndReplaysOnce(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var createCalls atomic.Int32
	var deleteCalls atomic.Int32
	var deleteGroupCalls atomic.Int32
	var deletedAssetID string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAsset":
			if createCalls.Add(1) == 1 {
				writeBytePlusMaterialResponse(t, w, http.StatusForbidden, `{
					"ResponseMetadata":{"Error":{"Code":"QuotaSharedPoolExceeded","Message":"Asset quota exceeded: the shared pool for projects without explicit allocation is full."}}
				}`)
				return
			}
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-created"}}`)
		case "DeleteAsset":
			deleteCalls.Add(1)
			var request struct {
				ID string `json:"Id"`
			}
			require.NoError(t, common.Unmarshal(body, &request))
			deletedAssetID = request.ID
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupCalls.Add(1)
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	channel := bytePlusDanceTestChannel(server.URL)
	channel.Id = 142
	fixtures := []model.VideoAsset{
		{
			PublicAssetID: "asset-other-channel", UserID: 1, TokenID: 1, ChannelID: 141,
			Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
			UpstreamAssetID: "asset-other-channel", UpstreamAssetURL: "asset://asset-other-channel", CreatedAt: 1,
		},
		{
			PublicAssetID: "asset-pending", UserID: 1, TokenID: 1, ChannelID: channel.Id,
			Provider: model.VideoAssetProviderBytePlusDance, Status: "pending",
			UpstreamAssetID: "asset-pending", UpstreamAssetURL: "asset://asset-pending", CreatedAt: 2,
		},
		{
			PublicAssetID: "asset-other-provider", UserID: 1, TokenID: 1, ChannelID: channel.Id,
			Provider: model.VideoAssetProviderVVDance, Status: model.VideoAssetStatusCompleted,
			UpstreamAssetID: "asset-other-provider", UpstreamAssetURL: "asset://asset-other-provider", CreatedAt: 3,
		},
		{
			PublicAssetID: "asset-shared-completed", UserID: 1, TokenID: 1, ChannelID: channel.Id,
			Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
			UpstreamAssetID: "asset-shared", UpstreamAssetURL: "asset://asset-shared", CreatedAt: 3,
		},
		{
			PublicAssetID: "asset-shared-pending", UserID: 2, TokenID: 2, ChannelID: channel.Id,
			Provider: model.VideoAssetProviderBytePlusDance, Status: "pending",
			UpstreamAssetID: "asset-shared", UpstreamAssetURL: "asset://asset-shared", CreatedAt: 6,
		},
		{
			PublicAssetID: "asset-oldest-safe", UserID: 1, TokenID: 1, ChannelID: channel.Id,
			Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
			UpstreamAssetID: "asset-oldest-safe", UpstreamAssetURL: "asset://asset-oldest-safe", CreatedAt: 4,
		},
		{
			PublicAssetID: "asset-newer-safe", UserID: 1, TokenID: 1, ChannelID: channel.Id,
			Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
			UpstreamAssetID: "asset-newer-safe", UpstreamAssetURL: "asset://asset-newer-safe", CreatedAt: 5,
		},
	}
	for i := range fixtures {
		if fixtures[i].LastUsedAt == 0 {
			fixtures[i].LastUsedAt = 1
		}
		require.NoError(t, model.DB.Create(&fixtures[i]).Error)
	}
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "req-ark-capacity")

	binding, adapterErr := createVideoMaterialAssetWithRetry(ctx, bytePlusDanceVideoMaterialAdapter{}, channel, videoMaterialAssetInput{
		UpstreamGroupID: "group-upstream",
		Name:            "replacement",
		URL:             "https://source.example.com/replacement.png",
		AssetType:       "Image",
	})

	require.Nil(t, adapterErr)
	require.NotNil(t, binding)
	assert.Equal(t, "asset-created", binding.UpstreamAssetID)
	assert.Equal(t, "asset-oldest-safe", deletedAssetID)
	assert.EqualValues(t, 2, createCalls.Load())
	assert.EqualValues(t, 1, deleteCalls.Load())
	assert.Zero(t, deleteGroupCalls.Load(), "容量回收不能删除素材所属组")
	var evicted model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-oldest-safe").First(&evicted).Error)
	assert.Equal(t, model.VideoAssetStatusStale, evicted.Status)
	var retained model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-newer-safe").First(&retained).Error)
	assert.Equal(t, model.VideoAssetStatusCompleted, retained.Status)
}

func TestBytePlusMaterialCapacityCleanupHonorsChannelLease(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var createCalls atomic.Int32
	var deleteCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAsset":
			createCalls.Add(1)
			writeBytePlusMaterialResponse(t, w, http.StatusForbidden, `{
				"ResponseMetadata":{"Error":{"Code":"OperationDenied.FileQuotaExceeded","Message":"file storage quota exhausted"}}
			}`)
		case "DeleteAsset":
			deleteCalls.Add(1)
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	channel := bytePlusDanceTestChannel(server.URL)
	channel.Id = 144
	require.NoError(t, model.DB.Create(&model.VideoAsset{
		PublicAssetID: "asset-lease-protected", UserID: 1, TokenID: 1, ChannelID: channel.Id,
		Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-lease-protected", UpstreamAssetURL: "asset://asset-lease-protected", CreatedAt: 1,
	}).Error)
	library, err := resolveVideoMaterialLibrary(channel, bytePlusDanceVideoMaterialAdapter{})
	require.NoError(t, err)
	leaseName := "asset-capacity:" + library.key[:48]
	locked, err := model.AcquireNamedLease(context.Background(), leaseName, "other-instance", time.Minute)
	require.NoError(t, err)
	require.True(t, locked)
	t.Cleanup(func() {
		_ = model.ReleaseNamedLease(context.Background(), leaseName, "other-instance")
	})

	binding, adapterErr := createVideoMaterialAssetWithRetry(
		context.WithValue(context.Background(), common.RequestIdKey, "req-lease-protected"),
		bytePlusDanceVideoMaterialAdapter{},
		channel,
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "asset", URL: "https://source.example.com/a.jpg", AssetType: "Image"},
	)

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.CapacityExhausted)
	assert.EqualValues(t, 1, createCalls.Load())
	assert.EqualValues(t, 0, deleteCalls.Load())
}

func TestBytePlusMaterialCapacityCleanupDoesNotTreatWriteQPMAsCapacity(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeBytePlusMaterialResponse(t, w, http.StatusTooManyRequests, `{
			"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later."}}
		}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	binding, adapterErr := createVideoMaterialAssetWithRetry(
		context.Background(),
		bytePlusDanceVideoMaterialAdapter{},
		bytePlusDanceTestChannel(server.URL),
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "asset", URL: "https://source.example.com/a.jpg", AssetType: "Image"},
	)

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.False(t, adapterErr.CapacityExhausted)
	assert.EqualValues(t, 1, calls.Load())
}

func TestBytePlusMaterialCapacityClassificationKeepsLegacyCompatibility(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		code       string
		want       bool
	}{
		{
			name:       "legacy file quota error",
			statusCode: http.StatusForbidden,
			code:       "OperationDenied.FileQuotaExceeded",
			want:       true,
		},
		{
			name:       "official shared pool quota error",
			statusCode: http.StatusBadRequest,
			code:       "QuotaSharedPoolExceeded",
			want:       true,
		},
		{
			name:       "shared pool code on unknown server outcome",
			statusCode: http.StatusInternalServerError,
			code:       "QuotaSharedPoolExceeded",
		},
		{
			name:       "similar message without exact code",
			statusCode: http.StatusForbidden,
			code:       "AssetQuotaExceeded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, bytePlusMaterialCapacityExhausted(tt.statusCode, tt.code))
		})
	}
}

func TestBytePlusMaterialCapacityCleanupStopsWhenUpstreamDeleteFails(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var createCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAsset":
			createCalls.Add(1)
			writeBytePlusMaterialResponse(t, w, http.StatusForbidden, `{
				"ResponseMetadata":{"Error":{"Code":"OperationDenied.FileQuotaExceeded","Message":"file storage quota exhausted"}}
			}`)
		case "DeleteAsset":
			writeBytePlusMaterialResponse(t, w, http.StatusServiceUnavailable, `{
				"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"try later"}}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	channel := bytePlusDanceTestChannel(server.URL)
	channel.Id = 143
	require.NoError(t, model.DB.Create(&model.VideoAsset{
		PublicAssetID: "asset-delete-fails", UserID: 1, TokenID: 1, ChannelID: channel.Id,
		Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-delete-fails", UpstreamAssetURL: "asset://asset-delete-fails", CreatedAt: 1, LastUsedAt: 1,
	}).Error)

	binding, adapterErr := createVideoMaterialAssetWithRetry(
		context.WithValue(context.Background(), common.RequestIdKey, fmt.Sprintf("req-delete-fails-%d", channel.Id)),
		bytePlusDanceVideoMaterialAdapter{},
		channel,
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "asset", URL: "https://source.example.com/a.jpg", AssetType: "Image"},
	)

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.CapacityExhausted)
	assert.EqualValues(t, 1, createCalls.Load())
	var retained model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-delete-fails").First(&retained).Error)
	assert.Equal(t, model.VideoAssetStatusDeleting, retained.Status)
}

func TestBytePlusMaterialCapacityCleanupRestoresCandidateAfterDefinitiveDeleteRejection(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var createCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAsset":
			createCalls.Add(1)
			writeBytePlusMaterialResponse(t, w, http.StatusForbidden, `{
				"ResponseMetadata":{"Error":{"Code":"OperationDenied.FileQuotaExceeded","Message":"file storage quota exhausted"}}
			}`)
		case "DeleteAsset":
			writeBytePlusMaterialResponse(t, w, http.StatusForbidden, `{
				"ResponseMetadata":{"Error":{"Code":"OperationDenied","Message":"delete rejected"}}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	channel := bytePlusDanceTestChannel(server.URL)
	channel.Id = 145
	require.NoError(t, model.DB.Create(&model.VideoAsset{
		PublicAssetID: "asset-delete-rejected", UserID: 1, TokenID: 1, ChannelID: channel.Id,
		Provider: model.VideoAssetProviderBytePlusDance, Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-delete-rejected", UpstreamAssetURL: "asset://asset-delete-rejected", CreatedAt: 1, LastUsedAt: 1,
	}).Error)

	binding, adapterErr := createVideoMaterialAssetWithRetry(
		context.WithValue(context.Background(), common.RequestIdKey, "req-delete-rejected"),
		bytePlusDanceVideoMaterialAdapter{},
		channel,
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "asset", URL: "https://source.example.com/a.jpg", AssetType: "Image"},
	)

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.EqualValues(t, 1, createCalls.Load())
	var retained model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-delete-rejected").First(&retained).Error)
	assert.Equal(t, model.VideoAssetStatusCompleted, retained.Status)
}

func TestBytePlusAdapterIsRegisteredForUnifiedMaterialFlow(t *testing.T) {
	channel := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
	adapter := videoMaterialAdapterForChannel(channel)
	require.NotNil(t, adapter)
	assert.Equal(t, model.VideoAssetProviderBytePlusDance, adapter.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderBytePlusDance))
	provider, ok := UnifiedVideoMaterialProviderForChannel(channel)
	assert.True(t, ok)
	assert.Equal(t, model.VideoAssetProviderBytePlusDance, provider)
	_, supportsGroupUpdate := adapter.(videoMaterialGroupUpdater)
	_, supportsAssetUpdate := adapter.(videoMaterialAssetUpdater)
	assert.True(t, supportsGroupUpdate)
	assert.True(t, supportsAssetUpdate)

}

func TestNormalizeUnifiedVideoMaterialProjectNameDefaultsOnlyWhenAbsent(t *testing.T) {
	projectName, err := normalizeUnifiedVideoMaterialProjectName("")
	require.NoError(t, err)
	assert.Equal(t, "default", projectName)

	projectName, err = normalizeUnifiedVideoMaterialProjectName(" production ")
	require.NoError(t, err)
	assert.Equal(t, "production", projectName)
}

func TestBytePlusMaterialRequestBodyDoesNotContainCredentials(t *testing.T) {
	body, err := common.Marshal(bytePlusCreateAssetRequest{
		GroupID: "group", URL: "https://source.example.com/a.jpg", AssetType: "Image", ProjectName: "default",
	})
	require.NoError(t, err)
	assert.NotContains(t, string(body), "material-access")
	assert.NotContains(t, string(body), "material-secret")
}
