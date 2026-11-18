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
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogSeedanceTaskRequestSnapshotWritesBodyAndAssetsRecords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultWriter
	gin.DefaultWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = originalWriter
		common.LogWriterMu.Unlock()
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", nil)
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), common.RequestIdKey, "request-snapshot"))
	c.Set(seedanceTaskRequestSnapshotKey, `{"model":"doubao-seedance-2-0","content":[{"image_url":{"url":"https://source.example.com/reference.png"}}]}`)
	c.Set(seedanceTaskRequestAssetsKey, []seedanceTaskAssetSnapshot{{
		AssetID:         "asset-public",
		AssetType:       "Image",
		SourceURL:       "https://source.example.com/reference.png",
		UpstreamAssetID: "asset-upstream",
	}})
	info := &relaycommon.RelayInfo{
		RequestId: "request-snapshot",
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task-candidate-snapshot",
		},
	}
	task := &model.Task{
		TaskID:    "task-public-snapshot",
		RequestId: "request-snapshot",
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeVVDance)),
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "task-upstream-snapshot",
		},
	}

	logSeedanceTaskRequestSnapshot(c, task, info, nil)
	logSeedanceTaskRequestSnapshot(c, task, info, &taskdto.TaskError{Code: "ignored", StatusCode: 400})

	logOutput := output.String()
	assert.Equal(t, 1, bytes.Count(output.Bytes(), []byte("seedance_request_snapshot public_task_id")))
	assert.Equal(t, 1, bytes.Count(output.Bytes(), []byte("seedance_request_assets public_task_id")))
	assert.Contains(t, logOutput, `public_task_id="task-public-snapshot"`)
	assert.Contains(t, logOutput, `upstream_task_id="task-upstream-snapshot"`)
	assert.Contains(t, logOutput, `| request-snapshot | seedance_request_snapshot`)
	assert.NotContains(t, logOutput, `request_id="request-snapshot"`)
	assert.Contains(t, logOutput, `seedance_request_snapshot public_task_id="task-public-snapshot"`)
	assert.Contains(t, logOutput, `seedance_request_assets public_task_id="task-public-snapshot"`)
	assert.Contains(t, logOutput, `body={"model":"doubao-seedance-2-0"`)
	assert.Contains(t, logOutput, `"source_url":"https://source.example.com/reference.png"`)
	assert.NotContains(t, logOutput, "seedance_task_request_snapshot public_task_id")
	assert.NotContains(t, logOutput, "submit_error_code")
}

func TestLogSeedanceTaskRequestSnapshotIncludesSubmissionFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultWriter
	gin.DefaultWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = originalWriter
		common.LogWriterMu.Unlock()
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", nil)
	c.Set(seedanceTaskRequestSnapshotKey, `{"content":[{"image_url":{"url":"https://source.example.com/reference.png"}}]}`)
	c.Set(seedanceTaskRequestAssetsKey, []seedanceTaskAssetSnapshot{})
	info := &relaycommon.RelayInfo{
		RequestId: "request-failed-snapshot",
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task-failed-candidate",
		},
	}

	logSeedanceTaskRequestSnapshot(c, nil, info, &taskdto.TaskError{Code: "upstream_error", StatusCode: 400})

	assert.Contains(t, output.String(), `public_task_id="task-failed-candidate"`)
	assert.Contains(t, output.String(), `submit_error_code="upstream_error" submit_status_code=400`)
}

func TestPrepareSeedanceTaskRequestAssetIDsKeepsUnknownAssetsSearchable(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := []byte(`{"content":[
		{"type":"text","text":"asset://asset-unknown中的人物在asset://asset-video中的场景里弹琴。"},
		{"type":"text","text":"asset://asset-unknown"},
		{"type":"image_url","image_url":{"url":"asset://asset-unknown","hint":"asset://asset-ignored"},"role":"reference_image"},
		{"type":"video_url","video_url":{"url":"asset://asset-video"},"role":"reference_video"},
		{"type":"audio_url","audio_url":{"url":"asset://asset-audio"},"role":"reference_audio"},
		{"type":"draft_task","draft_task":{"id":"task-draft"}},
		{"type":"image_url","image_url":{"url":"https://source.example.com/unchanged.png"}}
	],"future_field":{"url":"asset://asset-ignored"}}`)
	var payload any
	require.NoError(t, common.Unmarshal(body, &payload))

	prepareSeedanceTaskRequestAssetIDs(c, body, payload)

	assert.JSONEq(t, string(body), c.GetString(seedanceTaskRequestSnapshotKey))
	assets, exists := c.Get(seedanceTaskRequestAssetsKey)
	require.True(t, exists)
	assert.Equal(t, []seedanceTaskAssetSnapshot{{AssetID: "asset-audio"}, {AssetID: "asset-unknown"}, {AssetID: "asset-video"}}, assets)

	// 跨渠道替换与日志提取使用同一字段范围，提示词、样片和扩展字段必须完整保留。
	rewriteVideoAssetBindingValues(&payload, map[string]string{
		"asset://asset-unknown": "asset://upstream-image",
		"asset://asset-video":   "asset://upstream-video",
		"asset://asset-audio":   "asset://upstream-audio",
		"asset://asset-ignored": "must-not-be-replaced",
		"task-draft":            "must-not-be-replaced",
	})
	updated, err := common.Marshal(payload)
	require.NoError(t, err)
	assert.JSONEq(t, `{"content":[
		{"type":"text","text":"asset://asset-unknown中的人物在asset://asset-video中的场景里弹琴。"},
		{"type":"text","text":"asset://asset-unknown"},
		{"type":"image_url","image_url":{"url":"asset://upstream-image","hint":"asset://asset-ignored"},"role":"reference_image"},
		{"type":"video_url","video_url":{"url":"asset://upstream-video"},"role":"reference_video"},
		{"type":"audio_url","audio_url":{"url":"asset://upstream-audio"},"role":"reference_audio"},
		{"type":"draft_task","draft_task":{"id":"task-draft"}},
		{"type":"image_url","image_url":{"url":"https://source.example.com/unchanged.png"}}
	],"future_field":{"url":"asset://asset-ignored"}}`, string(updated))
}
