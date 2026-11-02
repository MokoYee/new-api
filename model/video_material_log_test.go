package model

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type legacyVideoMaterialLogSchema struct {
	VideoMaterialLog  `gorm:"embedded"`
	RequestBody       string `gorm:"column:request_body;type:text"`
	ResponseBody      string `gorm:"column:response_body;type:text"`
	RequestTruncated  bool   `gorm:"column:request_truncated;not null"`
	ResponseTruncated bool   `gorm:"column:response_truncated;not null"`
}

func (legacyVideoMaterialLogSchema) TableName() string {
	return "video_material_logs"
}

func setupVideoMaterialLogModelTest(t *testing.T) {
	t.Helper()
	videoMaterialPeakCache.Purge()
	t.Cleanup(videoMaterialPeakCache.Purge)
	require.NoError(t, LOG_DB.AutoMigrate(&VideoMaterialLog{}))
	require.NoError(t, DB.AutoMigrate(&VideoAsset{}))
	require.NoError(t, LOG_DB.Exec("DELETE FROM video_material_logs").Error)
	require.NoError(t, DB.Exec("DELETE FROM video_assets").Error)
	t.Cleanup(func() {
		_ = LOG_DB.Exec("DELETE FROM video_material_logs").Error
		_ = DB.Exec("DELETE FROM video_assets").Error
	})
}

func TestVideoMaterialLogListAndDetailReturnResultSummary(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	entries := []*VideoMaterialLog{
		{
			RequestID: "req-material-1", CreatedAt: 100, Username: "alice", ChannelID: 90,
			Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
			PublicAssetID: "asset-public-1", StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
		},
		{
			RequestID: "req-material-2", CreatedAt: 200, Username: "bob", ChannelID: 91,
			Mode: VideoMaterialLogModeTurboCompatible, Action: "CreateAsset", Method: "POST", Path: "/api/v1/assets",
			StatusCode: 400, Outcome: VideoMaterialLogOutcomeFailure, ErrorCode: "InvalidParameter", ErrorMessage: "invalid source URL",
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

	detail, err := GetVideoMaterialLogByRequestID(context.Background(), "req-material-2")
	require.NoError(t, err)
	assert.Equal(t, "InvalidParameter", detail.ErrorCode)
	assert.Equal(t, "invalid source URL", detail.ErrorMessage)
}

// 原请求 ID 必须关联重传、超时日志，同时保留其它筛选条件并按字面量处理通配符。
func TestVideoMaterialLogRequestIDIncludesRelatedAttemptsWithinFilters(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	const requestID = "req_!%base"
	entries := []VideoMaterialLog{
		{RequestID: requestID, Action: "CreateAsset", CreatedAt: 100, Username: "alice", ChannelID: 90},
		{RequestID: requestID + ":reupload:asset-one", Action: "ReuploadAsset", CreatedAt: 101, Username: "alice", ChannelID: 90},
		{RequestID: requestID + ":poll-timeout:asset-one", Action: "AssetPollTimeout", CreatedAt: 102, Username: "alice", ChannelID: 90},
		{RequestID: requestID + ":reupload:other-channel", Action: "ReuploadAsset", CreatedAt: 103, Username: "alice", ChannelID: 91},
		{RequestID: requestID + ":poll-timeout:other-user", Action: "AssetPollTimeout", CreatedAt: 104, Username: "bob", ChannelID: 90},
		{RequestID: requestID + ":reupload:old", Action: "ReuploadAsset", CreatedAt: 90, Username: "alice", ChannelID: 90},
		{RequestID: requestID + ":reupload:wrong-action", Action: "CreateAsset", CreatedAt: 105, Username: "alice", ChannelID: 90},
		{RequestID: "reqX!tailbase:reupload:other-request", Action: "ReuploadAsset", CreatedAt: 106, Username: "alice", ChannelID: 90},
	}
	for i := range entries {
		entries[i].Mode = VideoMaterialLogModeUnified
		entries[i].Outcome = VideoMaterialLogOutcomeSuccess
		require.NoError(t, InsertVideoMaterialLog(context.Background(), &entries[i]))
	}
	query := VideoMaterialLogQuery{RequestID: requestID, Username: "alice", ChannelID: 90, StartTimestamp: 100, EndTimestamp: 200, Limit: 20}
	rows, total, err := ListVideoMaterialLogs(context.Background(), query)
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.RequestID)
	}
	assert.ElementsMatch(t, []string{requestID, requestID + ":reupload:asset-one", requestID + ":poll-timeout:asset-one"}, ids)

	// 完整内部请求 ID 仍能精确定位单条日志，兼容已有搜索入口。
	query.RequestID = requestID + ":reupload:asset-one"
	rows, total, err = ListVideoMaterialLogs(context.Background(), query)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	assert.Equal(t, query.RequestID, rows[0].RequestID)
}

