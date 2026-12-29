package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/samber/hot"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Subscription duration units
const (
	SubscriptionDurationYear   = "year"
	SubscriptionDurationMonth  = "month"
	SubscriptionDurationDay    = "day"
	SubscriptionDurationHour   = "hour"
	SubscriptionDurationCustom = "custom"
)

// Subscription quota reset period
const (
	SubscriptionResetNever   = "never"
	SubscriptionResetDaily   = "daily"
	SubscriptionResetWeekly  = "weekly"
	SubscriptionResetMonthly = "monthly"
	SubscriptionResetCustom  = "custom"
)

const subscriptionStatusDeleted = "deleted"

var (
	ErrSubscriptionOrderNotFound      = errors.New("subscription order not found")
	ErrSubscriptionOrderStatusInvalid = errors.New("subscription order status invalid")
)

const (
	subscriptionPlanCacheNamespace     = "new-api:subscription_plan:v1"
	subscriptionPlanInfoCacheNamespace = "new-api:subscription_plan_info:v1"
)

var (
	subscriptionPlanCacheOnce     sync.Once
	subscriptionPlanInfoCacheOnce sync.Once

	subscriptionPlanCache     *cachex.HybridCache[SubscriptionPlan]
	subscriptionPlanInfoCache *cachex.HybridCache[SubscriptionPlanInfo]
)

func subscriptionPlanCacheTTL() time.Duration {
	ttlSeconds := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_CACHE_TTL", 300)
	if ttlSeconds <= 0 {
		ttlSeconds = 300
	}
	return time.Duration(ttlSeconds) * time.Second
}

func subscriptionPlanInfoCacheTTL() time.Duration {
	ttlSeconds := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_INFO_CACHE_TTL", 120)
	if ttlSeconds <= 0 {
		ttlSeconds = 120
	}
	return time.Duration(ttlSeconds) * time.Second
}

func subscriptionPlanCacheCapacity() int {
	capacity := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_CACHE_CAP", 5000)
	if capacity <= 0 {
		capacity = 5000
	}
	return capacity
}

func subscriptionPlanInfoCacheCapacity() int {
	capacity := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_INFO_CACHE_CAP", 10000)
	if capacity <= 0 {
		capacity = 10000
	}
	return capacity
}

