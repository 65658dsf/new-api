package model

import (
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestBuildChannelFinancialReport(t *testing.T) {
	rows := []*ChannelFinancialRecord{
		{CreatedAt: 1722470400, EventType: FinancialEventConsume, ChannelId: 2, ChannelName: "west", ModelName: "gpt-b", RevenueUSD: 4, ChannelCostUSD: 1, Covered: true},
		{CreatedAt: 1722384000, EventType: FinancialEventConsume, ChannelId: 1, ChannelName: "east", ModelName: "gpt-a", RevenueUSD: 10, ChannelCostUSD: 6, Covered: true},
		{CreatedAt: 1722470400, EventType: FinancialEventRefund, ChannelId: 1, ChannelName: "east", ModelName: "gpt-a", RevenueUSD: -2, Covered: true},
		{CreatedAt: 1722470400, EventType: FinancialEventConsume, ChannelId: 3, ChannelName: "unknown", ModelName: "gpt-c", RevenueUSD: 3, Estimated: true},
	}

	report := BuildChannelFinancialReport(rows, 1722384000, 1722470400)

	assert.Equal(t, 15.0, report.Summary.RevenueUSD)
	assert.Equal(t, 7.0, report.Summary.CostUSD)
	assert.Equal(t, 8.0, report.Summary.ProfitUSD)
	assert.InDelta(t, 8.0/15.0, report.Summary.ProfitMargin, 1e-12)
	assert.Equal(t, int64(3), report.Summary.RequestCount)
	assert.Equal(t, int64(3), report.Summary.CoveredCount)
	assert.Equal(t, int64(3), report.Summary.ExactCount)
	assert.Equal(t, int64(1), report.Summary.UncoveredCount)
	assert.Equal(t, int64(1), report.Summary.EstimatedCount)
	require.Len(t, report.Trend, 2)
	assert.Equal(t, "2024-07-31", report.Trend[0].Date)
	assert.Equal(t, int64(2), report.Trend[1].RequestCount)
	assert.Equal(t, "east", report.ByChannel[0].Name)
	assert.Equal(t, "gpt-a", report.ByModel[0].ModelName)
}

func TestBuildChannelFinancialReportDeductsCompensationOnlyFromProfit(t *testing.T) {
	day := time.Date(2026, 1, 4, 12, 0, 0, 0, time.Local).Unix()
	nextDay := day + 86400
	rows := []*ChannelFinancialRecord{
		{CreatedAt: day, EventType: FinancialEventConsume, ChannelId: 1, ModelName: "image", RevenueUSD: 10, ChannelCostUSD: 8, Covered: true},
		{CreatedAt: day, EventType: FinancialEventRefund, ChannelId: 1, ModelName: "image", RevenueUSD: -1, Covered: true},
		{CreatedAt: nextDay, EventType: "compensation", ChannelId: 1, ModelName: "image", Quota: 750, QuotaPerUnit: 250, Covered: true},
		{CreatedAt: nextDay, EventType: FinancialEventConsume, ChannelId: 2, ModelName: "text", RevenueUSD: 1, ChannelCostUSD: 0.5, Covered: true},
	}

	report := BuildChannelFinancialReport(rows, day, nextDay)
	assert.Equal(t, -1.5, report.Summary.ProfitUSD)
	assert.Equal(t, 3.0, report.Summary.CompensationUSD)
	assert.Equal(t, -0.15, report.Summary.ProfitMargin)
	assert.Equal(t, 10.0, report.Summary.RevenueUSD)
	assert.Equal(t, 8.5, report.Summary.CostUSD)
	assert.Equal(t, int64(2), report.Summary.RequestCount)
	assert.Equal(t, int64(3), report.Summary.CoveredCount)
	assert.Equal(t, int64(3), report.Summary.ExactCount)
	require.Len(t, report.Trend, 2)
	assert.Equal(t, 1.0, report.Trend[0].ProfitUSD)
	assert.Equal(t, -2.5, report.Trend[1].ProfitUSD)
	assert.Zero(t, report.Trend[0].CompensationUSD)
	assert.Equal(t, 3.0, report.Trend[1].CompensationUSD)
	assert.Equal(t, int64(1), report.Trend[1].RequestCount)
	for _, breakdown := range [][]FinancialDimensionRow{report.ByChannel, report.ByModel} {
		require.Len(t, breakdown, 2)
		assert.Equal(t, -2.0, breakdown[0].ProfitUSD)
		assert.Equal(t, 3.0, breakdown[0].CompensationUSD)
		assert.Zero(t, breakdown[1].CompensationUSD)
		assert.Equal(t, int64(1), breakdown[0].RequestCount)
		assert.Equal(t, int64(2), breakdown[0].CoveredCount)
		assert.Equal(t, 0.5, breakdown[1].ProfitUSD)
	}
}

func TestFinancialReportCompensationWithoutSales(t *testing.T) {
	rows := []*ChannelFinancialRecord{
		{EventType: FinancialEventCompensation, RequestId: "credit", ReferenceId: "sale-a", Quota: 210, QuotaPerUnit: 100},
		{EventType: FinancialEventCompensation, RequestId: "credit", ReferenceId: "sale-b", Quota: 90, QuotaPerUnit: 100},
		{EventType: FinancialEventCompensation, Quota: 200},
		{EventType: FinancialEventCompensation, Quota: -300, QuotaPerUnit: 100},
		{EventType: FinancialEventCompensation, Quota: 1, QuotaPerUnit: math.NaN()},
	}
	report := BuildChannelFinancialReport(rows, 0, 1)
	assert.Equal(t, 3.0, report.Summary.CompensationUSD)
	assert.Equal(t, -3.0, report.Summary.ProfitUSD)
	assert.Zero(t, report.Summary.ProfitMargin)
	assert.Zero(t, report.Summary.RequestCount)
	assert.Zero(t, report.Summary.UncoveredCount)
	require.Len(t, report.ByChannel, 1)
	assert.Zero(t, report.ByChannel[0].UncoveredCount)
}

func TestChannelFinancialLaunchOptionConditionIsMySQLSafe(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN:                       "root:root@tcp(127.0.0.1:3306)/test",
		SkipInitializeWithVersion: true,
	}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)

	result := db.Where(&Option{Key: ChannelFinancialLaunchOptionKey}).First(&Option{})
	require.NoError(t, result.Error)
	assert.Contains(t, result.Statement.SQL.String(), "`key` = ?")
}