func TestVideoMaterialQPMStatsFiltersCreateAssetAndIgnoresListDates(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	now := time.Now().Unix()
	minute := now - now%60
	entries := []VideoMaterialLog{
		{RequestID: "qpm-a1", CreatedAt: minute - 120, Username: "alice", ChannelID: 90, Action: "CreateAsset", Outcome: VideoMaterialLogOutcomeSuccess},
		{RequestID: "qpm-a2", CreatedAt: minute - 119, Username: "alice", ChannelID: 90, Action: "CreateAsset", Outcome: VideoMaterialLogOutcomeFailure},
		{RequestID: "qpm-a4", CreatedAt: minute - 118, Username: "alice", ChannelID: 90, Action: "CreateAsset", Outcome: VideoMaterialLogOutcomeSuccess},
		{RequestID: "qpm-a3", CreatedAt: now - 5, Username: "alice", ChannelID: 90, Action: "CreateAsset", Outcome: VideoMaterialLogOutcomeSuccess},
		{RequestID: "qpm-b1", CreatedAt: now - 4, Username: "bob", ChannelID: 91, Action: "CreateAsset", Outcome: VideoMaterialLogOutcomeSuccess},
		{RequestID: "qpm-a-other", CreatedAt: now - 3, Username: "alice", ChannelID: 90, Action: "CreateAssetGroup", Outcome: VideoMaterialLogOutcomeSuccess},
		{RequestID: "qpm-a-old", CreatedAt: now - 25*60*60, Username: "alice", ChannelID: 90, Action: "CreateAsset", Outcome: VideoMaterialLogOutcomeSuccess},
	}
	for i := range entries {
		entry := &entries[i]
		entry.Mode = VideoMaterialLogModeUnified
		entry.Method = "POST"
		entry.Path = "/api/v3/"
		require.NoError(t, InsertVideoMaterialLog(context.Background(), entry))
	}

	for _, tc := range []struct {
		name    string
		query   VideoMaterialLogQuery
		peak    int64
		current int64
	}{
		{name: "all users", peak: 3, current: 2},
		{name: "channel only", query: VideoMaterialLogQuery{ChannelID: 91}, peak: 1, current: 1},
		{name: "username and channel", query: VideoMaterialLogQuery{Username: "alice", ChannelID: 90}, peak: 3, current: 1},
		{name: "username prefix", query: VideoMaterialLogQuery{Username: "ali%"}, peak: 3, current: 1},
		{name: "outcome and list date ignored", query: VideoMaterialLogQuery{Username: "alice", Outcome: VideoMaterialLogOutcomeFailure, StartTimestamp: now + 100, EndTimestamp: now + 200}, peak: 1, current: 0},
		{name: "unmatched user", query: VideoMaterialLogQuery{Username: "nobody"}, peak: 0, current: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stats, err := GetVideoMaterialQPMStats(context.Background(), tc.query)
			require.NoError(t, err)
			assert.Equal(t, tc.peak, stats.Peak24H)
			assert.Equal(t, tc.current, stats.Current)
		})
	}
}