func getSubscriptionPlanCache() *cachex.HybridCache[SubscriptionPlan] {
	subscriptionPlanCacheOnce.Do(func() {
		ttl := subscriptionPlanCacheTTL()
		subscriptionPlanCache = cachex.NewHybridCache[SubscriptionPlan](cachex.HybridCacheConfig[SubscriptionPlan]{
			Namespace: cachex.Namespace(subscriptionPlanCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[SubscriptionPlan]{},
			Memory: func() *hot.HotCache[string, SubscriptionPlan] {
				return hot.NewHotCache[string, SubscriptionPlan](hot.LRU, subscriptionPlanCacheCapacity()).
					WithTTL(ttl).
					WithJanitor().
					Build()
			},
		})
	})
	return subscriptionPlanCache
}

func getSubscriptionPlanInfoCache() *cachex.HybridCache[SubscriptionPlanInfo] {
	subscriptionPlanInfoCacheOnce.Do(func() {
		ttl := subscriptionPlanInfoCacheTTL()
		subscriptionPlanInfoCache = cachex.NewHybridCache[SubscriptionPlanInfo](cachex.HybridCacheConfig[SubscriptionPlanInfo]{
			Namespace: cachex.Namespace(subscriptionPlanInfoCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[SubscriptionPlanInfo]{},
			Memory: func() *hot.HotCache[string, SubscriptionPlanInfo] {
				return hot.NewHotCache[string, SubscriptionPlanInfo](hot.LRU, subscriptionPlanInfoCacheCapacity()).
					WithTTL(ttl).
					WithJanitor().
					Build()
			},
		})
	})
	return subscriptionPlanInfoCache
}

func subscriptionPlanCacheKey(id int) string {
	if id <= 0 {
		return ""
	}
	return strconv.Itoa(id)
}

// InvalidateSubscriptionPlanCache drops a plan written on this node from the
// cache and tells the other nodes to drop their copies.
func InvalidateSubscriptionPlanCache(planId int) {
	if planId <= 0 {
		return
	}
	cache := getSubscriptionPlanCache()
	_, _ = cache.DeleteMany([]string{subscriptionPlanCacheKey(planId)})
	infoCache := getSubscriptionPlanInfoCache()
	_ = infoCache.Purge()
	BumpSyncTopic(SyncTopicSubscriptionPlans)
}

// PurgeSubscriptionPlanCache drops every cached plan, so the next reads load
// them from the database.
func PurgeSubscriptionPlanCache() error {
	if err := getSubscriptionPlanCache().Purge(); err != nil {
		return err
	}
	return getSubscriptionPlanInfoCache().Purge()
}

// Subscription plan
type SubscriptionPlan struct {
	Id int `json:"id"`

	Title    string `json:"title" gorm:"type:varchar(128);not null"`
	Subtitle string `json:"subtitle" gorm:"type:varchar(255);default:''"`

	// Display money amount (follow existing code style: float64 for money)
	PriceAmount float64 `json:"price_amount" gorm:"type:decimal(10,6);not null;default:0"`
	Currency    string  `json:"currency" gorm:"type:varchar(8);not null;default:'USD'"`

	DurationUnit  string `json:"duration_unit" gorm:"type:varchar(16);not null;default:'month'"`
	DurationValue int    `json:"duration_value" gorm:"type:int;not null;default:1"`
	CustomSeconds int64  `json:"custom_seconds" gorm:"type:bigint;not null;default:0"`

	Enabled   bool `json:"enabled" gorm:"default:true"`
	SortOrder int  `json:"sort_order" gorm:"type:int;default:0"`

	AllowBalancePay *bool `json:"allow_balance_pay"`

	// Allow falling back to wallet balance after subscription quota is exhausted (empty = true)
	AllowWalletOverflow *bool `json:"allow_wallet_overflow"`

	StripePriceId         string `json:"stripe_price_id" gorm:"type:varchar(128);default:''"`
	CreemProductId        string `json:"creem_product_id" gorm:"type:varchar(128);default:''"`
	WaffoPancakeProductId string `json:"waffo_pancake_product_id" gorm:"type:varchar(128);default:''"`

	// Max purchases per user (0 = unlimited)
	MaxPurchasePerUser int `json:"max_purchase_per_user" gorm:"type:int;default:0"`

	// Upgrade user group after purchase (empty = no change)
	UpgradeGroup string `json:"upgrade_group" gorm:"type:varchar(64);default:''"`

	// Downgrade user group on expiry (empty = revert to the group held before purchase)
	DowngradeGroup string `json:"downgrade_group" gorm:"type:varchar(64);default:''"`

	// Subscription quota only applies when the request uses this group (empty = all groups)
	BillingGroup string `json:"billing_group" gorm:"type:varchar(64);default:''"`

	// Total quota (amount in quota units, 0 = unlimited)
	TotalAmount int64 `json:"total_amount" gorm:"type:bigint;not null;default:0"`

	// Quota reset period for plan
	QuotaResetPeriod        string `json:"quota_reset_period" gorm:"type:varchar(16);default:'never'"`
	QuotaResetCustomSeconds int64  `json:"quota_reset_custom_seconds" gorm:"type:bigint;default:0"`

	CreatedAt int64 `json:"created_at" gorm:"bigint"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

func (p *SubscriptionPlan) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	p.CreatedAt = now
	p.UpdatedAt = now
	return nil
}

func (p *SubscriptionPlan) BeforeUpdate(tx *gorm.DB) error {
	p.UpdatedAt = common.GetTimestamp()
	return nil
}

func (p *SubscriptionPlan) NormalizeDefaults() {
	if p.AllowBalancePay == nil {
		p.AllowBalancePay = common.GetPointer(true)
	}
	if p.AllowWalletOverflow == nil {
		p.AllowWalletOverflow = common.GetPointer(true)
	}
}

// Subscription order (payment -> webhook -> create UserSubscription)
type SubscriptionOrder struct {
	Id     int     `json:"id"`
	UserId int     `json:"user_id" gorm:"index"`
	PlanId int     `json:"plan_id" gorm:"index"`
	Money  float64 `json:"money"`

	TradeNo         string `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	Status          string `json:"status"`
	CreateTime      int64  `json:"create_time"`
	CompleteTime    int64  `json:"complete_time"`

	ProviderPayload string `json:"provider_payload" gorm:"type:text"`
}

func (o *SubscriptionOrder) Insert() error {
	if o.CreateTime == 0 {
		o.CreateTime = common.GetTimestamp()
	}
	return DB.Create(o).Error
}

func (o *SubscriptionOrder) Update() error {
	return DB.Save(o).Error
}

func GetSubscriptionOrderByTradeNo(tradeNo string) *SubscriptionOrder {
	order, _ := FindSubscriptionOrderByTradeNo(tradeNo)
	return order
}

// FindSubscriptionOrderByTradeNo returns (nil, nil) for a missing order and
// preserves database errors so webhook callers can request redelivery.
func FindSubscriptionOrderByTradeNo(tradeNo string) (*SubscriptionOrder, error) {
	if tradeNo == "" {
		return nil, nil
	}
	var order SubscriptionOrder
	err := DB.Where("trade_no = ?", tradeNo).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &order, nil
}

// User subscription instance
type UserSubscription struct {
	Id     int `json:"id"`
	UserId int `json:"user_id" gorm:"index;index:idx_user_sub_active,priority:1"`
	PlanId int `json:"plan_id" gorm:"index"`

	AmountTotal int64 `json:"amount_total" gorm:"type:bigint;not null;default:0"`
	AmountUsed  int64 `json:"amount_used" gorm:"type:bigint;not null;default:0"`

	StartTime int64  `json:"start_time" gorm:"bigint"`
	EndTime   int64  `json:"end_time" gorm:"bigint;index;index:idx_user_sub_active,priority:3"`
	Status    string `json:"status" gorm:"type:varchar(32);index;index:idx_user_sub_active,priority:2"` // active/expired/cancelled; deleted is internal

	Source string `json:"source" gorm:"type:varchar(32);default:'order'"` // order/admin

	LastResetTime int64 `json:"last_reset_time" gorm:"type:bigint;default:0"`
	NextResetTime int64 `json:"next_reset_time" gorm:"type:bigint;default:0;index"`

	UpgradeGroup  string `json:"upgrade_group" gorm:"type:varchar(64);default:''"`
	PrevUserGroup string `json:"prev_user_group" gorm:"type:varchar(64);default:''"`

	// Downgrade target group on expiry (snapshot from plan; empty = revert to PrevUserGroup)
	DowngradeGroup string `json:"downgrade_group" gorm:"type:varchar(64);default:''"`

	// Whether wallet fallback is allowed after this subscription's quota is exhausted (snapshot from plan)
	AllowWalletOverflow bool `json:"allow_wallet_overflow"`

	// BillingGroup limits subscription quota usage to a specific request group (empty = all groups).
	BillingGroup string `json:"billing_group" gorm:"type:varchar(64);default:''"`

	// Quota reset settings are snapshots from the plan. Keeping them on the
	// subscription makes an instance edit independent from later plan changes.
	// Empty values are kept for legacy rows and fall back to the plan settings.
	QuotaResetPeriod        string `json:"quota_reset_period" gorm:"type:varchar(16)"`
	QuotaResetCustomSeconds int64  `json:"quota_reset_custom_seconds" gorm:"type:bigint"`

	CreatedAt int64 `json:"created_at" gorm:"bigint"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

func (s *UserSubscription) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	s.CreatedAt = now
	s.UpdatedAt = now
	return nil
}

func (s *UserSubscription) BeforeUpdate(tx *gorm.DB) error {
	s.UpdatedAt = common.GetTimestamp()
	return nil
}

type SubscriptionSummary struct {
	Subscription *UserSubscription `json:"subscription"`
}

// UserSubscriptionUpdate contains the mutable, per-instance subscription
// settings. Pointer fields let PATCH requests distinguish an omitted value
// from an explicit zero/false value.
type UserSubscriptionUpdate struct {
	AmountTotal             *int64  `json:"amount_total"`
	StartTime               *int64  `json:"start_time"`
	EndTime                 *int64  `json:"end_time"`
	Status                  *string `json:"status"`
	AllowWalletOverflow     *bool   `json:"allow_wallet_overflow"`
	UpgradeGroup            *string `json:"upgrade_group"`
	DowngradeGroup          *string `json:"downgrade_group"`
	BillingGroup            *string `json:"billing_group"`
	QuotaResetPeriod        *string `json:"quota_reset_period"`
	QuotaResetCustomSeconds *int64  `json:"quota_reset_custom_seconds"`
}

type AdminSubscriptionUserInfo struct {
	Id          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
}

type AdminSubscriptionPlanInfo struct {
	Id                      int    `json:"id"`
	Title                   string `json:"title"`
	QuotaResetPeriod        string `json:"quota_reset_period"`
	QuotaResetCustomSeconds int64  `json:"quota_reset_custom_seconds"`
}

type AdminSubscriptionRecord struct {
	Subscription UserSubscription           `json:"subscription"`
	User         *AdminSubscriptionUserInfo `json:"user,omitempty"`
	Plan         *AdminSubscriptionPlanInfo `json:"plan,omitempty"`
}

type AdminSubscriptionQueryOptions struct {
	Keyword string
	Status  string
	PlanId  int
}

type SubscriptionResetResult struct {
	PlanId           int    `json:"plan_id"`
	MatchedCount     int    `json:"matched_count"`
	ResetCount       int    `json:"reset_count"`
	UserCount        int    `json:"user_count"`
	AdvanceResetTime bool   `json:"advance_reset_time"`
	PlanTitle        string `json:"-"`
	AffectedUserIds  []int  `json:"-"`
}

func isUserSubscriptionActiveAt(sub *UserSubscription, now int64) bool {
	return sub != nil &&
		strings.TrimSpace(sub.Status) == "active" &&
		sub.StartTime > 0 &&
		sub.StartTime <= now &&
		sub.EndTime > now
}

func applyActiveSubscriptionWindow(query *gorm.DB, now int64) *gorm.DB {
	return query.Where(
		"status = ? AND start_time > 0 AND start_time <= ? AND end_time > ?",
		"active",
		now,
		now,
	)
}

func calcPlanEndTime(start time.Time, plan *SubscriptionPlan) (int64, error) {
	if plan == nil {
		return 0, errors.New("plan is nil")
	}
	if plan.DurationValue <= 0 && plan.DurationUnit != SubscriptionDurationCustom {
		return 0, errors.New("duration_value must be > 0")
	}
	switch plan.DurationUnit {
	case SubscriptionDurationYear:
		return start.AddDate(plan.DurationValue, 0, 0).Unix(), nil
	case SubscriptionDurationMonth:
		return start.AddDate(0, plan.DurationValue, 0).Unix(), nil
	case SubscriptionDurationDay:
		return start.Add(time.Duration(plan.DurationValue) * 24 * time.Hour).Unix(), nil
	case SubscriptionDurationHour:
		return start.Add(time.Duration(plan.DurationValue) * time.Hour).Unix(), nil
	case SubscriptionDurationCustom:
		if plan.CustomSeconds <= 0 {
			return 0, errors.New("custom_seconds must be > 0")
		}
		return start.Add(time.Duration(plan.CustomSeconds) * time.Second).Unix(), nil
	default:
		return 0, fmt.Errorf("invalid duration_unit: %s", plan.DurationUnit)
	}
}

func NormalizeResetPeriod(period string) string {
	switch strings.TrimSpace(period) {
	case SubscriptionResetDaily, SubscriptionResetWeekly, SubscriptionResetMonthly, SubscriptionResetCustom:
		return strings.TrimSpace(period)
	default:
		return SubscriptionResetNever
	}
}

func calcNextResetTime(base time.Time, plan *SubscriptionPlan, endUnix int64) int64 {
	if plan == nil {
		return 0
	}
	period := NormalizeResetPeriod(plan.QuotaResetPeriod)
	if period == SubscriptionResetNever {
		return 0
	}
	var next time.Time
	switch period {
	case SubscriptionResetDaily:
		next = time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).
			AddDate(0, 0, 1)
	case SubscriptionResetWeekly:
		// Align to next Monday 00:00
		weekday := int(base.Weekday()) // Sunday=0
		// Convert to Monday=1..Sunday=7
		if weekday == 0 {
			weekday = 7
		}
		daysUntil := 8 - weekday
		next = time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).
			AddDate(0, 0, daysUntil)
	case SubscriptionResetMonthly:
		// Align to first day of next month 00:00
		next = time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, base.Location()).
			AddDate(0, 1, 0)
	case SubscriptionResetCustom:
		if plan.QuotaResetCustomSeconds <= 0 {
			return 0
		}
		next = base.Add(time.Duration(plan.QuotaResetCustomSeconds) * time.Second)
	default:
		return 0
	}
	if endUnix > 0 && next.Unix() > endUnix {
		return 0
	}
	return next.Unix()
}

// subscriptionResetSettings returns the reset configuration for one
// subscription. New rows carry a snapshot; legacy rows have an empty period
// and intentionally fall back to the current plan until they are edited.
func subscriptionResetSettings(sub *UserSubscription, plan *SubscriptionPlan) (string, int64) {
	if sub != nil && strings.TrimSpace(sub.QuotaResetPeriod) != "" {
		period := NormalizeResetPeriod(sub.QuotaResetPeriod)
		customSeconds := sub.QuotaResetCustomSeconds
		if period != SubscriptionResetCustom {
			customSeconds = 0
		}
		return period, customSeconds
	}
	if plan == nil {
		return SubscriptionResetNever, 0
	}
	period := NormalizeResetPeriod(plan.QuotaResetPeriod)
	customSeconds := plan.QuotaResetCustomSeconds
	if period != SubscriptionResetCustom {
		customSeconds = 0
	}
	return period, customSeconds
}

func calcNextSubscriptionResetTime(base time.Time, sub *UserSubscription, plan *SubscriptionPlan, endUnix int64) int64 {
	period, customSeconds := subscriptionResetSettings(sub, plan)
	if period == SubscriptionResetNever {
		return 0
	}
	if period == SubscriptionResetCustom {
		if customSeconds <= 0 {
			return 0
		}
		next := base.Add(time.Duration(customSeconds) * time.Second)
		if endUnix > 0 && next.Unix() > endUnix {
			return 0
		}
		return next.Unix()
	}
	// Reuse the existing calendar alignment implementation while preserving
	// the instance's snapshot period.
	snapshot := &SubscriptionPlan{QuotaResetPeriod: period}
	return calcNextResetTime(base, snapshot, endUnix)
}

func GetSubscriptionPlanById(id int) (*SubscriptionPlan, error) {
	return getSubscriptionPlanByIdTx(nil, id)
}

func getSubscriptionPlanByIdTx(tx *gorm.DB, id int) (*SubscriptionPlan, error) {
	if id <= 0 {
		return nil, errors.New("invalid plan id")
	}
	key := subscriptionPlanCacheKey(id)
	if key != "" {
		if cached, found, err := getSubscriptionPlanCache().Get(key); err == nil && found {
			cached.NormalizeDefaults()
			return &cached, nil
		}
	}
	var plan SubscriptionPlan
	query := DB
	if tx != nil {
		query = tx
	}
	if err := query.Where("id = ?", id).First(&plan).Error; err != nil {
		return nil, err
	}
	plan.NormalizeDefaults()
	_ = getSubscriptionPlanCache().SetWithTTL(key, plan, subscriptionPlanCacheTTL())
	return &plan, nil
}

func CountUserSubscriptionsByPlan(userId int, planId int) (int64, error) {
	if userId <= 0 || planId <= 0 {
		return 0, errors.New("invalid userId or planId")
	}
	var count int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND plan_id = ? AND (status IS NULL OR status <> ?)", userId, planId, subscriptionStatusDeleted).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func getUserGroupByIdTx(tx *gorm.DB, userId int) (string, error) {
	if userId <= 0 {
		return "", errors.New("invalid userId")
	}
	if tx == nil {
		tx = DB
	}
	var group string
	if err := lockForUpdate(tx).Model(&User{}).Where("id = ?", userId).Select(commonGroupCol).Find(&group).Error; err != nil {
		return "", err
	}
	return group, nil
}

func downgradeUserGroupForSubscriptionTx(tx *gorm.DB, sub *UserSubscription, now int64) (string, error) {
	if tx == nil || sub == nil {
		return "", errors.New("invalid downgrade args")
	}
	downgradeGroup := strings.TrimSpace(sub.DowngradeGroup)
	upgradeGroup := strings.TrimSpace(sub.UpgradeGroup)
	// Nothing to do if neither an explicit downgrade target nor an upgrade snapshot exists.
	if downgradeGroup == "" && upgradeGroup == "" {
		return "", nil
	}
	currentGroup, err := getUserGroupByIdTx(tx, sub.UserId)
	if err != nil {
		return "", err
	}
	// If another active upgraded subscription exists, keep the current group.
	var activeSub UserSubscription
	activeQuery := applyActiveSubscriptionWindow(tx, now).
		Where("user_id = ? AND id <> ? AND upgrade_group <> ''", sub.UserId, sub.Id).
		Order("end_time desc, id desc").
		Limit(1).
		Find(&activeSub)
	if activeQuery.Error == nil && activeQuery.RowsAffected > 0 {
		return "", nil
	}
	// Determine the downgrade target: an explicit downgrade group takes precedence,
	// otherwise revert to the group held before purchase (legacy behavior).
	target := downgradeGroup
	if target == "" {
		// Legacy behavior: only revert when the subscription actually elevated the user.
		if currentGroup != upgradeGroup {
			return "", nil
		}
		target = strings.TrimSpace(sub.PrevUserGroup)
	}
	if target == "" || target == currentGroup {
		return "", nil
	}
	if err := tx.Model(&User{}).Where("id = ?", sub.UserId).
		Update("group", target).Error; err != nil {
		return "", err
	}
	return target, nil
}

func CreateUserSubscriptionFromPlanTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, source string) (*UserSubscription, error) {
	if tx == nil {
		return nil, errors.New("tx is nil")
	}
	if plan == nil || plan.Id == 0 {
		return nil, errors.New("invalid plan")
	}
	if userId <= 0 {
		return nil, errors.New("invalid user id")
	}
	if plan.MaxPurchasePerUser > 0 {
		var count int64
		if err := tx.Model(&UserSubscription{}).
			Where("user_id = ? AND plan_id = ? AND (status IS NULL OR status <> ?)", userId, plan.Id, subscriptionStatusDeleted).
			Count(&count).Error; err != nil {
			return nil, err
		}
		if count >= int64(plan.MaxPurchasePerUser) {
			return nil, common.NewMessage("Purchase limit for this plan has been reached")
		}
	}
	nowUnix := getDBTimestampTx(tx)
	now := time.Unix(nowUnix, 0)
	endUnix, err := calcPlanEndTime(now, plan)
	if err != nil {
		return nil, err
	}
	resetBase := now
	nextReset := calcNextResetTime(resetBase, plan, endUnix)
	lastReset := int64(0)
	if nextReset > 0 {
		lastReset = now.Unix()
	}
	upgradeGroup := strings.TrimSpace(plan.UpgradeGroup)
	prevGroup := ""
	if upgradeGroup != "" {
		currentGroup, err := getUserGroupByIdTx(tx, userId)
		if err != nil {
			return nil, err
		}
		if currentGroup != upgradeGroup {
			prevGroup = currentGroup
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("group", upgradeGroup).Error; err != nil {
				return nil, err
			}
		}
	}
	allowWalletOverflow := true
	if plan.AllowWalletOverflow != nil {
		allowWalletOverflow = *plan.AllowWalletOverflow
	}
	quotaResetPeriod := NormalizeResetPeriod(plan.QuotaResetPeriod)
	quotaResetCustomSeconds := int64(0)
	if quotaResetPeriod == SubscriptionResetCustom {
		quotaResetCustomSeconds = plan.QuotaResetCustomSeconds
	}
	sub := &UserSubscription{
		UserId:                  userId,
		PlanId:                  plan.Id,
		AmountTotal:             plan.TotalAmount,
		AmountUsed:              0,
		StartTime:               now.Unix(),
		EndTime:                 endUnix,
		Status:                  "active",
		Source:                  source,
		LastResetTime:           lastReset,
		NextResetTime:           nextReset,
		UpgradeGroup:            upgradeGroup,
		PrevUserGroup:           prevGroup,
		DowngradeGroup:          strings.TrimSpace(plan.DowngradeGroup),
		BillingGroup:            strings.TrimSpace(plan.BillingGroup),
		AllowWalletOverflow:     allowWalletOverflow,
		QuotaResetPeriod:        quotaResetPeriod,
		QuotaResetCustomSeconds: quotaResetCustomSeconds,
		CreatedAt:               common.GetTimestamp(),
		UpdatedAt:               common.GetTimestamp(),
	}
	if err := tx.Create(sub).Error; err != nil {
		return nil, err
	}
	return sub, nil
}

func refreshSubscriptionUserGroupCache(userId int, operation string) {
	if err := RefreshUserGroupCache(userId); err != nil {
		common.SysError(common.LogText("failed to refresh user group cache after %s for user %d: %v", operation, userId, err))
	}
}

// Complete a subscription order (idempotent). Creates a UserSubscription snapshot from the plan.
// expectedPaymentProvider guards against cross-gateway callback attacks (empty skips the check).
// actualPaymentMethod updates the order's PaymentMethod to reflect the real payment type used (empty skips update).
func CompleteSubscriptionOrder(tradeNo string, providerPayload string, expectedPaymentProvider string, actualPaymentMethod string) error {
	if tradeNo == "" {
		return errors.New("tradeNo is empty")
	}
	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}
	var logUserId int
	var logPlanTitle string
	var logMoney float64
	var logPaymentMethod string
	var upgradeGroup string
	var subscriptionReward *inviterPercentageReward
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSubscriptionOrderNotFound
			}
			return err
		}
		if expectedPaymentProvider != "" && order.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if order.Status == common.TopUpStatusSuccess {
			return nil
		}
		if order.Status != common.TopUpStatusPending {
			return ErrSubscriptionOrderStatusInvalid
		}
		plan, err := getSubscriptionPlanByIdTx(tx, order.PlanId)
		if err != nil {
			return err
		}
		if !plan.Enabled {
			// still allow completion for already purchased orders
		}
		// 锁定用户行：并发完成同一用户的不同订单（包括多实例部署下）时，
		// 使 CreateUserSubscriptionFromPlanTx 的 MaxPurchasePerUser 检查按用户串行。
		var userRow User
		if err := lockForUpdate(tx).Select("id").Where("id = ?", order.UserId).First(&userRow).Error; err != nil {
			return err
		}
		subscription, err := CreateUserSubscriptionFromPlanTx(tx, order.UserId, plan, "order")
		if err != nil {
			return err
		}
		if subscription.PrevUserGroup != "" {
			upgradeGroup = strings.TrimSpace(subscription.UpgradeGroup)
		}
		if err := upsertSubscriptionTopUpTx(tx, &order); err != nil {
			return err
		}
		order.Status = common.TopUpStatusSuccess
		order.CompleteTime = common.GetTimestamp()
		if providerPayload != "" {
			order.ProviderPayload = providerPayload
		}
		if actualPaymentMethod != "" && order.PaymentMethod != actualPaymentMethod {
			order.PaymentMethod = actualPaymentMethod
		}
		if err := tx.Save(&order).Error; err != nil {
			return err
		}
		rewardSetting := operation_setting.GetInviterRewardSetting()
		if operation_setting.IsPaymentComplianceConfirmed() &&
			rewardSetting.Mode == operation_setting.InviterRewardModePercentage &&
			rewardSetting.Percentage > 0 {
			rewardBaseQuota, err := calcSubscriptionBalanceQuota(order.Money)
			if err != nil {
				return err
			}
			subscriptionReward, err = grantInviterPercentageRewardTx(tx, order.UserId, rewardBaseQuota)
			if err != nil {
				return err
			}
		}
		logUserId = order.UserId
		logPlanTitle = plan.Title
		logMoney = order.Money
		logPaymentMethod = order.PaymentMethod
		return nil
	})
	if err != nil {
		return err
	}
	recordInviterPercentageReward(subscriptionReward, "Invited user subscription purchase reward {{quota}}")
	if upgradeGroup != "" && logUserId > 0 {
		refreshSubscriptionUserGroupCache(logUserId, common.LogText("subscription payment completion"))
	}
	if logUserId > 0 {
		RecordLog(logUserId, LogTypeTopup, common.NewMessage("Subscription purchased, plan: {{plan}}, payment amount: {{amount}}, payment method: {{method}}", map[string]any{
			"plan":   logPlanTitle,
			"amount": fmt.Sprintf("%.2f", logMoney),
			"method": logPaymentMethod,
		}))
	}
	return nil
}

func upsertSubscriptionTopUpTx(tx *gorm.DB, order *SubscriptionOrder) error {
	if tx == nil || order == nil {
		return errors.New("invalid subscription order")
	}
	now := common.GetTimestamp()
	var topup TopUp
	if err := tx.Where("trade_no = ?", order.TradeNo).First(&topup).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			topup = TopUp{
				UserId:        order.UserId,
				Amount:        0,
				Money:         order.Money,
				TradeNo:       order.TradeNo,
				PaymentMethod: order.PaymentMethod,
				CreateTime:    order.CreateTime,
				CompleteTime:  now,
				Status:        common.TopUpStatusSuccess,
			}
			return tx.Create(&topup).Error
		}
		return err
	}
	topup.Money = order.Money
	if topup.PaymentMethod == "" {
		topup.PaymentMethod = order.PaymentMethod
	} else if topup.PaymentMethod != order.PaymentMethod {
		return ErrPaymentMethodMismatch
	}
	if topup.CreateTime == 0 {
		topup.CreateTime = order.CreateTime
	}
	topup.CompleteTime = now
	topup.Status = common.TopUpStatusSuccess
	return tx.Save(&topup).Error
}

func ExpireSubscriptionOrder(tradeNo string, expectedPaymentProvider string) error {
	if tradeNo == "" {
		return errors.New("tradeNo is empty")
	}
	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(&order).Error; err != nil {
			return ErrSubscriptionOrderNotFound
		}
		if expectedPaymentProvider != "" && order.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if order.Status != common.TopUpStatusPending {
			return nil
		}
		order.Status = common.TopUpStatusExpired
		order.CompleteTime = common.GetTimestamp()
		return tx.Save(&order).Error
	})
}

// Admin bind (no payment). Creates a UserSubscription from a plan.
func AdminBindSubscription(userId int, planId int, sourceNote string) (*common.Message, error) {
	if userId <= 0 || planId <= 0 {
		return nil, errors.New("invalid userId or planId")
	}
	plan, err := GetSubscriptionPlanById(planId)
	if err != nil {
		return nil, err
	}
	groupChanged := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		// 与 CompleteSubscriptionOrder 一致：先锁用户行，再做购买次数检查。
		var userRow User
		if err := lockForUpdate(tx).Select("id").Where("id = ?", userId).First(&userRow).Error; err != nil {
			return err
		}
		subscription, err := CreateUserSubscriptionFromPlanTx(tx, userId, plan, "admin")
		if err == nil {
			groupChanged = subscription.PrevUserGroup != ""
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if groupChanged {
		refreshSubscriptionUserGroupCache(userId, common.LogText("admin subscription creation"))
		return common.NewMessage("User group will be upgraded to {{group}}", map[string]any{"group": plan.UpgradeGroup}), nil
	}
	return nil, nil
}

func calcSubscriptionBalanceQuota(priceAmount float64) (int, error) {
	if priceAmount <= 0 {
		return 0, nil
	}
	if common.QuotaPerUnit <= 0 {
		return 0, common.NewMessage("Quota unit is misconfigured")
	}
	quota := decimal.NewFromFloat(priceAmount).
		Mul(decimal.NewFromFloat(common.QuotaPerUnit)).
		Ceil()
	return common.WalletQuotaFromDecimalStrict(quota)
}

// PurchaseSubscriptionWithBalance creates a subscription by deducting the user's wallet quota.
func PurchaseSubscriptionWithBalance(userId int, planId int) error {
	if userId <= 0 || planId <= 0 {
		return errors.New("invalid userId or planId")
	}

	var logPlanTitle string
	var logMoney float64
	var chargedQuota int
	var upgradeGroup string
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := getSubscriptionPlanByIdTx(tx, planId)
		if err != nil {
			return err
		}
		if !plan.Enabled {
			return common.NewMessage("Subscription plan is not enabled")
		}
		if plan.PriceAmount < 0 {
			return common.NewMessage("Price cannot be negative")
		}
		if plan.AllowBalancePay != nil && !*plan.AllowBalancePay {
			return common.NewMessage("This plan does not allow balance redemption")
		}

		requiredQuota, err := calcSubscriptionBalanceQuota(plan.PriceAmount)
		if err != nil {
			return err
		}

		var user User
		if err := lockForUpdate(tx).Where("id = ?", userId).First(&user).Error; err != nil {
			return err
		}
		if requiredQuota > 0 && user.Quota < requiredQuota {
			return common.NewMessage("Insufficient balance")
		}
		if requiredQuota > 0 {
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("quota", gorm.Expr("quota - ?", requiredQuota)).Error; err != nil {
				return err
			}
		}

		subscription, err := CreateUserSubscriptionFromPlanTx(tx, userId, plan, PaymentMethodBalance)
		if err != nil {
			return err
		}

		now := common.GetTimestamp()
		tradeNo := fmt.Sprintf("SUBBALUSR%dNO%s%d", userId, common.GetRandomString(6), time.Now().UnixNano())
		order := &SubscriptionOrder{
			UserId:          userId,
			PlanId:          plan.Id,
			Money:           plan.PriceAmount,
			TradeNo:         tradeNo,
			PaymentMethod:   PaymentMethodBalance,
			PaymentProvider: PaymentProviderBalance,
			Status:          common.TopUpStatusSuccess,
			CreateTime:      now,
			CompleteTime:    now,
			ProviderPayload: fmt.Sprintf("charged_quota=%d", requiredQuota),
		}
		if err := tx.Create(order).Error; err != nil {
			return err
		}

		logPlanTitle = plan.Title
		logMoney = plan.PriceAmount
		chargedQuota = requiredQuota
		if subscription.PrevUserGroup != "" {
			upgradeGroup = strings.TrimSpace(subscription.UpgradeGroup)
		}
		return nil
	})
	if err != nil {
		return err
	}

	if chargedQuota > 0 {
		if err := cacheDecrUserQuota(userId, int64(chargedQuota)); err != nil {
			common.SysLog(common.LogText("failed to decrease user quota cache after subscription balance purchase: %s", err.Error()))
		}
	}
	if upgradeGroup != "" {
		refreshSubscriptionUserGroupCache(userId, common.LogText("subscription balance purchase"))
	}
	RecordLog(userId, LogTypeTopup, common.NewMessage("Subscription purchased with balance, plan: {{plan}}, payment amount: {{amount}}, quota deducted: {{quota}}", map[string]any{
		"plan":   logPlanTitle,
		"amount": fmt.Sprintf("%.2f", logMoney),
		"quota":  chargedQuota,
	}))
	return nil
}

// GetAllActiveUserSubscriptions returns all active subscriptions for a user.
func GetAllActiveUserSubscriptions(userId int) ([]SubscriptionSummary, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var subs []UserSubscription
	err := applyActiveSubscriptionWindow(DB.Where("user_id = ?", userId), now).
		Order("end_time desc, id desc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return buildSubscriptionSummaries(subs), nil
}

// HasActiveUserSubscription returns whether the user has any active subscription.
// This is a lightweight existence check to avoid heavy pre-consume transactions.
func HasActiveUserSubscription(userId int) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var count int64
	if err := applyActiveSubscriptionWindow(
		DB.Model(&UserSubscription{}).Where("user_id = ?", userId),
		now,
	).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func applySubscriptionBillingGroupScope(query *gorm.DB, billingGroup string) *gorm.DB {
	billingGroup = strings.TrimSpace(billingGroup)
	if billingGroup == "" {
		return query.Where("(billing_group = ? OR billing_group IS NULL)", "")
	}
	return query.Where("(billing_group = ? OR billing_group = ? OR billing_group IS NULL)", billingGroup, "")
}

// HasActiveUserSubscriptionForGroup returns whether the user has an active
// subscription whose quota can be used by the specified request group.
func HasActiveUserSubscriptionForGroup(userId int, billingGroup string) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var count int64
	query := applyActiveSubscriptionWindow(
		DB.Model(&UserSubscription{}).Where("user_id = ?", userId),
		now,
	)
	if err := applySubscriptionBillingGroupScope(query, billingGroup).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// UserActiveSubscriptionsAllowWalletOverflow returns whether wallet balance may be used
// after the user's subscription quota is exhausted. A single active subscription that
// disallows wallet overflow (allow_wallet_overflow = false) blocks the fallback.
func UserActiveSubscriptionsAllowWalletOverflow(userId int) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var strictCount int64
	if err := applyActiveSubscriptionWindow(
		DB.Model(&UserSubscription{}).Where("user_id = ? AND allow_wallet_overflow = ?", userId, false),
		now,
	).
		Count(&strictCount).Error; err != nil {
		return false, err
	}
	return strictCount == 0, nil
}

func UserActiveSubscriptionsAllowWalletOverflowForGroup(userId int, billingGroup string) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var strictCount int64
	query := applyActiveSubscriptionWindow(
		DB.Model(&UserSubscription{}).Where("user_id = ? AND allow_wallet_overflow = ?", userId, false),
		now,
	)
	if err := applySubscriptionBillingGroupScope(query, billingGroup).
		Count(&strictCount).Error; err != nil {
		return false, err
	}
	return strictCount == 0, nil
}

// GetAllUserSubscriptions returns all subscriptions (active and expired) for a user.
func GetAllUserSubscriptions(userId int) ([]SubscriptionSummary, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	var subs []UserSubscription
	err := DB.Where("user_id = ? AND (status IS NULL OR status <> ?)", userId, subscriptionStatusDeleted).
		Order("end_time desc, id desc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return buildSubscriptionSummaries(subs), nil
}

func GetUserSubscriptionById(userSubscriptionId int) (*UserSubscription, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	var sub UserSubscription
	if err := DB.Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
		return nil, err
	}
	if sub.Status == subscriptionStatusDeleted {
		return nil, gorm.ErrRecordNotFound
	}
	return &sub, nil
}

func buildSubscriptionSummaries(subs []UserSubscription) []SubscriptionSummary {
	if len(subs) == 0 {
		return []SubscriptionSummary{}
	}
	result := make([]SubscriptionSummary, 0, len(subs))
	for _, sub := range subs {
		subCopy := sub
		result = append(result, SubscriptionSummary{
			Subscription: &subCopy,
		})
	}
	return result
}

func ListAdminSubscriptions(pageInfo *common.PageInfo, options AdminSubscriptionQueryOptions) ([]*AdminSubscriptionRecord, int64, error) {
	if pageInfo == nil {
		return nil, 0, errors.New("pageInfo is nil")
	}
	if pageInfo.GetPage() < 1 || pageInfo.GetPageSize() < 1 || pageInfo.GetPageSize() > 100 {
		return nil, 0, errors.New("invalid page info")
	}

	query := DB.Model(&UserSubscription{}).
		Where("status IS NULL OR status <> ?", subscriptionStatusDeleted)
	status := strings.ToLower(strings.TrimSpace(options.Status))
	now := common.GetTimestamp()
	switch status {
	case "", "all":
	case "active":
		query = applyActiveSubscriptionWindow(query, now)
	case "expired":
		query = query.Where(
			"(status = ? OR (status = ? AND (start_time <= 0 OR start_time > ? OR end_time <= ?)))",
			"expired",
			"active",
			now,
			now,
		)
	case "cancelled":
		query = query.Where("status = ?", status)
	default:
		return nil, 0, errors.New("invalid subscription status")
	}
	if options.PlanId > 0 {
		query = query.Where("plan_id = ?", options.PlanId)
	}

	keyword := strings.TrimSpace(options.Keyword)
	if keyword != "" {
		pattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		if !strings.Contains(pattern, "%") && len([]rune(keyword)) >= 2 {
			pattern = "%" + pattern + "%"
		}

		userSubquery := DB.Unscoped().Model(&User{}).
			Select("id").
			Where(
				"username LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!' OR email LIKE ? ESCAPE '!'",
				pattern,
				pattern,
				pattern,
			)
		planSubquery := DB.Model(&SubscriptionPlan{}).
			Select("id").
			Where("title LIKE ? ESCAPE '!'", pattern)
		conditions := []string{
			"source LIKE ? ESCAPE '!'",
			"user_id IN (?)",
			"plan_id IN (?)",
		}
		args := []interface{}{pattern, userSubquery, planSubquery}
		if id, err := strconv.Atoi(keyword); err == nil && id > 0 {
			conditions = append(conditions, "id = ?", "user_id = ?", "plan_id = ?")
			args = append(args, id, id, id)
		}
		query = query.Where("("+strings.Join(conditions, " OR ")+")", args...)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var subscriptions []UserSubscription
	if err := query.Order("id desc").
		Limit(pageInfo.GetPageSize()).
		Offset(pageInfo.GetStartIdx()).
		Find(&subscriptions).Error; err != nil {
		return nil, 0, err
	}
	if len(subscriptions) == 0 {
		return []*AdminSubscriptionRecord{}, total, nil
	}

	userIds := make([]int, 0, len(subscriptions))
	planIds := make([]int, 0, len(subscriptions))
	seenUsers := make(map[int]struct{}, len(subscriptions))
	seenPlans := make(map[int]struct{}, len(subscriptions))
	for _, subscription := range subscriptions {
		if _, ok := seenUsers[subscription.UserId]; !ok {
			seenUsers[subscription.UserId] = struct{}{}
			userIds = append(userIds, subscription.UserId)
		}
		if _, ok := seenPlans[subscription.PlanId]; !ok {
			seenPlans[subscription.PlanId] = struct{}{}
			planIds = append(planIds, subscription.PlanId)
		}
	}

	var users []User
	if err := DB.Unscoped().
		Select("id", "username", "display_name", "email").
		Where("id IN ?", userIds).
		Find(&users).Error; err != nil {
		return nil, 0, err
	}
	userById := make(map[int]AdminSubscriptionUserInfo, len(users))
	for _, user := range users {
		userById[user.Id] = AdminSubscriptionUserInfo{
			Id:          user.Id,
			Username:    user.Username,
			DisplayName: user.DisplayName,
			Email:       user.Email,
		}
	}

	var plans []SubscriptionPlan
	if err := DB.Select("id", "title", "quota_reset_period", "quota_reset_custom_seconds").
		Where("id IN ?", planIds).
		Find(&plans).Error; err != nil {
		return nil, 0, err
	}
	planById := make(map[int]AdminSubscriptionPlanInfo, len(plans))
	for _, plan := range plans {
		planById[plan.Id] = AdminSubscriptionPlanInfo{
			Id:                      plan.Id,
			Title:                   plan.Title,
			QuotaResetPeriod:        NormalizeResetPeriod(plan.QuotaResetPeriod),
			QuotaResetCustomSeconds: plan.QuotaResetCustomSeconds,
		}
	}

	records := make([]*AdminSubscriptionRecord, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		record := &AdminSubscriptionRecord{Subscription: subscription}
		if user, ok := userById[subscription.UserId]; ok {
			userCopy := user
			record.User = &userCopy
		}
		if plan, ok := planById[subscription.PlanId]; ok {
			planCopy := plan
			record.Plan = &planCopy
		}
		records = append(records, record)
	}
	return records, total, nil
}

// AdminInvalidateUserSubscription marks a user subscription as cancelled and ends it immediately.
func AdminInvalidateUserSubscription(userSubscriptionId int) (*common.Message, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	now := common.GetTimestamp()
	cacheGroup := ""
	downgradeGroup := ""
	var userId int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		if sub.Status == subscriptionStatusDeleted {
			return errors.New("订阅不存在")
		}
		userId = sub.UserId
		if err := tx.Model(&sub).Updates(map[string]any{
			"status":     "cancelled",
			"end_time":   now,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		target, err := downgradeUserGroupForSubscriptionTx(tx, &sub, now)
		if err != nil {
			return err
		}
		if target != "" {
			cacheGroup = target
			downgradeGroup = target
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		refreshSubscriptionUserGroupCache(userId, common.LogText("admin subscription update"))
	}
	if downgradeGroup != "" {
		return common.NewMessage("User group will be reverted to {{group}}", map[string]any{"group": downgradeGroup}), nil
	}
	return nil, nil
}

// AdminDeleteUserSubscription removes a subscription from user/admin views
// while retaining the row for late asynchronous billing adjustments.
func AdminDeleteUserSubscription(userSubscriptionId int) (*common.Message, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	now := common.GetTimestamp()
	cacheGroup := ""
	downgradeGroup := ""
	var userId int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		if sub.Status == subscriptionStatusDeleted {
			return nil
		}
		userId = sub.UserId
		target, err := downgradeUserGroupForSubscriptionTx(tx, &sub, now)
		if err != nil {
			return err
		}
		if target != "" {
			cacheGroup = target
			downgradeGroup = target
		}
		if err := tx.Model(&sub).Updates(map[string]interface{}{
			"status":          subscriptionStatusDeleted,
			"end_time":        now,
			"next_reset_time": 0,
			"updated_at":      now,
		}).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		refreshSubscriptionUserGroupCache(userId, common.LogText("admin subscription deletion"))
	}
	if downgradeGroup != "" {
		return common.NewMessage("User group will be reverted to {{group}}", map[string]any{"group": downgradeGroup}), nil
	}
	return nil, nil
}

// AdminUpdateUserSubscription updates one subscription instance without
// touching its source SubscriptionPlan. The update is intentionally applied
// under a row lock so concurrent consumption cannot overwrite an administrator
// edit.
func AdminUpdateUserSubscription(userSubscriptionId int, update UserSubscriptionUpdate) (*UserSubscription, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	now := GetDBTimestamp()
	var result *UserSubscription
	cacheGroup := ""
	userId := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).
			First(&sub).Error; err != nil {
			return err
		}
		if sub.Status == subscriptionStatusDeleted {
			return errors.New("订阅不存在")
		}
		original := sub
		var plan *SubscriptionPlan
		if strings.TrimSpace(original.QuotaResetPeriod) == "" {
			var err error
			plan, err = getSubscriptionPlanByIdTx(tx, sub.PlanId)
			if err != nil {
				return err
			}
			period, customSeconds := subscriptionResetSettings(&original, plan)
			sub.QuotaResetPeriod = period
			sub.QuotaResetCustomSeconds = customSeconds
		}

		if update.AmountTotal != nil {
			if *update.AmountTotal < 0 {
				return errors.New("amount_total 不能为负数")
			}
			if *update.AmountTotal > 0 && *update.AmountTotal < sub.AmountUsed {
				return fmt.Errorf("amount_total 不能小于已使用额度 %d", sub.AmountUsed)
			}
			sub.AmountTotal = *update.AmountTotal
		}
		if update.StartTime != nil {
			if *update.StartTime < 0 {
				return errors.New("start_time 不能为负数")
			}
			sub.StartTime = *update.StartTime
		}
		if update.EndTime != nil {
			if *update.EndTime < 0 {
				return errors.New("end_time 不能为负数")
			}
			sub.EndTime = *update.EndTime
		}
		if sub.StartTime > 0 && sub.EndTime > 0 && sub.EndTime < sub.StartTime {
			return errors.New("end_time 不能早于 start_time")
		}
		if update.Status != nil {
			status := strings.ToLower(strings.TrimSpace(*update.Status))
			switch status {
			case "active", "expired", "cancelled":
				sub.Status = status
			default:
				return errors.New("无效的订阅状态")
			}
		}
		if sub.Status == "active" {
			if sub.StartTime <= 0 {
				return errors.New("有效订阅的 start_time 必须大于0")
			}
			if sub.StartTime > now {
				return errors.New("有效订阅的 start_time 不能晚于当前时间")
			}
			if sub.EndTime <= now {
				return errors.New("有效订阅的 end_time 必须晚于当前时间")
			}
		}
		if update.AllowWalletOverflow != nil {
			sub.AllowWalletOverflow = *update.AllowWalletOverflow
		}
		if update.UpgradeGroup != nil {
			sub.UpgradeGroup = strings.TrimSpace(*update.UpgradeGroup)
		}
		if update.DowngradeGroup != nil {
			sub.DowngradeGroup = strings.TrimSpace(*update.DowngradeGroup)
		}
		if update.BillingGroup != nil {
			sub.BillingGroup = strings.TrimSpace(*update.BillingGroup)
		}
		if update.QuotaResetPeriod != nil {
			period := strings.ToLower(strings.TrimSpace(*update.QuotaResetPeriod))
			switch period {
			case SubscriptionResetNever, SubscriptionResetDaily, SubscriptionResetWeekly, SubscriptionResetMonthly, SubscriptionResetCustom:
				sub.QuotaResetPeriod = period
			default:
				return errors.New("无效的额度重置周期")
			}
		}
		if update.QuotaResetCustomSeconds != nil {
			if *update.QuotaResetCustomSeconds < 0 {
				return errors.New("quota_reset_custom_seconds 不能为负数")
			}
			sub.QuotaResetCustomSeconds = *update.QuotaResetCustomSeconds
		}
		if update.QuotaResetPeriod != nil || update.QuotaResetCustomSeconds != nil {
			if strings.TrimSpace(sub.QuotaResetPeriod) == SubscriptionResetCustom && sub.QuotaResetCustomSeconds <= 0 {
				return errors.New("自定义重置周期需大于0秒")
			}
			if strings.TrimSpace(sub.QuotaResetPeriod) != SubscriptionResetCustom {
				sub.QuotaResetCustomSeconds = 0
			}
		}
		wasActive := isUserSubscriptionActiveAt(&original, now)
		isActive := isUserSubscriptionActiveAt(&sub, now)
		resetFieldsChanged := update.StartTime != nil ||
			update.EndTime != nil ||
			update.QuotaResetPeriod != nil ||
			update.QuotaResetCustomSeconds != nil
		resetScheduleChanged := false
		if resetFieldsChanged {
			originalResetPeriod, originalResetCustomSeconds := subscriptionResetSettings(&original, plan)
			finalResetPeriod, finalResetCustomSeconds := subscriptionResetSettings(&sub, plan)
			resetScheduleChanged = sub.StartTime != original.StartTime ||
				sub.EndTime != original.EndTime ||
				finalResetPeriod != originalResetPeriod ||
				finalResetCustomSeconds != originalResetCustomSeconds
		}
		reactivated := !wasActive && isActive
		if (resetScheduleChanged || reactivated) && sub.Status == "active" {
			if strings.TrimSpace(sub.QuotaResetPeriod) == "" {
				if plan == nil {
					var err error
					plan, err = getSubscriptionPlanByIdTx(tx, sub.PlanId)
					if err != nil {
						return err
					}
				}
			}
			nextReset := calcNextSubscriptionResetTime(time.Unix(now, 0), &sub, plan, sub.EndTime)
			sub.NextResetTime = nextReset
			if nextReset > 0 {
				sub.LastResetTime = now
			} else {
				sub.LastResetTime = 0
			}
		}

		userId = sub.UserId
		originalUpgradeGroup := strings.TrimSpace(original.UpgradeGroup)
		upgradeGroup := strings.TrimSpace(sub.UpgradeGroup)
		upgradeGroupChanged := originalUpgradeGroup != upgradeGroup
		switch {
		case wasActive && !isActive:
			downgradeSnapshot := sub
			downgradeSnapshot.UpgradeGroup = originalUpgradeGroup
			downgradeSnapshot.PrevUserGroup = original.PrevUserGroup
			target, err := downgradeUserGroupForSubscriptionTx(tx, &downgradeSnapshot, now)
			if err != nil {
				return err
			}
			cacheGroup = target
		case !wasActive && isActive && upgradeGroup != "":
			currentGroup, err := getUserGroupByIdTx(tx, sub.UserId)
			if err != nil {
				return err
			}
			if currentGroup != upgradeGroup {
				sub.PrevUserGroup = currentGroup
				if err := tx.Model(&User{}).Where("id = ?", sub.UserId).
					Update("group", upgradeGroup).Error; err != nil {
					return err
				}
				cacheGroup = upgradeGroup
			}
		case wasActive && isActive && upgradeGroupChanged && upgradeGroup == "":
			downgradeSnapshot := sub
			downgradeSnapshot.UpgradeGroup = originalUpgradeGroup
			downgradeSnapshot.PrevUserGroup = original.PrevUserGroup
			target, err := downgradeUserGroupForSubscriptionTx(tx, &downgradeSnapshot, now)
			if err != nil {
				return err
			}
			cacheGroup = target
		case wasActive && isActive && upgradeGroupChanged:
			currentGroup, err := getUserGroupByIdTx(tx, sub.UserId)
			if err != nil {
				return err
			}
			if currentGroup != upgradeGroup {
				if strings.TrimSpace(original.PrevUserGroup) != "" {
					sub.PrevUserGroup = original.PrevUserGroup
				} else if currentGroup != originalUpgradeGroup {
					sub.PrevUserGroup = currentGroup
				}
				if err := tx.Model(&User{}).Where("id = ?", sub.UserId).
					Update("group", upgradeGroup).Error; err != nil {
					return err
				}
				cacheGroup = upgradeGroup
			}
		}
		if err := tx.Save(&sub).Error; err != nil {
			return err
		}
		copy := sub
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		refreshSubscriptionUserGroupCache(userId, "admin subscription update")
	}
	return result, nil
}

// AdminResetUserSubscription resets one active subscription's consumed quota
// and advances its reset timestamps using the instance snapshot settings.
func AdminResetUserSubscription(userSubscriptionId int, advanceResetTime bool) (*UserSubscription, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	now := GetDBTimestamp()
	var result *UserSubscription
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := lockForUpdate(tx).
			Where("id = ?", userSubscriptionId).
			First(&sub).Error; err != nil {
			return err
		}
		if !isUserSubscriptionActiveAt(&sub, now) {
			return errors.New("该订阅没有处于有效状态")
		}
		plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
		if err != nil {
			return err
		}
		if err := resetUserSubscriptionTx(tx, &sub, plan, now, advanceResetTime); err != nil {
			return err
		}
		copy := sub
		result = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func resetUserSubscriptionTx(tx *gorm.DB, sub *UserSubscription, plan *SubscriptionPlan, now int64, advanceResetTime bool) error {
	if tx == nil || sub == nil || plan == nil {
		return errors.New("invalid reset args")
	}
	sub.AmountUsed = 0
	if advanceResetTime {
		nextReset := calcNextSubscriptionResetTime(time.Unix(now, 0), sub, plan, sub.EndTime)
		sub.NextResetTime = nextReset
		if nextReset > 0 {
			sub.LastResetTime = now
		} else {
			sub.LastResetTime = 0
		}
	}
	return tx.Save(sub).Error
}

func buildSubscriptionResetResult(plan *SubscriptionPlan, subs []UserSubscription, advanceResetTime bool) *SubscriptionResetResult {
	userIds := make([]int, 0, len(subs))
	seenUsers := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		if _, ok := seenUsers[sub.UserId]; ok {
			continue
		}
		seenUsers[sub.UserId] = struct{}{}
		userIds = append(userIds, sub.UserId)
	}
	return &SubscriptionResetResult{
		PlanId:           plan.Id,
		MatchedCount:     len(subs),
		ResetCount:       len(subs),
		UserCount:        len(userIds),
		AdvanceResetTime: advanceResetTime,
		PlanTitle:        plan.Title,
		AffectedUserIds:  userIds,
	}
}

func adminResetUserSubscriptionsByPlanTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, now int64, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if tx == nil || plan == nil {
		return nil, errors.New("invalid reset args")
	}
	var subs []UserSubscription
	if err := applyActiveSubscriptionWindow(
		lockForUpdate(tx).Where("user_id = ? AND plan_id = ?", userId, plan.Id),
		now,
	).
		Order("end_time asc, id asc").
		Find(&subs).Error; err != nil {
		return nil, err
	}
	if len(subs) == 0 {
		return nil, common.NewMessage("This user has no active subscription to this plan")
	}
	for i := range subs {
		if err := resetUserSubscriptionTx(tx, &subs[i], plan, now, advanceResetTime); err != nil {
			return nil, err
		}
	}
	return buildSubscriptionResetResult(plan, subs, advanceResetTime), nil
}

func adminResetPlanSubscriptionsTx(tx *gorm.DB, plan *SubscriptionPlan, now int64, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if tx == nil || plan == nil {
		return nil, errors.New("invalid reset args")
	}
	var subs []UserSubscription
	if err := applyActiveSubscriptionWindow(lockForUpdate(tx).Where("plan_id = ?", plan.Id), now).
		Order("user_id asc, end_time asc, id asc").
		Find(&subs).Error; err != nil {
		return nil, err
	}
	for i := range subs {
		if err := resetUserSubscriptionTx(tx, &subs[i], plan, now, advanceResetTime); err != nil {
			return nil, err
		}
	}
	return buildSubscriptionResetResult(plan, subs, advanceResetTime), nil
}

func AdminResetUserSubscriptionsByPlan(userId int, planId int, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if userId <= 0 || planId <= 0 {
		return nil, errors.New("invalid userId or planId")
	}
	var result *SubscriptionResetResult
	now := GetDBTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := getSubscriptionPlanByIdTx(tx, planId)
		if err != nil {
			return err
		}
		result, err = adminResetUserSubscriptionsByPlanTx(tx, userId, plan, now, advanceResetTime)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func AdminResetPlanSubscriptions(planId int, advanceResetTime bool) (*SubscriptionResetResult, error) {
	if planId <= 0 {
		return nil, errors.New("invalid planId")
	}
	var result *SubscriptionResetResult
	now := GetDBTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := getSubscriptionPlanByIdTx(tx, planId)
		if err != nil {
			return err
		}
		result, err = adminResetPlanSubscriptionsTx(tx, plan, now, advanceResetTime)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type SubscriptionPreConsumeResult struct {
	UserSubscriptionId int
	PreConsumed        int64
	AmountTotal        int64
	AmountUsedBefore   int64
	AmountUsedAfter    int64
}

// ExpireDueSubscriptions marks expired subscriptions and handles group downgrade.
func ExpireDueSubscriptions(limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := DB.Where("status = ? AND end_time > 0 AND end_time <= ?", "active", now).
		Order("end_time asc, id asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return 0, err
	}
	if len(subs) == 0 {
		return 0, nil
	}
	expiredCount := 0
	userIds := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		if sub.UserId > 0 {
			userIds[sub.UserId] = struct{}{}
		}
	}
	for userId := range userIds {
		cacheGroup := ""
		err := DB.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&UserSubscription{}).
				Where("user_id = ? AND status = ? AND end_time > 0 AND end_time <= ?", userId, "active", now).
				Updates(map[string]any{
					"status":     "expired",
					"updated_at": common.GetTimestamp(),
				})
			if res.Error != nil {
				return res.Error
			}
			expiredCount += int(res.RowsAffected)

			// If there's an active upgraded subscription, keep current group.
			var activeSub UserSubscription
			activeQuery := applyActiveSubscriptionWindow(tx, now).
				Where("user_id = ? AND upgrade_group <> ''", userId).
				Order("end_time desc, id desc").
				Limit(1).
				Find(&activeSub)
			if activeQuery.Error == nil && activeQuery.RowsAffected > 0 {
				return nil
			}

			// Find the most recently expired subscription that defines a group transition
			// (an explicit downgrade target or an upgrade snapshot to revert).
			var lastExpired UserSubscription
			expiredQuery := tx.Where("user_id = ? AND status = ? AND (downgrade_group <> '' OR upgrade_group <> '')",
				userId, "expired").
				Order("end_time desc, id desc").
				Limit(1).
				Find(&lastExpired)
			if expiredQuery.Error != nil || expiredQuery.RowsAffected == 0 {
				return nil
			}
			currentGroup, err := getUserGroupByIdTx(tx, userId)
			if err != nil {
				return err
			}
			// An explicit downgrade group takes precedence; otherwise revert to the
			// group held before purchase (legacy behavior, only when the subscription
			// actually elevated the user).
			target := strings.TrimSpace(lastExpired.DowngradeGroup)
			if target == "" {
				upgradeGroup := strings.TrimSpace(lastExpired.UpgradeGroup)
				prevGroup := strings.TrimSpace(lastExpired.PrevUserGroup)
				if upgradeGroup == "" || prevGroup == "" {
					return nil
				}
				if currentGroup != upgradeGroup {
					return nil
				}
				target = prevGroup
			}
			if target == "" || target == currentGroup {
				return nil
			}
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("group", target).Error; err != nil {
				return err
			}
			cacheGroup = target
			return nil
		})
		if err != nil {
			return expiredCount, err
		}
		if cacheGroup != "" {
			refreshSubscriptionUserGroupCache(userId, common.LogText("subscription expiration"))
		}
	}
	return expiredCount, nil
}

// SubscriptionPreConsumeRecord stores idempotent pre-consume operations per request.
type SubscriptionPreConsumeRecord struct {
	Id                 int    `json:"id"`
	RequestId          string `json:"request_id" gorm:"type:varchar(64);uniqueIndex"`
	UserId             int    `json:"user_id" gorm:"index"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"index"`
	PreConsumed        int64  `json:"pre_consumed" gorm:"type:bigint;not null;default:0"`
	Status             string `json:"status" gorm:"type:varchar(32);index"` // consumed/settled/refunded
	CreatedAt          int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint;index"`
}

func (r *SubscriptionPreConsumeRecord) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	r.CreatedAt = now
	r.UpdatedAt = now
	return nil
}

func (r *SubscriptionPreConsumeRecord) BeforeUpdate(tx *gorm.DB) error {
	r.UpdatedAt = common.GetTimestamp()
	return nil
}

func maybeResetUserSubscriptionWithPlanTx(tx *gorm.DB, sub *UserSubscription, plan *SubscriptionPlan, now int64) error {
	if tx == nil || sub == nil || plan == nil {
		return errors.New("invalid reset args")
	}
	if sub.NextResetTime > 0 && sub.NextResetTime > now {
		return nil
	}
	resetPeriod, _ := subscriptionResetSettings(sub, plan)
	if resetPeriod == SubscriptionResetNever {
		return nil
	}
	baseUnix := sub.LastResetTime
	if baseUnix <= 0 {
		baseUnix = sub.StartTime
	}
	base := time.Unix(baseUnix, 0)
	next := calcNextSubscriptionResetTime(base, sub, plan, sub.EndTime)
	advanced := false
	for next > 0 && next <= now {
		advanced = true
		base = time.Unix(next, 0)
		next = calcNextSubscriptionResetTime(base, sub, plan, sub.EndTime)
	}
	if !advanced {
		if sub.NextResetTime == 0 && next > 0 {
			sub.NextResetTime = next
			sub.LastResetTime = base.Unix()
			return tx.Save(sub).Error
		}
		return nil
	}
	sub.AmountUsed = 0
	sub.LastResetTime = base.Unix()
	sub.NextResetTime = next
	return tx.Save(sub).Error
}

// PreConsumeUserSubscription pre-consumes from any active subscription total quota.
func PreConsumeUserSubscription(requestId string, userId int, modelName string, quotaType int, amount int64) (*SubscriptionPreConsumeResult, error) {
	return preConsumeUserSubscription(requestId, userId, modelName, quotaType, amount, "", false)
}

// PreConsumeUserSubscriptionForGroup pre-consumes from an active subscription
// whose billing group is either unset (legacy/global) or matches billingGroup.
func PreConsumeUserSubscriptionForGroup(requestId string, userId int, modelName string, quotaType int, amount int64, billingGroup string) (*SubscriptionPreConsumeResult, error) {
	return preConsumeUserSubscription(requestId, userId, modelName, quotaType, amount, billingGroup, true)
}

func preConsumeUserSubscription(requestId string, userId int, modelName string, quotaType int, amount int64, billingGroup string, useBillingGroupScope bool) (*SubscriptionPreConsumeResult, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	if strings.TrimSpace(requestId) == "" {
		return nil, errors.New("requestId is empty")
	}
	if amount <= 0 {
		return nil, errors.New("amount must be > 0")
	}
	now := GetDBTimestamp()

	returnValue := &SubscriptionPreConsumeResult{}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing SubscriptionPreConsumeRecord
		query := tx.Where("request_id = ?", requestId).Limit(1).Find(&existing)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected > 0 {
			if existing.Status == "refunded" {
				return errors.New("subscription pre-consume already refunded")
			}
			var sub UserSubscription
			if err := tx.Where("id = ?", existing.UserSubscriptionId).First(&sub).Error; err != nil {
				return err
			}
			returnValue.UserSubscriptionId = sub.Id
			returnValue.PreConsumed = existing.PreConsumed
			returnValue.AmountTotal = sub.AmountTotal
			returnValue.AmountUsedBefore = sub.AmountUsed
			returnValue.AmountUsedAfter = sub.AmountUsed
			return nil
		}

		var subs []UserSubscription
		subQuery := applyActiveSubscriptionWindow(
			lockForUpdate(tx).Where("user_id = ?", userId),
			now,
		)
		if useBillingGroupScope {
			subQuery = applySubscriptionBillingGroupScope(subQuery, billingGroup)
		}
		if err := subQuery.Order("end_time asc, id asc").Find(&subs).Error; err != nil {
			return errors.New("no active subscription")
		}
		if len(subs) == 0 {
			return errors.New("no active subscription")
		}
		targetGroup := strings.TrimSpace(billingGroup)
		for pass := 0; pass < 2; pass++ {
			for _, candidate := range subs {
				if useBillingGroupScope && targetGroup != "" {
					candidateGroup := strings.TrimSpace(candidate.BillingGroup)
					if pass == 0 && candidateGroup != targetGroup {
						continue
					}
					if pass == 1 && candidateGroup == targetGroup {
						continue
					}
				} else if pass > 0 {
					continue
				}
				sub := candidate
				plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
				if err != nil {
					return err
				}
				if err := maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, now); err != nil {
					return err
				}
				usedBefore := sub.AmountUsed
				if sub.AmountTotal > 0 {
					remain := sub.AmountTotal - usedBefore
					if remain < amount {
						continue
					}
				}
				record := &SubscriptionPreConsumeRecord{
					RequestId:          requestId,
					UserId:             userId,
					UserSubscriptionId: sub.Id,
					PreConsumed:        amount,
					Status:             "consumed",
				}
				if err := tx.Create(record).Error; err != nil {
					var dup SubscriptionPreConsumeRecord
					if err2 := tx.Where("request_id = ?", requestId).First(&dup).Error; err2 == nil {
						if dup.Status == "refunded" {
							return errors.New("subscription pre-consume already refunded")
						}
						returnValue.UserSubscriptionId = sub.Id
						returnValue.PreConsumed = dup.PreConsumed
						returnValue.AmountTotal = sub.AmountTotal
						returnValue.AmountUsedBefore = sub.AmountUsed
						returnValue.AmountUsedAfter = sub.AmountUsed
						return nil
					}
					return err
				}
				sub.AmountUsed += amount
				if err := tx.Save(&sub).Error; err != nil {
					return err
				}
				returnValue.UserSubscriptionId = sub.Id
				returnValue.PreConsumed = amount
				returnValue.AmountTotal = sub.AmountTotal
				returnValue.AmountUsedBefore = usedBefore
				returnValue.AmountUsedAfter = sub.AmountUsed
				return nil
			}
		}
		return fmt.Errorf("subscription quota insufficient, need=%d", amount)
	})
	if err != nil {
		return nil, err
	}
	return returnValue, nil
}