func TestGetHistoricalChannelFinancialRecords(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})
	require.NoError(t, DB.Create(&Channel{Id: 7, Key: "key", Name: "channel", CostRate: 0.5}).Error)
	require.NoError(t, DB.Create(&Log{CreatedAt: 100, Type: LogTypeConsume, RequestId: "historical", ChannelId: 7, ModelName: "gpt", Quota: 1000, Other: `{"group_ratio":2}`}).Error)
	require.NoError(t, DB.Create(&Log{CreatedAt: 101, Type: LogTypeConsume, RequestId: "exact", ChannelId: 7, ModelName: "gpt", Quota: 2000, Other: `{"group_ratio":2}`}).Error)
	require.NoError(t, DB.Create(&Log{CreatedAt: 102, Type: LogTypeConsume, RequestId: "uncovered", ChannelId: 7, ModelName: "gpt", Quota: 3000, Other: `{"group_ratio":0}`}).Error)
	require.NoError(t, DB.Create(&Log{CreatedAt: 103, Type: LogTypeConsume, RequestId: "channel-test", ChannelId: 7, ModelName: "gpt", TokenName: "模型测试", Quota: 4000, Other: `{"group_ratio":2}`}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(99, 104, 0, "", []*ChannelFinancialRecord{{RequestId: "exact", EventType: FinancialEventConsume, ChannelId: 7, ModelName: "gpt", Quota: 2000}})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "historical", rows[0].RequestId)
	assert.True(t, rows[0].Covered)
	assert.True(t, rows[0].Estimated)
	assert.Equal(t, 0.002, rows[0].RevenueUSD)
	assert.Equal(t, 0.001, rows[0].BaseCostUSD)
	assert.Equal(t, 0.0005, rows[0].ChannelCostUSD)
	assert.Equal(t, "uncovered", rows[1].RequestId)
	assert.False(t, rows[1].Covered)
}

