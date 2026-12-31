package model

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrMonitorBinding = errors.New("channel is missing or already bound")

type BalanceChannelOption struct {
	Id   int    `json:"id"`
	Name string `json:"name"`
}

func BalanceChannelOptions(ctx context.Context) ([]BalanceChannelOption, error) {
	var options []BalanceChannelOption
	err := DB.WithContext(ctx).Model(&Channel{}).Select("id", "name").Order("id").Find(&options).Error
	return options, err
}

// Lock selected channels before checking for other owners. On SQLite a
// concurrent update cannot commit over a stale read transaction.
func (m *ChannelBalanceMonitor) SaveBindings(ctx context.Context, ids []int) error {
	if ids == nil {
		return m.Store(ctx)
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	if len(ids) > 0 && (ids[0] <= 0 || len(slices.Compact(ids)) != len(ids)) {
		return ErrMonitorBinding
	}
	if slices.Equal(ids, m.ChannelIDs) {
		return m.Store(ctx)
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(ids) > 0 {
			var found []int
			if err := lockForUpdate(tx).Model(&Channel{}).Where("id IN ?", ids).Order("id").Pluck("id", &found).Error; err != nil {
				return err
			}
			if !slices.Equal(ids, found) {
				return ErrMonitorBinding
			}
			var others []ChannelBalanceMonitor
			if err := tx.Select("channel_ids").Where("id <> ?", m.Id).Find(&others).Error; err != nil {
				return err
			}
			for _, other := range others {
				for _, id := range other.ChannelIDs {
					if _, ok := slices.BinarySearch(ids, id); ok {
						return ErrMonitorBinding
					}
				}
			}
		}
		m.ChannelIDs = ids
		// Unlinking is not proof of recovery. Leave the channel off and
		// relinquish ownership so a later rebind cannot enable it.
		m.DisabledIDs = slices.DeleteFunc(m.DisabledIDs, func(id int) bool { return !slices.Contains(ids, id) })
		m.ProtectedIDs = nil
		m.AlertKey, m.AlertText, m.MailStatus, m.MailAt = "", "", "", 0
		return m.store(tx)
	})
}

const balanceDisableReason = "Low balance, monitor #"

func (c *Channel) hasBalanceDisableReason() bool {
	reason, _ := c.GetOtherInfo()["status_reason"].(string)
	return strings.HasPrefix(reason, balanceDisableReason)
}

type balanceRoute struct{ group, model string }

// Cached routing uses Channel fields, uncached routing uses Ability rows.
// Only count a backup when both routes exist. Protect a channel even when
// just one of its routes would be lost.
func balanceRouteCoverage(tx *gorm.DB, channels []Channel, linkedModels *gorm.DB) (map[int]map[balanceRoute]bool, map[balanceRoute]int, error) {
	routes := make(map[int]map[balanceRoute]bool)
	counts := make(map[balanceRoute]int)
	for i := range channels {
		c := &channels[i]
		if c.Status != common.ChannelStatusEnabled {
			continue
		}
		pairs := make(map[balanceRoute]bool)
		models := c.GetModels()
		for _, group := range c.GetGroups() {
			for _, model := range models {
				pairs[balanceRoute{group, model}] = false
			}
		}
		routes[c.Id] = pairs
	}
	var abilities []Ability
	if err := tx.Select("group", "model", "channel_id").Where("enabled = ? AND model IN (?)", true, linkedModels).Find(&abilities).Error; err != nil {
		return nil, nil, err
	}
	for _, a := range abilities {
		pairs := routes[a.ChannelId]
		if pairs == nil {
			continue
		}
		pair := balanceRoute{a.Group, a.Model}
		if _, exists := pairs[pair]; exists {
			pairs[pair] = true
			counts[pair]++
		} else {
			pairs[pair] = false
		}
	}
	return routes, counts, nil
}

var balanceRoutingLock sync.Mutex