// RefundSubscriptionPreConsume is idempotent and refunds pre-consumed subscription quota by requestId.
func RefundSubscriptionPreConsume(requestId string) error {
	if strings.TrimSpace(requestId) == "" {
		return errors.New("requestId is empty")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var record SubscriptionPreConsumeRecord
		if err := lockForUpdate(tx).
			Where("request_id = ?", requestId).First(&record).Error; err != nil {
			return err
		}
		if record.Status == "refunded" {
			return nil
		}
		if record.Status == "settled" {
			return nil
		}
		if record.PreConsumed <= 0 {
			record.Status = "refunded"
			return tx.Save(&record).Error
		}
		if record.Status != "consumed" {
			return fmt.Errorf("invalid subscription pre-consume status: %s", record.Status)
		}
		if err := postConsumeUserSubscriptionDeltaTx(tx, record.UserSubscriptionId, -record.PreConsumed); err != nil {
			return err
		}
		record.Status = "refunded"
		return tx.Save(&record).Error
	})
}

// SettleSubscriptionPreConsume atomically applies the settlement delta and
// marks the request's pre-consume record as settled. A settled record is
// idempotent: retrying the same request does not apply the delta twice.
func SettleSubscriptionPreConsume(requestId string, userSubscriptionId int, delta int64) error {
	_, err := SettleSubscriptionPreConsumeWithResult(requestId, userSubscriptionId, delta)
	return err
}

