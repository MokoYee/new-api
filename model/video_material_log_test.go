package model

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupVideoMaterialLogModelTest(t *testing.T) {
	t.Helper()
	require.NoError(t, LOG_DB.AutoMigrate(&VideoMaterialLog{}))
	require.NoError(t, LOG_DB.Exec("DELETE FROM video_material_logs").Error)
	t.Cleanup(func() {
		_ = LOG_DB.Exec("DELETE FROM video_material_logs").Error
	})
}

func TestVideoMaterialLogListOmitsBodiesAndDetailReturnsBodies(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	entries := []*VideoMaterialLog{
		{
			RequestID: "req-material-1", CreatedAt: 100, Username: "alice", ChannelID: 90,
			Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
			PublicAssetID: "asset-public-1", StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
			RequestBody: `{"URL":"https://example.com/1.png"}`, ResponseBody: `{"Result":{"Id":"asset-public-1"}}`,
		},
		{
			RequestID: "req-material-2", CreatedAt: 200, Username: "bob", ChannelID: 91,
			Mode: VideoMaterialLogModeTurboCompatible, Action: "CreateAsset", Method: "POST", Path: "/api/v1/assets",
			StatusCode: 400, Outcome: VideoMaterialLogOutcomeFailure, ErrorCode: "InvalidParameter", ErrorMessage: "invalid source URL",
			RequestBody: `{"url":"https://example.com/2.png"}`, ResponseBody: `{"error":{"code":"InvalidParameter"}}`,
		},
	}
	for _, entry := range entries {
		require.NoError(t, InsertVideoMaterialLog(context.Background(), entry))
	}

	rows, total, err := ListVideoMaterialLogs(context.Background(), VideoMaterialLogQuery{
		StartTimestamp: 150,
		EndTimestamp:   250,
		Username:       "bo%",
		ChannelID:      91,
		Mode:           VideoMaterialLogModeTurboCompatible,
		Outcome:        VideoMaterialLogOutcomeFailure,
		Offset:         0,
		Limit:          10,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, "req-material-2", rows[0].RequestID)
	assert.Equal(t, "invalid source URL", rows[0].ErrorMessage)
	assert.Empty(t, rows[0].RequestBody)
	assert.Empty(t, rows[0].ResponseBody)

	detail, err := GetVideoMaterialLogByRequestID(context.Background(), "req-material-2")
	require.NoError(t, err)
	assert.JSONEq(t, entries[1].RequestBody, detail.RequestBody)
	assert.JSONEq(t, entries[1].ResponseBody, detail.ResponseBody)
	assert.Equal(t, "invalid source URL", detail.ErrorMessage)
}

func TestVideoMaterialLogParticipatesInLogRetention(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "req-material-old", CreatedAt: 100,
		Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
	}))

	total, err := CountOldLog(context.Background(), 200)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, total, int64(1))
	deleted, err := DeleteOldLogBatch(context.Background(), 200, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, deleted, int64(1))
	_, err = GetVideoMaterialLogByRequestID(context.Background(), "req-material-old")
	assert.Error(t, err)
}

func TestDeleteOldVideoMaterialLogsBatchHonorsLimit(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	for _, requestID := range []string{"req-material-old-1", "req-material-old-2"} {
		require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
			RequestID: requestID, CreatedAt: 100,
			Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
			StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
		}))
	}

	deleted, err := DeleteOldVideoMaterialLogsBatch(context.Background(), 200, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	remaining, err := CountOldVideoMaterialLogs(context.Background(), 200)
	require.NoError(t, err)
	assert.Equal(t, int64(1), remaining)
}

func TestInsertVideoMaterialLogRejectsInvalidEnums(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	err := InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "req-material-invalid", CreatedAt: 100,
		Mode: "unknown", Outcome: VideoMaterialLogOutcomeSuccess,
	})
	assert.Error(t, err)
}

func TestInsertVideoMaterialLogNormalizesUTF8AndColumnLengths(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	invalidUTF8 := string([]byte{'a', 0xff, 'b'})
	entry := &VideoMaterialLog{
		RequestID: strings.Repeat("r", 140), CreatedAt: 100,
		Username: strings.Repeat("用", 60), ChannelName: strings.Repeat("渠", 100),
		Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		PublicAssetID: strings.Repeat("a", 140), ErrorCode: strings.Repeat("e", 140),
		ErrorMessage: invalidUTF8 + strings.Repeat("错", 400),
		StatusCode:   200, Outcome: VideoMaterialLogOutcomeSuccess,
		RequestBody:  invalidUTF8 + strings.Repeat("界", VideoMaterialLogBodyLimit),
		ResponseBody: invalidUTF8,
	}
	require.NoError(t, InsertVideoMaterialLog(context.Background(), entry))

	assert.LessOrEqual(t, len(entry.RequestID), 128)
	assert.LessOrEqual(t, len(entry.Username), 128)
	assert.LessOrEqual(t, len(entry.ChannelName), 255)
	assert.LessOrEqual(t, len(entry.PublicAssetID), 128)
	assert.LessOrEqual(t, len(entry.ErrorCode), 128)
	assert.LessOrEqual(t, len(entry.ErrorMessage), 1024)
	assert.LessOrEqual(t, len(entry.RequestBody), VideoMaterialLogBodyLimit)
	assert.True(t, utf8.ValidString(entry.ErrorMessage))
	assert.True(t, utf8.ValidString(entry.RequestBody))
	assert.True(t, utf8.ValidString(entry.ResponseBody))
	assert.True(t, entry.RequestTruncated)
	assert.True(t, entry.ResponseTruncated)
}