func TestHistoricalFinancialRecordsUseRateVersionAtRequestTime(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &Option{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	channel := &Channel{Id: 7, Key: "key", Name: "channel", CostRate: 1.2}
	require.NoError(t, DB.Create(channel).Error)
	for _, version := range []struct {
		rate        float64
		effectiveAt int64
	}{
		{rate: 0.8, effectiveAt: 0},
		{rate: 0.5, effectiveAt: channelCostRateEffectiveAt(time.Unix(101, 0))},
		{rate: 1.2, effectiveAt: channelCostRateEffectiveAt(time.Unix(103, 0))},
	} {
		_, err := appendChannelCostRateVersion(DB, channel.Id, version.rate, version.effectiveAt)
		require.NoError(t, err)
	}
	require.NoError(t, DB.Create(&[]Log{
		{CreatedAt: 100, Type: LogTypeConsume, RequestId: "old", ChannelId: channel.Id, ModelName: "gpt", Quota: 1000, Other: `{"group_ratio":2}`},
		{CreatedAt: 102, Type: LogTypeConsume, RequestId: "middle", ChannelId: channel.Id, ModelName: "gpt", Quota: 1000, Other: `{"group_ratio":2}`},
		{CreatedAt: 104, Type: LogTypeConsume, RequestId: "new", ChannelId: channel.Id, ModelName: "gpt", Quota: 1000, Other: `{"group_ratio":2}`},
	}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(100, 104, 0, "", nil)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, 0.8, rows[0].CostRate)
	assert.Equal(t, 0.0008, rows[0].ChannelCostUSD)
	assert.Equal(t, 0.5, rows[1].CostRate)
	assert.Equal(t, 0.0005, rows[1].ChannelCostUSD)
	assert.Equal(t, 1.2, rows[2].CostRate)
	assert.Equal(t, 0.0012, rows[2].ChannelCostUSD)
	assert.NotZero(t, rows[0].CostRateVersionId)
	assert.NotEqual(t, rows[0].CostRateVersionId, rows[1].CostRateVersionId)
	assert.NotEqual(t, rows[1].CostRateVersionId, rows[2].CostRateVersionId)
}

func TestHistoricalFinancialRecordsUseHistoricalRateForDeletedChannel(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	channel := &Channel{Id: 7, Key: "key", Name: "deleted", CostRate: 0.4}
	require.NoError(t, DB.Create(channel).Error)
	_, err := appendChannelCostRateVersion(DB, channel.Id, channel.CostRate, 0)
	require.NoError(t, err)
	require.NoError(t, DB.Delete(channel).Error)
	require.NoError(t, DB.Create(&Log{
		CreatedAt: 100,
		Type:      LogTypeConsume,
		RequestId: "deleted-channel",
		ChannelId: channel.Id,
		ModelName: "gpt",
		Quota:     1000,
		Other:     `{"group_ratio":2}`,
	}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(100, 100, 0, "", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 0.4, rows[0].CostRate)
	assert.NotZero(t, rows[0].CostRateVersionId)
	assert.Equal(t, 0.001, rows[0].BaseCostUSD)
	assert.Equal(t, 0.0004, rows[0].ChannelCostUSD)
}

func TestHistoricalFinancialRecordsSkipExactRowsWithoutRequestID(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})
	require.NoError(t, DB.Create(&Log{
		CreatedAt: 100,
		Type:      LogTypeConsume,
		ChannelId: 7,
		ModelName: "gpt",
		Quota:     1000,
		Other:     `{"group_ratio":2}`,
	}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(99, 101, 0, "", []*ChannelFinancialRecord{{
		CreatedAt: 100,
		EventType: FinancialEventConsume,
		ChannelId: 7,
		ModelName: "gpt",
		Quota:     1000,
	}})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestHistoricalFinancialRecordsRespectFinancialLaunchBoundary(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &Option{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	require.NoError(t, DB.Create(&Channel{Id: 7, Key: "key", Name: "channel", CostRate: 0.5}).Error)
	require.NoError(t, DB.Create(&Option{
		Key:   ChannelFinancialLaunchOptionKey,
		Value: "101",
	}).Error)
	require.NoError(t, DB.Create(&[]Log{
		{CreatedAt: 100, Type: LogTypeConsume, RequestId: "before-launch", ChannelId: 7, ModelName: "gpt", Quota: 1000, Other: `{"group_ratio":2}`},
		{CreatedAt: 101, Type: LogTypeConsume, RequestId: "at-launch", ChannelId: 7, ModelName: "gpt", Quota: 1000, Other: `{"group_ratio":2}`},
	}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(99, 102, 0, "", nil)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "before-launch", rows[0].RequestId)
	assert.Equal(t, "at-launch", rows[1].RequestId)
	assert.False(t, rows[1].Covered)
}

func TestHistoricalFinancialRecordsDoNotTurnNegativeConsumeQuotaIntoRevenue(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &Option{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	require.NoError(t, DB.Create(&Channel{Id: 7, Key: "key", Name: "channel", CostRate: 0.5}).Error)
	require.NoError(t, DB.Create(&Log{
		CreatedAt: 100,
		Type:      LogTypeConsume,
		RequestId: "negative",
		ChannelId: 7,
		ModelName: "gpt",
		Quota:     -1000,
		Other:     `{"group_ratio":2}`,
	}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(99, 101, 0, "", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Zero(t, rows[0].RevenueUSD)
	assert.False(t, rows[0].Covered)
}

func TestHistoricalFinancialRecordsExposePostLaunchUncoveredLogs(t *testing.T) {
	setupChannelCostRateTestDB(t)
	previousLogDB := LOG_DB
	previousQuotaPerUnit := common.QuotaPerUnit
	LOG_DB = DB
	common.QuotaPerUnit = 500000
	require.NoError(t, DB.AutoMigrate(&Log{}, &Option{}, &ChannelFinancialRecord{}))
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	require.NoError(t, DB.Create(&Channel{Id: 7, Key: "key", Name: "channel", CostRate: 0.5}).Error)
	require.NoError(t, DB.Create(&Option{
		Key:   ChannelFinancialLaunchOptionKey,
		Value: "100",
	}).Error)
	require.NoError(t, DB.Create(&[]Log{
		{CreatedAt: 100, Type: LogTypeConsume, RequestId: "settled", ChannelId: 7, ModelName: "gpt", Quota: 1000, Other: `{"financial_settled":true}`},
		{CreatedAt: 101, Type: LogTypeConsume, RequestId: "failed", ChannelId: 7, ModelName: "gpt", Quota: 1000, Other: `{"financial_settled":false}`},
		{CreatedAt: 102, Type: LogTypeConsume, RequestId: "unknown", ChannelId: 7, ModelName: "gpt", Quota: 1000, Other: `{}`},
	}).Error)

	rows, err := GetHistoricalChannelFinancialRecords(100, 102, 0, "", nil)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, "settled", rows[0].RequestId)
	assert.Equal(t, 0.002, rows[0].RevenueUSD)
	assert.False(t, rows[0].Covered)
	assert.Equal(t, "failed", rows[1].RequestId)
	assert.Zero(t, rows[1].RevenueUSD)
	assert.False(t, rows[1].Covered)
	assert.False(t, rows[1].Estimated)
	assert.Equal(t, "unknown", rows[2].RequestId)
	assert.Zero(t, rows[2].RevenueUSD)
	assert.False(t, rows[2].Covered)
	assert.False(t, rows[2].Estimated)
}