// SettleSubscriptionPreConsumeWithResult returns the newly applied amount,
// including zero when the request was already settled.
func SettleSubscriptionPreConsumeWithResult(requestId string, userSubscriptionId int, delta int64) (int64, error) {
	return SettleRecordedSubscriptionQuota(requestId, userSubscriptionId, delta, nil)
}

// ResetDueSubscriptions resets subscriptions whose next_reset_time has passed.
func ResetDueSubscriptions(limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := applyActiveSubscriptionWindow(
		DB.Where("next_reset_time > 0 AND next_reset_time <= ?", now),
		now,
	).
		Order("next_reset_time asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return 0, err
	}
	if len(subs) == 0 {
		return 0, nil
	}
	resetCount := 0
	for _, sub := range subs {
		subCopy := sub
		plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId)
		if err != nil || plan == nil {
			continue
		}
		err = DB.Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := applyActiveSubscriptionWindow(
				lockForUpdate(tx).Where("id = ? AND next_reset_time > 0 AND next_reset_time <= ?", subCopy.Id, now),
				now,
			).
				First(&locked).Error; err != nil {
				return nil
			}
			if err := maybeResetUserSubscriptionWithPlanTx(tx, &locked, plan, now); err != nil {
				return err
			}
			resetCount++
			return nil
		})
		if err != nil {
			return resetCount, err
		}
	}
	return resetCount, nil
}

