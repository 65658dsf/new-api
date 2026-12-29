package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
)

// ChannelBalanceMonitor never participates in model routing. The encrypted
// credentials and the frozen mail request are private to the worker.
type ChannelBalanceMonitor struct {
	Id              int      `json:"id" gorm:"primaryKey"`
	Name            string   `json:"name" gorm:"type:varchar(128)"`
	BaseURL         string   `json:"base_url" gorm:"type:text"`
	Email           string   `json:"email" gorm:"type:varchar(254)"`
	ClientID        string   `json:"client_id" gorm:"type:varchar(255)"`
	Credentials     string   `json:"-" gorm:"type:text"`
	Threshold       float64  `json:"threshold"`
	IntervalSeconds int      `json:"interval_seconds"`
	Enabled         bool     `json:"enabled"`
	Balance         *float64 `json:"balance"`
	CheckedAt       int64    `json:"checked_at"`
	QueryError      string   `json:"query_error"`
	MailStatus      string   `json:"mail_status"`
	MailAt          int64    `json:"mail_at"`
	AlertKey        string   `json:"-"`
	AlertText       string   `json:"-" gorm:"type:text"`
	NextCheck       int64    `json:"next_check" gorm:"index"`
	BusyUntil       int64    `json:"busy_until"`
	Revision        string   `json:"-"`
}

var ErrMonitorChanged = errors.New("balance monitor changed or is busy")

func ListBalanceMonitors(ctx context.Context, dueAt int64) ([]ChannelBalanceMonitor, error) {
	var rows []ChannelBalanceMonitor
	query := DB.WithContext(ctx)
	if dueAt > 0 {
		query = query.Where("enabled = ? AND next_check <= ? AND busy_until <= ?", true, dueAt, dueAt).Order("next_check").Limit(32)
	}
	err := query.Order("id").Find(&rows).Error
	return rows, err
}

func GetBalanceMonitor(ctx context.Context, id int) (*ChannelBalanceMonitor, error) {
	var row ChannelBalanceMonitor
	err := DB.WithContext(ctx).First(&row, id).Error
	return &row, err
}

// A compare-and-swap claims work across nodes without keeping a transaction
// open during upstream HTTP calls. A crashed worker's lease expires.
func (m *ChannelBalanceMonitor) Store(ctx context.Context) error {
	previous := m.Revision
	m.Revision = common.GetUUID()
	db := DB.WithContext(ctx)
	if m.Id == 0 {
		return db.Create(m).Error
	}
	result := db.Model(m).Where("revision = ?", previous).Select("*").Omit("id").Updates(m)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMonitorChanged
	}
	return nil
}

func DeleteBalanceMonitor(ctx context.Context, id int) error {
	result := DB.WithContext(ctx).Where("id = ? AND busy_until <= ?", id, common.GetTimestamp()).Delete(&ChannelBalanceMonitor{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMonitorChanged
	}
	return nil
}
