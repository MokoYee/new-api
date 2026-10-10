package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLogStatsTimeRangeRejectsUnboundedAndOversizedQueries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name        string
		query       string
		message     string
		wantValid   bool
		wantStart   int64
		wantEnd     int64
	}{
		{name: "missing start", query: "end_timestamp=2000", message: "start_timestamp and end_timestamp are required"},
		{name: "invalid start", query: "start_timestamp=bad&end_timestamp=2000", message: "invalid start_timestamp"},
		{name: "invalid end", query: "start_timestamp=1000&end_timestamp=bad", message: "invalid end_timestamp"},
		{name: "reversed", query: "start_timestamp=2000&end_timestamp=1000", message: "invalid time range"},
		{name: "exactly 31 days", query: "start_timestamp=1&end_timestamp=2678401", wantValid: true, wantStart: 1, wantEnd: 2678401},
		{name: "too large", query: "start_timestamp=1&end_timestamp=2678402", message: "time range cannot exceed 31 days"},
		{name: "valid", query: "start_timestamp=1000&end_timestamp=2000", wantValid: true, wantStart: 1000, wantEnd: 2000},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log/self/stat?"+test.query, nil)

			start, end, valid := parseLogStatsTimeRange(ctx)

			assert.Equal(t, test.wantValid, valid)
			if test.wantValid {
				assert.EqualValues(t, test.wantStart, start)
				assert.EqualValues(t, test.wantEnd, end)
				return
			}
			assert.Zero(t, start)
			assert.Zero(t, end)
			var response struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.False(t, response.Success)
			assert.Equal(t, test.message, response.Message)
		})
	}
}