func TestVideoMaterialQPMStatsCachesPeakByChannelButRefreshesCurrent(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	now := time.Now().Unix()
	minute := now - now%60
	for _, entry := range []VideoMaterialLog{
		{RequestID: "cache-a1", CreatedAt: minute - 120, ChannelID: 90},
		{RequestID: "cache-a-current", CreatedAt: now - 5, ChannelID: 90},
		{RequestID: "cache-b1", CreatedAt: now - 4, ChannelID: 91},
	} {
		entry.Mode = VideoMaterialLogModeUnified
		entry.Action = "CreateAsset"
		entry.Method = "POST"
		entry.Path = "/api/v3/"
		entry.Outcome = VideoMaterialLogOutcomeSuccess
		require.NoError(t, InsertVideoMaterialLog(context.Background(), &entry))
	}
	channel90 := VideoMaterialLogQuery{ChannelID: 90}
	first, err := GetVideoMaterialQPMStats(context.Background(), channel90)
	require.NoError(t, err)
	assert.Equal(t, VideoMaterialQPMStats{Peak24H: 1, Current: 1}, first)

	require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "cache-a2", CreatedAt: minute - 119, ChannelID: 90, Mode: VideoMaterialLogModeUnified,
		Action: "CreateAsset", Method: "POST", Path: "/api/v3/", Outcome: VideoMaterialLogOutcomeSuccess,
	}))
	require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "cache-a-current-2", CreatedAt: now - 3, ChannelID: 90, Mode: VideoMaterialLogModeUnified,
		Action: "CreateAsset", Method: "POST", Path: "/api/v3/", Outcome: VideoMaterialLogOutcomeSuccess,
	}))
	second, err := GetVideoMaterialQPMStats(context.Background(), channel90)
	require.NoError(t, err)
	assert.Equal(t, VideoMaterialQPMStats{Peak24H: 1, Current: 2}, second)

	channel91, err := GetVideoMaterialQPMStats(context.Background(), VideoMaterialLogQuery{ChannelID: 91})
	require.NoError(t, err)
	assert.Equal(t, VideoMaterialQPMStats{Peak24H: 1, Current: 1}, channel91)

	videoMaterialPeakCache.SetWithTTL(videoMaterialPeakCacheKey{Database: LOG_DB, ChannelID: 90}, 1, -time.Second)
	refreshed, err := GetVideoMaterialQPMStats(context.Background(), channel90)
	require.NoError(t, err)
	assert.Equal(t, VideoMaterialQPMStats{Peak24H: 2, Current: 2}, refreshed)
}

func TestVideoMaterialQPMStatsRejectsInvalidUsernamePatterns(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	for _, username := range []string{"%", "a%", "alice%%", "%al%ice%"} {
		t.Run(username, func(t *testing.T) {
			_, err := GetVideoMaterialQPMStats(t.Context(), VideoMaterialLogQuery{Username: username})
			require.Error(t, err)
		})
	}
}

func TestVideoMaterialLogDetailEnrichesOnlyCreateAssetSourceURL(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	require.NoError(t, DB.Create(&VideoAsset{
		PublicAssetID:    "asset-source-url",
		UserID:           11,
		TokenID:          101,
		Model:            "video-model",
		ChannelID:        22,
		SourceURL:        "https://customer.example.com/source.png?signature=private",
		UpstreamAssetURL: "https://provider.example.com/material.png",
		DeletedAt:        300,
	}).Error)
	for _, entry := range []*VideoMaterialLog{
		{
			RequestID: "req-material-create-source", CreatedAt: 100, TokenID: 101,
			Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
			PublicAssetID: "asset-source-url", StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
		},
		{
			RequestID: "req-material-update-source", CreatedAt: 101, TokenID: 101,
			Mode: VideoMaterialLogModeUnified, Action: "UpdateAsset", Method: "POST", Path: "/api/v3/",
			PublicAssetID: "asset-source-url", StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
		},
	} {
		require.NoError(t, InsertVideoMaterialLog(context.Background(), entry))
	}

	createDetail, err := GetVideoMaterialLogByRequestID(context.Background(), "req-material-create-source")
	require.NoError(t, err)
	assert.Equal(t, "https://customer.example.com/source.png?signature=private", createDetail.SourceURL)

	updateDetail, err := GetVideoMaterialLogByRequestID(context.Background(), "req-material-update-source")
	require.NoError(t, err)
	assert.Empty(t, updateDetail.SourceURL)

	rows, _, err := ListVideoMaterialLogs(context.Background(), VideoMaterialLogQuery{Limit: 10})
	require.NoError(t, err)
	for _, row := range rows {
		assert.Empty(t, row.SourceURL)
	}
}

