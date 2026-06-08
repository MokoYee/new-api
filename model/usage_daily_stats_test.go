package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateUsageStatsQuery_ClampsTodayToCompletedDay(t *testing.T) {
	today := time.Now()
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today.AddDate(0, 0, -1).Format("2006-01-02"),
		EndDate:   today.Format("2006-01-02"),
	})

	require.NoError(t, err)
	assert.False(t, query.NoCompletedDays)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.StartDate)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.EndDate)
}

func TestValidateUsageStatsQuery_TodayOnlyHasNoCompletedDays(t *testing.T) {
	today := time.Now().Format("2006-01-02")
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today,
		EndDate:   today,
	})

	require.NoError(t, err)
	assert.True(t, query.NoCompletedDays)
}

func TestValidateUsageStatsQuery_DefaultsOpenEndedStartToYesterday(t *testing.T) {
	today := time.Now()
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today.AddDate(0, 0, -3).Format("2006-01-02"),
	})

	require.NoError(t, err)
	assert.False(t, query.NoCompletedDays)
	assert.Equal(t, today.AddDate(0, 0, -3).Format("2006-01-02"), query.StartDate)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.EndDate)
}

func TestValidateUsageStatsQuery_DefaultsOpenEndedEndToMaxRange(t *testing.T) {
	today := time.Now()
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		EndDate: today.Format("2006-01-02"),
	})

	require.NoError(t, err)
	assert.False(t, query.NoCompletedDays)
	assert.Equal(t, today.AddDate(0, 0, -120).Format("2006-01-02"), query.StartDate)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.EndDate)
}

func TestValidateUsageStatsQuery_RejectsRangeOverMaxAfterClamp(t *testing.T) {
	today := time.Now()
	_, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today.AddDate(0, 0, -121).Format("2006-01-02"),
		EndDate:   today.AddDate(0, 0, -1).Format("2006-01-02"),
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "date range cannot exceed")
}

func TestUsageDailyStatsColumnsUseUnderscoreDurationNames(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))

	assert.True(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write_5m_tokens"))
	assert.True(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write_1h_tokens"))
	assert.False(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write5m_tokens"))
	assert.False(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write1h_tokens"))
}