// CleanupSubscriptionPreConsumeRecords removes old idempotency records to keep table small.
func CleanupSubscriptionPreConsumeRecords(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 7 * 24 * 3600
	}
	cutoff := GetDBTimestamp() - olderThanSeconds
	// Keep consumed records until they are explicitly settled or refunded;
	// deleting a pending record would make a later refund impossible.
	res := DB.Where(
		"updated_at < ? AND status IN ?",
		cutoff,
		[]string{"settled", "refunded"},
	).Delete(&SubscriptionPreConsumeRecord{})
	return res.RowsAffected, res.Error
}

type SubscriptionPlanInfo struct {
	PlanId    int
	PlanTitle string
}

func GetSubscriptionPlanInfoByUserSubscriptionId(userSubscriptionId int) (*SubscriptionPlanInfo, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	cacheKey := fmt.Sprintf("sub:%d", userSubscriptionId)
	if cached, found, err := getSubscriptionPlanInfoCache().Get(cacheKey); err == nil && found {
		return &cached, nil
	}
	var sub UserSubscription
	if err := DB.Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
		return nil, err
	}
	plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId)
	if err != nil {
		return nil, err
	}
	info := &SubscriptionPlanInfo{
		PlanId:    sub.PlanId,
		PlanTitle: plan.Title,
	}
	_ = getSubscriptionPlanInfoCache().SetWithTTL(cacheKey, *info, subscriptionPlanInfoCacheTTL())
	return info, nil
}