func TestVideoMaterialLogDetailEnrichesSourceURLForFailedCreatePlaceholder(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	require.NoError(t, DB.Create(&VideoAsset{
		PublicAssetID: "asset-failed-placeholder", UserID: 11, TokenID: 102,
		Model: "video-model", ChannelID: 22,
		SourceURL: "https://customer.example.com/expired.png",
		Status:    "failed", DeletedAt: 300,
	}).Error)
	require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "req-material-failed-placeholder", CreatedAt: 100, TokenID: 102,
		Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		PublicAssetID: "asset-failed-placeholder", StatusCode: 500,
		Outcome: VideoMaterialLogOutcomeFailure, ErrorCode: "InvalidParameter.DownloadFailed",
	}))

	detail, err := GetVideoMaterialLogByRequestID(context.Background(), "req-material-failed-placeholder")
	require.NoError(t, err)
	assert.Equal(t, "https://customer.example.com/expired.png", detail.SourceURL)
}

func TestMarkVideoMaterialAssetCreateFailedPreservesAcceptedHTTPStatus(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "req-material-lifecycle", CreatedAt: 100, TokenID: 101,
		Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		PublicAssetID: "asset-lifecycle", StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
	}))

	updated, err := MarkVideoMaterialAssetCreateFailed(
		context.Background(),
		101,
		"asset-lifecycle",
		"asset_processing_failed",
		"AssetProcessingFailed: Asset processing failed",
	)
	require.NoError(t, err)
	assert.True(t, updated)

	detail, err := GetVideoMaterialLogByRequestID(context.Background(), "req-material-lifecycle")
	require.NoError(t, err)
	assert.Equal(t, 200, detail.StatusCode)
	assert.Equal(t, VideoMaterialLogOutcomeFailure, detail.Outcome)
	assert.Equal(t, "asset_processing_failed", detail.ErrorCode)
	assert.Equal(t, "AssetProcessingFailed: Asset processing failed", detail.ErrorMessage)

	updated, err = MarkVideoMaterialAssetCreateFailed(context.Background(), 101, "asset-lifecycle", "other", "other")
	require.NoError(t, err)
	assert.False(t, updated)
}

func TestInsertVideoMaterialLogSupportsLegacyPayloadColumnsUntilDropped(t *testing.T) {
	originalLogDB := LOG_DB
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = originalLogDB })
	require.NoError(t, db.AutoMigrate(&legacyVideoMaterialLogSchema{}))

	require.NoError(t, InsertVideoMaterialLog(context.Background(), &VideoMaterialLog{
		RequestID: "req-material-legacy-schema", CreatedAt: 100,
		Mode: VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		StatusCode: 200, Outcome: VideoMaterialLogOutcomeSuccess,
	}))

	var count int64
	require.NoError(t, db.Table("video_material_logs").Where("request_id = ?", "req-material-legacy-schema").Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestVideoMaterialLogSchemaOmitsPayloadColumns(t *testing.T) {
	setupVideoMaterialLogModelTest(t)
	assert.False(t, LOG_DB.Migrator().HasColumn(&VideoMaterialLog{}, "request_body"))
	assert.False(t, LOG_DB.Migrator().HasColumn(&VideoMaterialLog{}, "response_body"))
	assert.False(t, LOG_DB.Migrator().HasColumn(&VideoMaterialLog{}, "request_truncated"))
	assert.False(t, LOG_DB.Migrator().HasColumn(&VideoMaterialLog{}, "response_truncated"))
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
	}
	require.NoError(t, InsertVideoMaterialLog(context.Background(), entry))

	assert.LessOrEqual(t, len(entry.RequestID), 128)
	assert.LessOrEqual(t, len(entry.Username), 128)
	assert.LessOrEqual(t, len(entry.ChannelName), 255)
	assert.LessOrEqual(t, len(entry.PublicAssetID), 128)
	assert.LessOrEqual(t, len(entry.ErrorCode), 128)
	assert.LessOrEqual(t, len(entry.ErrorMessage), 1024)
	assert.True(t, utf8.ValidString(entry.ErrorMessage))
}
