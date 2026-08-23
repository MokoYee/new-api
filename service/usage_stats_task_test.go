package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsageStatsDailyScheduleDefaultsToMidnight(t *testing.T) {
	t.Setenv("USAGE_STATS_DAILY_HOUR", "")
	t.Setenv("USAGE_STATS_DAILY_MINUTE", "")

	hour, minute := usageStatsDailySchedule()

	assert.Equal(t, 0, hour)
	assert.Equal(t, 0, minute)
}

func TestUsageStatsDailyScheduleFallsBackToMidnightForInvalidValues(t *testing.T) {
	t.Setenv("USAGE_STATS_DAILY_HOUR", "24")
	t.Setenv("USAGE_STATS_DAILY_MINUTE", "60")

	hour, minute := usageStatsDailySchedule()

	assert.Equal(t, 0, hour)
	assert.Equal(t, 0, minute)
}

func TestUsageStatsRebuildDatesBootstrapsRecentDays(t *testing.T) {
	truncateUsageStatsTables(t)
	t.Setenv("USAGE_STATS_BOOTSTRAP_DAYS", "7")
	t.Setenv("USAGE_STATS_REBUILD_DAYS", "3")
	t.Setenv("USAGE_STATS_MONTHLY_REBUILD_ENABLED", "false")

	dates := usageStatsRebuildDates()

	require.Len(t, dates, 7)
	assert.Equal(t, completedDay(-7), formatUsageStatsTaskDate(dates[0]))
	assert.Equal(t, completedDay(-1), formatUsageStatsTaskDate(dates[len(dates)-1]))
}

func TestUsageStatsRebuildDatesContinuesFromLatestSuccessWithinBootstrapWindow(t *testing.T) {
	truncateUsageStatsTables(t)
	t.Setenv("USAGE_STATS_BOOTSTRAP_DAYS", "7")
	t.Setenv("USAGE_STATS_REBUILD_DAYS", "3")
	t.Setenv("USAGE_STATS_MONTHLY_REBUILD_ENABLED", "false")

	require.NoError(t, model.DB.Create(&model.UsageSummaryRun{
		StatDate: completedDay(-4),
		Status:   model.UsageSummaryStatusSuccess,
	}).Error)

	dates := usageStatsRebuildDates()

	require.Len(t, dates, 3)
	assert.Equal(t, completedDay(-3), formatUsageStatsTaskDate(dates[0]))
	assert.Equal(t, completedDay(-1), formatUsageStatsTaskDate(dates[len(dates)-1]))
}

func TestUsageStatsRebuildDatesDoesNotBackfillBeforeBootstrapWindow(t *testing.T) {
	truncateUsageStatsTables(t)
	t.Setenv("USAGE_STATS_BOOTSTRAP_DAYS", "7")
	t.Setenv("USAGE_STATS_REBUILD_DAYS", "3")
	t.Setenv("USAGE_STATS_MONTHLY_REBUILD_ENABLED", "false")

	require.NoError(t, model.DB.Create(&model.UsageSummaryRun{
		StatDate: completedDay(-30),
		Status:   model.UsageSummaryStatusSuccess,
	}).Error)

	dates := usageStatsRebuildDates()

	require.Len(t, dates, 7)
	assert.Equal(t, completedDay(-7), formatUsageStatsTaskDate(dates[0]))
	assert.Equal(t, completedDay(-1), formatUsageStatsTaskDate(dates[len(dates)-1]))
}

func truncateUsageStatsTables(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.Exec("DELETE FROM usage_daily_stats").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM usage_summary_runs").Error)
}

func completedDay(offset int) string {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	return today.AddDate(0, 0, offset).Format("2006-01-02")
}

func formatUsageStatsTaskDate(date time.Time) string {
	return date.Format("2006-01-02")
}