// Update subscription used amount by delta (positive consume more, negative refund).
func PostConsumeUserSubscriptionDelta(userSubscriptionId int, delta int64) error {
	return PostConsumeSubscriptionQuota(userSubscriptionId, delta, nil)
}

// PostConsumeSubscriptionQuota keeps the strict allowance check used for
// reservations and realtime usage, including when a token is charged.
func PostConsumeSubscriptionQuota(userSubscriptionId int, delta int64, token *SettlementToken) error {
	if userSubscriptionId <= 0 {
		return errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return nil
	}
	return settleQuota(delta, token, 0, func(tx *gorm.DB) error {
		return postConsumeUserSubscriptionDeltaTx(tx, userSubscriptionId, delta)
	})
}

func postConsumeUserSubscriptionDeltaTx(tx *gorm.DB, userSubscriptionId int, delta int64) error {
	if tx == nil {
		return errors.New("invalid database transaction")
	}
	if userSubscriptionId <= 0 {
		return errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return nil
	}
	var sub UserSubscription
	if err := lockForUpdate(tx).
		Where("id = ?", userSubscriptionId).
		First(&sub).Error; err != nil {
		return err
	}
	newUsed := max(sub.AmountUsed+delta, 0)
	if sub.AmountTotal > 0 && newUsed > sub.AmountTotal {
		return fmt.Errorf("subscription used exceeds total, used=%d total=%d", newUsed, sub.AmountTotal)
	}
	sub.AmountUsed = newUsed
	return tx.Save(&sub).Error
}