// ReconcileBalanceChannels runs only after a successful balance lookup.
// Serialize local SQLite workers and lock channels in ID order across nodes.
// The monitor revision protects the whole transaction from expired leases.
func (m *ChannelBalanceMonitor) ReconcileBalanceChannels(ctx context.Context) ([]int, error) {
	if len(m.ChannelIDs) == 0 || m.Balance == nil || *m.Balance == m.Threshold {
		return nil, nil
	}
	low := *m.Balance < m.Threshold
	if !low && len(m.DisabledIDs) == 0 {
		m.ProtectedIDs = nil
		return nil, nil
	}
	balanceRoutingLock.Lock()
	defer balanceRoutingLock.Unlock()
	next := *m
	next.DisabledIDs, next.ProtectedIDs = nil, nil
	var changed []int
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// A backup must serve a model currently enabled on a linked channel.
		// Avoid locking unrelated channels on every low-balance check.
		models := tx.Model(&Ability{}).Select("model").Where("channel_id IN ? AND enabled = ?", m.ChannelIDs, true)
		query := lockForUpdate(tx).Where("id IN ?", m.ChannelIDs)
		if low {
			backups := tx.Model(&Ability{}).Select("channel_id").Where("enabled = ? AND model IN (?)", true, models)
			query = query.Or("status = ? AND id IN (?)", common.ChannelStatusEnabled, backups)
		}
		var rows []Channel
		if err := query.Select("id", "status", "group", "models", "other_info").Order("id").Find(&rows).Error; err != nil {
			return err
		}
		var routes map[int]map[balanceRoute]bool
		var counts map[balanceRoute]int
		if low {
			var err error
			routes, counts, err = balanceRouteCoverage(tx, rows, models)
			if err != nil {
				return err
			}
		}
		reason := balanceDisableReason + strconv.Itoa(m.Id)
		for i := range rows {
			c := &rows[i]
			if _, ok := slices.BinarySearch(m.ChannelIDs, c.Id); !ok {
				continue
			}
			info := map[string]any{}
			if c.OtherInfo != "" {
				if err := common.UnmarshalJsonStr(c.OtherInfo, &info); err != nil {
					return err
				}
				if info == nil {
					info = map[string]any{}
				}
			}
			owned := c.Status == common.ChannelStatusManuallyDisabled && info["status_reason"] == reason && slices.Contains(m.DisabledIDs, c.Id)
			if low {
				if owned {
					next.DisabledIDs = append(next.DisabledIDs, c.Id)
					continue
				}
				if c.Status != common.ChannelStatusEnabled {
					continue
				}
				pairs := routes[c.Id]
				covered := len(pairs) > 0
				for pair, active := range pairs {
					if !active || counts[pair] < 2 {
						covered = false
						break
					}
				}
				if !covered {
					next.ProtectedIDs = append(next.ProtectedIDs, c.Id)
					continue
				}
				for pair := range pairs {
					counts[pair]--
				}
				next.DisabledIDs = append(next.DisabledIDs, c.Id)
				// Use the manual hold status so a passing model test cannot clear it.
				c.Status = common.ChannelStatusManuallyDisabled
				info["status_reason"] = reason
			} else {
				if !owned {
					continue
				}
				c.Status = common.ChannelStatusEnabled
				info["status_reason"] = ""
			}
			info["status_time"] = common.GetTimestamp()
			encoded, err := common.Marshal(info)
			if err != nil {
				return err
			}
			if err := tx.Model(c).Updates(map[string]any{"status": c.Status, "other_info": string(encoded)}).Error; err != nil {
				return err
			}
			changed = append(changed, c.Id)
		}
		if len(changed) > 0 {
			if err := tx.Model(&Ability{}).Where("channel_id IN ?", changed).Update("enabled", !low).Error; err != nil {
				return err
			}
			if err := bumpSyncTopic(tx, SyncTopicChannels); err != nil {
				return err
			}
		} else if slices.Equal(next.DisabledIDs, m.DisabledIDs) && slices.Equal(next.ProtectedIDs, m.ProtectedIDs) {
			return nil
		}
		return next.store(tx)
	})
	if err != nil {
		return nil, err
	}
	*m = next
	if len(changed) > 0 {
		InitChannelCache()
	}
	return changed, nil
}
