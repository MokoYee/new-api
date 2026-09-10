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
package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type seedanceUpstreamTaskAdaptor struct {
	statusCode int
	body       string
}

func (a *seedanceUpstreamTaskAdaptor) Init(*relaycommon.RelayInfo) {}

func (a *seedanceUpstreamTaskAdaptor) FetchTask(string, string, *model.Task, string) (*http.Response, error) {
	return &http.Response{
		StatusCode: a.statusCode,
		Body:       io.NopCloser(strings.NewReader(a.body)),
	}, nil
}

func (*seedanceUpstreamTaskAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	return nil, nil
}

func (*seedanceUpstreamTaskAdaptor) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	return 0
}

func setupSeedanceUpstreamTestDB(t *testing.T) {
	t.Helper()
	originalDB := model.DB
	originalMainType := common.MainDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:seedance-upstream?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}, &model.VideoAsset{}))
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = originalDB
		common.SetMainDatabaseType(originalMainType)
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestGetSeedanceTaskUpstreamDetailReadsUpstreamWithoutUpdatingTask(t *testing.T) {
	setupSeedanceUpstreamTestDB(t)
	baseURL := "https://seedance.example.com"
	channel := &model.Channel{
		Id:      7001,
		Type:    constant.ChannelTypeSeedanceBearer,
		Key:     "channel-secret",
		Status:  common.ChannelStatusEnabled,
		BaseURL: &baseURL,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	task := &model.Task{
		TaskID:    "task-root-debug",
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer)),
		ChannelId: channel.Id,
		Status:    model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "upstream-root-debug",
		},
	}
	require.NoError(t, model.DB.Create(task).Error)

	previousAdaptor := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &seedanceUpstreamTaskAdaptor{
			statusCode: http.StatusOK,
			body:       `{"id":"upstream-root-debug","status":"succeeded","content":{"video_url":"https://cdn.example.com/video.mp4"}}`,
		}
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = previousAdaptor })

	detail, debugErr := GetSeedanceTaskUpstreamDetail(context.Background(), task.TaskID)
	require.Nil(t, debugErr)
	require.NotNil(t, detail)
	assert.Equal(t, "upstream-root-debug", detail.UpstreamID)
	assert.Equal(t, "succeeded", detail.Status)
	assert.Equal(t, "https://cdn.example.com/video.mp4", detail.URL)
	assert.JSONEq(t, `{"id":"upstream-root-debug","status":"succeeded","content":{"video_url":"https://cdn.example.com/video.mp4"}}`, string(detail.RawResponse))

	var stored model.Task
	require.NoError(t, model.DB.First(&stored, task.ID).Error)
	assert.Equal(t, string(model.TaskStatusInProgress), string(stored.Status))
	assert.Empty(t, stored.PrivateData.ResultURL)
}

func TestGetSeedanceTaskUpstreamDetailReturnsUpstreamHTTPError(t *testing.T) {
	setupSeedanceUpstreamTestDB(t)
	channel := &model.Channel{Id: 7002, Type: constant.ChannelTypeSeedanceBearer, Key: "channel-secret", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(channel).Error)
	task := &model.Task{
		TaskID: "task-root-debug-error", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer)), ChannelId: channel.Id,
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-root-debug-error"},
	}
	require.NoError(t, model.DB.Create(task).Error)

	previousAdaptor := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &seedanceUpstreamTaskAdaptor{statusCode: http.StatusNotFound, body: `{"error":{"code":"asset_not_found"}}`}
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = previousAdaptor })

	detail, debugErr := GetSeedanceTaskUpstreamDetail(context.Background(), task.TaskID)
	assert.Nil(t, detail)
	require.NotNil(t, debugErr)
	assert.Equal(t, http.StatusNotFound, debugErr.StatusCode)
	assert.JSONEq(t, `{"error":{"code":"asset_not_found"}}`, string(debugErr.UpstreamBody))
}

func TestGetSeedanceAssetUpstreamDetailDoesNotUpdateLocalSnapshot(t *testing.T) {
	setupSeedanceUpstreamTestDB(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
		assert.Equal(t, "Bearer sk-seedance-test", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(w, `{"ResponseMetadata":{"RequestId":"request-detail"},"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Active","URL":"https://cdn.example.com/fresh.png"}}`)
		require.NoError(t, err)
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)

	baseURL := server.URL
	channel := &model.Channel{
		Id: 7003, Type: constant.ChannelTypeSeedanceBearer, Key: "sk-seedance-test", Status: common.ChannelStatusEnabled, BaseURL: &baseURL,
	}
	channel.SetSetting(dto.ChannelSettings{AssetProjectName: "default"})
	require.NoError(t, model.DB.Create(channel).Error)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-seedance-upstream", UserID: 12, TokenID: 34, Model: "doubao-seedance-2-0",
		ChannelID: channel.Id, Provider: model.VideoAssetProviderSeedanceBearer, AssetType: "Image",
		Status: "completed", UpstreamAssetID: "asset-upstream", UpstreamAssetURL: model.VideoAssetURLPrefix + "asset-upstream",
		RawResponse: `{"Result":{"URL":"https://cdn.example.com/expired.png"}}`,
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	detail, debugErr := GetSeedanceAssetUpstreamDetail(context.Background(), asset.PublicAssetID)
	require.Nil(t, debugErr)
	require.NotNil(t, detail)
	assert.Equal(t, "https://cdn.example.com/fresh.png", detail.URL)
	assert.JSONEq(t, `{"ResponseMetadata":{"RequestId":"request-detail"},"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Active","URL":"https://cdn.example.com/fresh.png"}}`, string(detail.RawResponse))

	var stored model.VideoAsset
	require.NoError(t, model.DB.First(&stored, asset.ID).Error)
	assert.Contains(t, stored.RawResponse, "expired.png")
}