// SettleUserSubscriptionDelta applies a post-request settlement delta and
// returns the amount actually applied to AmountUsed. Unlike
// PostConsumeUserSubscriptionDelta, which refuses overruns during reservation,
// a positive delta that exceeds the remaining allowance fills the subscription
// to AmountTotal and logs the uncovered part so subsequent requests do not keep
// passing small pre-consumes on an unexhausted plan.
func SettleUserSubscriptionDelta(userSubscriptionId int, delta int64) (applied int64, err error) {
	return SettleSubscriptionQuota(userSubscriptionId, delta, nil)
}

// SettleSubscriptionQuota caps the plan charge but accounts for the full
// request on the token, in the same transaction.
func SettleSubscriptionQuota(userSubscriptionId int, delta int64, token *SettlementToken) (applied int64, err error) {
	if userSubscriptionId <= 0 {
		return 0, errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return 0, nil
	}
	return settleSubscriptionDelta("", userSubscriptionId, delta, token)
}

// SettleRecordedSubscriptionQuota commits the request marker and both quota changes together.
func SettleRecordedSubscriptionQuota(requestId string, userSubscriptionId int, delta int64, token *SettlementToken) (int64, error) {
	if strings.TrimSpace(requestId) == "" {
		return 0, errors.New("requestId is empty")
	}
	if delta == 0 {
		token = nil
	}
	return settleSubscriptionDelta(requestId, userSubscriptionId, delta, token)
}

