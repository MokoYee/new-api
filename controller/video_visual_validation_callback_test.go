/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestVideoVisualValidationCallbackLogsRedactedQueryWithoutChangingState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/v3/visual-validation/callback?bytedToken=vvs-callback-secret&resultCode=10000&algorithmBaseRespCode=0&reqMeasureInfoValue=1&verify_type=real_time&futureField=preserved",
		nil,
	)

	var logOutput bytes.Buffer
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultWriter
	gin.DefaultWriter = &logOutput
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = originalWriter
		common.LogWriterMu.Unlock()
	})

	VideoVisualValidationCallback(c)
	c.Writer.WriteHeaderNow()

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Body.String())
	logLine := logOutput.String()
	assert.Contains(t, logLine, "video_visual_validation_callback_received")
	assert.Contains(t, logLine, `result_code="10000"`)
	assert.Contains(t, logLine, `algorithm_base_resp_code="0"`)
	assert.Contains(t, logLine, `req_measure_info_value="1"`)
	assert.Contains(t, logLine, `verify_type="real_time"`)
	assert.Contains(t, logLine, "futureField")
	assert.Contains(t, logLine, "preserved")
	assert.Contains(t, logLine, `bytedToken`)
	assert.Contains(t, logLine, `vvs-***cret`)
	assert.NotContains(t, logLine, "vvs-callback-secret")
}

func TestVideoVisualValidationCallbackRejectsOversizedQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/v3/visual-validation/callback?payload="+strings.Repeat("a", videoVisualValidationCallbackQueryLimit),
		nil,
	)

	VideoVisualValidationCallback(c)
	c.Writer.WriteHeaderNow()

	assert.Equal(t, http.StatusRequestURITooLong, recorder.Code)
}
