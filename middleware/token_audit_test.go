package middleware

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/tokenaudit"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func middlewareAuditConfig(endpoint string) tokenaudit.Config {
	return tokenaudit.Config{
		Endpoint: endpoint, Enabled: true, AllowInsecureHTTP: true,
		Workers: 1, QueueEvents: 16, QueueBytes: 4 << 20, ActiveMaxBytes: 4 << 20,
		MaxEventBytes: 2 << 20, MaxBodyBytes: 1 << 20,
		BatchEvents: 1, BatchBytes: 1 << 20, BatchLinger: 5 * time.Millisecond,
		RequestTimeout: time.Second, ConnectTimeout: time.Second, ShutdownTimeout: time.Second,
		Compression: "none",
	}
}

func newMiddlewareAuditCollector(t *testing.T) (*tokenaudit.Manager, <-chan tokenaudit.Event, *atomic.Int32, func()) {
	t.Helper()
	received := make(chan tokenaudit.Event, 16)
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		count.Add(1)
		body, err := io.ReadAll(request.Body)
		if err == nil {
			for _, line := range bytes.Split(bytes.TrimSpace(body), []byte{'\n'}) {
				if len(line) == 0 {
					continue
				}
				var event tokenaudit.Event
				if unmarshalErr := common.Unmarshal(line, &event); unmarshalErr == nil {
					received <- event
				}
			}
		}
		writer.WriteHeader(http.StatusAccepted)
	}))
	manager := tokenaudit.New(middlewareAuditConfig(server.URL))
	previous := tokenaudit.DefaultManager()
	tokenaudit.SetDefaultManager(manager)
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, manager.Close(ctx))
		tokenaudit.SetDefaultManager(previous)
		server.Close()
	}
	return manager, received, &count, cleanup
}

func waitForMiddlewareAuditEvent(t *testing.T, received <-chan tokenaudit.Event) tokenaudit.Event {
	t.Helper()
	select {
	case event := <-received:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for middleware token audit event")
		return tokenaudit.Event{}
	}
}

func TestRelayRouteTagCapturesOriginalRequestAndFinalResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, received, _, cleanup := newMiddlewareAuditCollector(t)
	defer cleanup()

	engine := gin.New()
	engine.POST("/relay", RouteTag("relay"), func(c *gin.Context) {
		manager.AttachCallIdentity(c, tokenaudit.CallMetadata{UserID: 11, TokenID: 22, TokenName: "customer", Group: "default"})
		c.Next()
	}, func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, []byte("original request"), body)
		c.Request.Body = io.NopCloser(strings.NewReader("transformed request"))
		c.Header("X-Final-Header", "present")
		c.Data(http.StatusCreated, "application/json", []byte("final response"))
	})

	request := httptest.NewRequest(http.MethodPost, "/relay?conversation_id=conversation-1", strings.NewReader("original request"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusCreated, response.Code)

	event := waitForMiddlewareAuditEvent(t, received)
	assert.Equal(t, "token_call", event.EventType)
	assert.Equal(t, []byte("original request"), event.Request.Body)
	assert.NotEqual(t, []byte("transformed request"), event.Request.Body)
	assert.Equal(t, "conversation_id=conversation-1", event.Request.Query)
	assert.Equal(t, http.StatusCreated, event.Response.Status)
	assert.Equal(t, []byte("final response"), event.Response.Body)
	assert.Equal(t, []string{"present"}, event.Response.Headers["X-Final-Header"])
	assert.Equal(t, 11, event.Identity.UserID)
	assert.Equal(t, 22, event.Identity.TokenID)
}

func TestRelayRouteTagCapturesRecoveredPanicResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, received, _, cleanup := newMiddlewareAuditCollector(t)
	defer cleanup()

	engine := gin.New()
	engine.Use(RelayPanicRecover())
	engine.POST("/relay", RouteTag("relay"), func(c *gin.Context) {
		manager.AttachCallIdentity(c, tokenaudit.CallMetadata{UserID: 11, TokenID: 22, TokenName: "customer", Group: "default"})
		c.Next()
	}, func(*gin.Context) {
		panic("test panic")
	})

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/relay", strings.NewReader("original request")))
	assert.Equal(t, http.StatusInternalServerError, response.Code)

	event := waitForMiddlewareAuditEvent(t, received)
	assert.Equal(t, http.StatusInternalServerError, event.Response.Status)
	assert.Contains(t, string(event.Response.Body), `"type":"new_api_panic"`)
	assert.True(t, event.Response.Payload.Complete)
}

func TestRelayRouteTagMarksPartialPanicResponseIncomplete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, received, _, cleanup := newMiddlewareAuditCollector(t)
	defer cleanup()

	engine := gin.New()
	engine.Use(RelayPanicRecover())
	engine.POST("/relay", RouteTag("relay"), func(c *gin.Context) {
		manager.AttachCallIdentity(c, tokenaudit.CallMetadata{UserID: 11, TokenID: 22, TokenName: "customer", Group: "default"})
		c.Next()
	}, func(c *gin.Context) {
		_, _ = io.WriteString(c.Writer, "partial response")
		panic("test panic after write")
	})

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/relay", strings.NewReader("original request")))
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, "partial response", response.Body.String())

	event := waitForMiddlewareAuditEvent(t, received)
	assert.Equal(t, http.StatusOK, event.Response.Status)
	assert.Equal(t, []byte("partial response"), event.Response.Body)
	assert.False(t, event.Response.Payload.Complete)
	assert.Empty(t, event.Response.Payload.ID)
}

func TestRelayRouteTagDropsUnauthenticatedPendingCapture(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, _, count, cleanup := newMiddlewareAuditCollector(t)

	engine := gin.New()
	engine.POST("/relay", RouteTag("relay"), func(c *gin.Context) {
		_, _ = io.ReadAll(c.Request.Body)
		c.String(http.StatusUnauthorized, "unauthorized")
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/relay", strings.NewReader("secret prompt")))
	cleanup()

	assert.Equal(t, int32(0), count.Load())
}

func TestNonRelayRouteTagDoesNotStartAuditCapture(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, _, count, cleanup := newMiddlewareAuditCollector(t)

	engine := gin.New()
	engine.POST("/admin", RouteTag("admin"), func(c *gin.Context) {
		_, _ = io.ReadAll(c.Request.Body)
		c.String(http.StatusOK, "ok")
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/admin", strings.NewReader("not a model call")))
	cleanup()

	assert.Equal(t, int32(0), count.Load())
}