func settleSubscriptionDelta(requestId string, userSubscriptionId int, delta int64, token *SettlementToken) (applied int64, err error) {
	var uncovered int64
	alreadySettled := errors.New("subscription already settled")
	err = settleQuota(delta, token, 0, func(tx *gorm.DB) error {
		applied, uncovered = 0, 0
		var record SubscriptionPreConsumeRecord
		if requestId != "" {
			if err := lockForUpdate(tx).
				Where("request_id = ?", requestId).First(&record).Error; err != nil {
				return err
			}
			if userSubscriptionId > 0 && record.UserSubscriptionId != userSubscriptionId {
				return errors.New("subscription pre-consume record does not match subscription")
			}
			if record.Status == "settled" {
				return alreadySettled
			}
			if record.Status == "refunded" {
				return errors.New("subscription pre-consume already refunded")
			}
			if record.Status != "consumed" {
				return fmt.Errorf("invalid subscription pre-consume status: %s", record.Status)
			}
			userSubscriptionId = record.UserSubscriptionId
		}
		if delta != 0 {
			var sub UserSubscription
			if err := lockForUpdate(tx).
				Where("id = ?", userSubscriptionId).
				First(&sub).Error; err != nil {
				return err
			}
			charge := delta
			if charge > 0 {
				limit := int64(math.MaxInt64)
				if sub.AmountTotal > 0 {
					limit = sub.AmountTotal
				}
				charge = min(charge, max(limit-max(sub.AmountUsed, 0), 0))
			}
			newUsed := max(sub.AmountUsed+charge, 0)
			applied = newUsed - sub.AmountUsed
			sub.AmountUsed = newUsed
			if err := tx.Save(&sub).Error; err != nil {
				return err
			}
			if delta > 0 && applied < delta {
				uncovered = delta - applied
			}
		}
		if requestId == "" {
			return nil
		}
		record.Status = "settled"
		return tx.Save(&record).Error
	})
	if errors.Is(err, alreadySettled) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if uncovered > 0 {
		common.SysLog(common.LogText("subscription %d exhausted at settlement, %d quota of the final delta uncovered", userSubscriptionId, uncovered))
	}
	return applied, nil
}
