package model

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type TopUp struct {
	Id     int   `json:"id"`
	UserId int   `json:"user_id" gorm:"index"`
	Amount int64 `json:"amount"`
	// Exact wallet credit agreed at checkout. NULL keeps pre-upgrade orders
	// on their original provider-specific conversion.
	CreditQuota *int `json:"-" gorm:"type:bigint"`
	// Only needed for purchases that the legacy integer Amount cannot represent.
	// This is for display. Settlement always uses CreditQuota for these rows.
	FractionalUnits *float64 `json:"-"`
	Money           float64  `json:"money"`
	// Stripe's Money holds credited units for older fulfillment nodes. Keep
	// the local-currency checkout price separate so they cannot credit it.
	CheckoutMoney   *float64 `json:"-"`
	TradeNo         string   `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string   `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string   `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	CreateTime      int64    `json:"create_time"`
	CompleteTime    int64    `json:"complete_time"`
	Status          string   `json:"status"`
}

type TopUpUserInfo struct {
	Id          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
}

type TopUpSubscriptionPlanInfo struct {
	Id    int    `json:"id"`
	Title string `json:"title"`
}

type TopUpRecord struct {
	TopUp
	User             *TopUpUserInfo             `json:"user,omitempty"`
	SubscriptionPlan *TopUpSubscriptionPlanInfo `json:"subscription_plan,omitempty"`
}

type TopUpQueryOptions struct {
	Keyword         string
	Status          string
	PaymentMethod   string
	PaymentProvider string
	StartTime       int64
	EndTime         int64
}

type TopUpOverviewDaily struct {
	Date   string  `json:"date"`
	Income float64 `json:"income"`
	Orders int     `json:"orders"`
}

type TopUpOverviewPaymentMethod struct {
	PaymentMethod   string  `json:"payment_method"`
	PaymentProvider string  `json:"payment_provider"`
	Income          float64 `json:"income"`
	Orders          int     `json:"orders"`
}

type TopUpOverviewTopUser struct {
	User   TopUpUserInfo `json:"user"`
	Income float64       `json:"income"`
	Orders int           `json:"orders"`
}

type TopUpOverview struct {
	TodayIncome    float64                      `json:"today_income"`
	RangeIncome    float64                      `json:"range_income"`
	TodayOrders    int                          `json:"today_orders"`
	RangeOrders    int                          `json:"range_orders"`
	AverageAmount  float64                      `json:"average_amount"`
	Daily          []TopUpOverviewDaily         `json:"daily"`
	PaymentMethods []TopUpOverviewPaymentMethod `json:"payment_methods"`
	TopUsers       []TopUpOverviewTopUser       `json:"top_users"`
}

const (
	PaymentMethodStripe       = "stripe"
	PaymentMethodCreem        = "creem"
	PaymentMethodWaffo        = "waffo"
	PaymentMethodWaffoPancake = "waffo_pancake"
	PaymentMethodBalance      = "balance"
)

const (
	PaymentProviderEpay         = "epay"
	PaymentProviderStripe       = "stripe"
	PaymentProviderCreem        = "creem"
	PaymentProviderWaffo        = "waffo"
	PaymentProviderWaffoPancake = "waffo_pancake"
	PaymentProviderBalance      = "balance"
)

var (
	ErrPaymentMethodMismatch = errors.New("payment method mismatch")
	ErrTopUpNotFound         = errors.New("topup not found")
	ErrTopUpStatusInvalid    = errors.New("topup status invalid")
	ErrTopUpDeleteNotAllowed = errors.New("only successful, failed, or expired topup orders can be deleted")
	// The quota errors reach the web console, so they carry message keys.
	ErrInvalidTopUpQuota        error = common.NewMessage("Invalid top-up quota")
	ErrTopUpQuotaLimitExceeded  error = common.NewMessage("Top-up quota limit exceeded")
	ErrWalletQuotaLimitExceeded error = common.NewMessage("Wallet quota limit exceeded")
)

type inviterPercentageReward struct {
	inviterId int
	quota     int
}

func topUpQuotaFromDecimal(value decimal.Decimal) (int, error) {
	return common.QuotaFromDecimalStrict(value)
}

// grantInviterPercentageRewardTx grants an extra reward based on a purchase's
// quota-equivalent value. It must run in the purchase transaction.
func grantInviterPercentageRewardTx(tx *gorm.DB, inviteeId int, rewardBaseQuota int) (*inviterPercentageReward, error) {
	rewardSetting := operation_setting.GetInviterRewardSetting()
	if rewardBaseQuota <= 0 ||
		!operation_setting.IsPaymentComplianceConfirmed() ||
		rewardSetting.Mode != operation_setting.InviterRewardModePercentage {
		return nil, nil
	}

	percentage := rewardSetting.Percentage
	if percentage <= 0 {
		return nil, nil
	}

	var invitee User
	if err := tx.Select("id", "inviter_id").Where("id = ?", inviteeId).First(&invitee).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if invitee.InviterId == 0 || invitee.InviterId == invitee.Id {
		return nil, nil
	}

	rewardQuota, _ := common.QuotaFromDecimalChecked(
		decimal.NewFromInt(int64(rewardBaseQuota)).
			Mul(decimal.NewFromFloat(percentage)).
			Div(decimal.NewFromInt(100)),
	)
	if rewardQuota <= 0 {
		return nil, nil
	}

	var inviter User
	if err := lockForUpdate(tx).
		Select("id", "aff_quota", "aff_history").
		Where("id = ?", invitee.InviterId).
		First(&inviter).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	nextAffQuota, _ := common.QuotaFromDecimalChecked(
		decimal.NewFromInt(int64(inviter.AffQuota)).Add(decimal.NewFromInt(int64(rewardQuota))),
	)
	grantedQuota := nextAffQuota - inviter.AffQuota
	if grantedQuota <= 0 {
		return nil, nil
	}
	nextAffHistory, _ := common.QuotaFromDecimalChecked(
		decimal.NewFromInt(int64(inviter.AffHistoryQuota)).Add(decimal.NewFromInt(int64(grantedQuota))),
	)

	result := tx.Model(&User{}).Where("id = ?", inviter.Id).Updates(map[string]interface{}{
		"aff_quota":   nextAffQuota,
		"aff_history": nextAffHistory,
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}

	return &inviterPercentageReward{inviterId: inviter.Id, quota: grantedQuota}, nil
}

func recordInviterPercentageReward(reward *inviterPercentageReward, messageKey string) {
	if reward == nil {
		return
	}
	RecordLog(reward.inviterId, LogTypeSystem, common.NewMessage(messageKey, map[string]any{"quota": logger.FormatQuota(reward.quota)}))
}

func recordInviterTopUpReward(reward *inviterPercentageReward) {
	recordInviterPercentageReward(reward, "Invited user top-up reward {{quota}}")
}

// creditedQuota returns the wallet quota a completed order adds. Without a snapshot, Creem orders
// store the product quota in Amount, Stripe orders store the charged amount
// after the group ratio in Money, and the other providers store purchased
// units in Amount.
//
// Orders created before PaymentProvider existed need care. Stripe and Creem
// both used "ref_" trade numbers, and early Creem orders left PaymentMethod
// empty, so a "ref_" order without a native PaymentMethod is ambiguous and
// fails closed. Legacy epay orders ("USR" trade numbers) could carry any
// PaymentMethod, including "stripe" or "creem", so PaymentMethod only selects
// a native provider for "ref_" orders.
func (topUp *TopUp) creditedQuota() (int, error) {
	if topUp.CreditQuota != nil {
		if *topUp.CreditQuota <= 0 || *topUp.CreditQuota > common.MaxWalletQuota {
			return 0, ErrInvalidTopUpQuota
		}
		return *topUp.CreditQuota, nil
	}
	provider := topUp.PaymentProvider
	if provider == "" && strings.HasPrefix(topUp.TradeNo, "ref_") {
		if topUp.PaymentMethod != PaymentMethodCreem && topUp.PaymentMethod != PaymentMethodStripe {
			return 0, ErrInvalidTopUpQuota
		}
		provider = topUp.PaymentMethod
	}

	quotaPerUnit := common.QuotaPerUnit
	quotaPerUnitValid := quotaPerUnit > 0 && !math.IsInf(quotaPerUnit, 0)
	var amount decimal.Decimal
	switch provider {
	case PaymentProviderCreem:
		if topUp.Amount <= 0 {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromInt(topUp.Amount)
	case PaymentProviderStripe:
		if !quotaPerUnitValid || !(topUp.Money > 0) || math.IsInf(topUp.Money, 0) {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromFloat(quotaPerUnit))
	default:
		if !quotaPerUnitValid || topUp.Amount <= 0 {
			return 0, ErrInvalidTopUpQuota
		}
		amount = decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(quotaPerUnit))
	}

	quota, err := common.WalletQuotaFromDecimalStrict(amount)
	if err != nil || quota <= 0 {
		return 0, ErrInvalidTopUpQuota
	}
	return quota, nil
}

// PaymentAmount returns the price at checkout, before any Stripe promotion codes.
func (topUp *TopUp) PaymentAmount() float64 {
	if topUp.CheckoutMoney != nil {
		return *topUp.CheckoutMoney
	}
	return topUp.Money
}

func (topUp *TopUp) Insert() error {
	var err error
	err = DB.Create(topUp).Error
	return err
}

func topUpQuotaMaxCurrent(creditedQuota int) (int, error) {
	if creditedQuota <= 0 || creditedQuota > common.MaxWalletQuota {
		return 0, ErrInvalidTopUpQuota
	}
	return common.MaxWalletQuota - creditedQuota, nil
}

// ValidateTopUpQuotaCapacity performs the user-facing pre-payment check. The
// settlement path repeats the same invariant with an atomic conditional
// update, because the wallet balance can change after checkout creation.
func ValidateTopUpQuotaCapacity(userId int, creditedQuota int) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	var user User
	if err := DB.Select("quota").Where("id = ?", userId).First(&user).Error; err != nil {
		return err
	}
	if user.Quota > maxCurrentQuota {
		return ErrTopUpQuotaLimitExceeded
	}
	return nil
}

// creditTopUpQuota atomically enforces the wallet ceiling while adding quota.
// Keeping the predicate and increment in one UPDATE prevents two
// concurrent callbacks from both passing a separate read/check.
func creditTopUpQuota(tx *gorm.DB, userId int, creditedQuota int, updates map[string]any) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	updateFields := make(map[string]any, len(updates)+1)
	maps.Copy(updateFields, updates)
	updateFields["quota"] = gorm.Expr("quota + ?", creditedQuota)

	result := tx.Model(&User{}).
		Where("id = ? AND quota <= ?", userId, maxCurrentQuota).
		Updates(updateFields)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}

	var count int64
	if err := tx.Model(&User{}).Where("id = ?", userId).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrTopUpQuotaLimitExceeded
}

func (topUp *TopUp) Update() error {
	var err error
	err = DB.Save(topUp).Error
	return err
}

func GetTopUpById(id int) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("id = ?", id).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

// DeleteTopUpByID permanently removes a completed or terminal top-up order.
// It only deletes the order record and never reverses credited user quota,
// inviter rewards, invoices, subscriptions, or logs.
func DeleteTopUpByID(id int) error {
	if id <= 0 {
		return errors.New("invalid topup id")
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		var topUp TopUp
		if err := lockForUpdate(tx).Where("id = ?", id).First(&topUp).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTopUpNotFound
			}
			return err
		}
		if topUp.Status != common.TopUpStatusSuccess &&
			topUp.Status != common.TopUpStatusFailed &&
			topUp.Status != common.TopUpStatusExpired {
			return ErrTopUpDeleteNotAllowed
		}
		return tx.Delete(&topUp).Error
	})
}

func GetTopUpByTradeNo(tradeNo string) *TopUp {
	order, _ := FindTopUpByTradeNo(tradeNo)
	return order
}

// FindTopUpByTradeNo returns (nil, nil) for a missing order and
// preserves database errors so webhook callers can request redelivery.
func FindTopUpByTradeNo(tradeNo string) (*TopUp, error) {
	if tradeNo == "" {
		return nil, nil
	}
	var order TopUp
	err := DB.Where("trade_no = ?", tradeNo).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &order, nil
}

func UpdatePendingTopUpStatus(tradeNo string, expectedPaymentProvider string, targetStatus string) error {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if expectedPaymentProvider != "" && topUp.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}

		topUp.Status = targetStatus
		return tx.Save(topUp).Error
	})
}

// completeEpayTopUp 原子完成易支付订单。订单状态、用户额度和邀请返利
// 在同一事务中结算，确保并发或重复回调最多充值一次。
func completeEpayTopUp(tradeNo string, actualPaymentMethod string) (topUp *TopUp, quotaToAdd int, completed bool, err error) {
	if tradeNo == "" {
		return nil, 0, false, errors.New("payment order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var reward *inviterPercentageReward
	topUp = &TopUp{}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if topUp.PaymentProvider != PaymentProviderEpay {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}
		if actualPaymentMethod != "" && topUp.PaymentMethod != actualPaymentMethod {
			topUp.PaymentMethod = actualPaymentMethod
		}
		var quotaErr error
		quotaToAdd, quotaErr = topUp.creditedQuota()
		if quotaErr != nil {
			return quotaErr
		}
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}
		if err := creditTopUpQuota(tx, topUp.UserId, quotaToAdd, nil); err != nil {
			return err
		}
		reward, err = grantInviterPercentageRewardTx(tx, topUp.UserId, quotaToAdd)
		if err != nil {
			return err
		}
		completed = true
		return nil
	})
	if err != nil {
		return nil, 0, false, err
	}
	if completed {
		syncCreditUserQuotaCache(topUp.UserId, quotaToAdd, "epay topup")
		recordInviterTopUpReward(reward)
	}
	return topUp, quotaToAdd, completed, nil
}

// RechargeEpay completes an Epay order and records the externally visible
// settlement result. alreadyDone reports an idempotent replay.
func RechargeEpay(tradeNo string, actualPaymentMethod string, callerIp string) (alreadyDone bool, err error) {
	topUp, quotaToAdd, completed, err := completeEpayTopUp(tradeNo, actualPaymentMethod)
	if err != nil {
		if !errors.Is(err, ErrTopUpNotFound) && !errors.Is(err, ErrPaymentMethodMismatch) && !errors.Is(err, ErrTopUpStatusInvalid) {
			common.SysError(common.LogText("epay topup failed: %s", err.Error()))
		}
		return false, err
	}
	if !completed {
		return true, nil
	}
	common.SysLog(common.LogText("Epay top-up succeeded trade_no=%s user_id=%d quota_to_add=%d money=%.2f", topUp.TradeNo, topUp.UserId, quotaToAdd, topUp.Money))
	RecordTopupLog(topUp.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentProviderEpay)
	return false, nil
}

func Recharge(referenceId string, customerId string, callerIp string) (err error) {
	if referenceId == "" {
		return errors.New("payment order number not provided")
	}

	var quota int
	var completed bool
	var reward *inviterPercentageReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTopUpNotFound
			}
			return err
		}

		if topUp.PaymentProvider != PaymentProviderStripe {
			return ErrPaymentMethodMismatch
		}

		// Stripe can retry a successful checkout if its acknowledgement was lost.
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}
		quota, err = topUp.creditedQuota()
		if err != nil {
			return err
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		if err := creditTopUpQuota(tx, topUp.UserId, quota, map[string]any{
			"stripe_customer": customerId,
		}); err != nil {
			return err
		}
		reward, err = grantInviterPercentageRewardTx(tx, topUp.UserId, quota)
		if err != nil {
			return err
		}
		completed = true
		return nil
	})

	if err != nil {
		return err
	}
	if !completed {
		return nil
	}

	syncCreditUserQuotaCache(topUp.UserId, quota, common.LogText("stripe topup"))
	recordInviterTopUpReward(reward)
	paid := float64(topUp.Amount)
	if topUp.CheckoutMoney != nil {
		paid = *topUp.CheckoutMoney
	}
	RecordTopupLog(topUp.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{
		"quota": logger.FormatQuota(quota), "amount": paid,
	}), callerIp, topUp.PaymentMethod, PaymentMethodStripe)

	return nil
}

func CompleteEpayTopUp(tradeNo string, paymentMethod string) (topUp *TopUp, quotaToAdd int, completed bool, err error) {
	return completeEpayTopUp(tradeNo, paymentMethod)
}

// topUpQueryWindowSeconds 限制充值记录查询的时间窗口（秒）。
const topUpQueryWindowSeconds int64 = 30 * 24 * 60 * 60

// topUpQueryCutoff 返回允许查询的最早 create_time（秒级 Unix 时间戳）。
func topUpQueryCutoff() int64 {
	return common.GetTimestamp() - topUpQueryWindowSeconds
}

func GetUserTopUps(userId int, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	cutoff := topUpQueryCutoff()

	// Get total count within transaction
	err = tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, cutoff).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated topups within same transaction
	err = tx.Where("user_id = ? AND create_time >= ?", userId, cutoff).Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// GetAllTopUps 获取全平台的充值记录（管理员使用，不限制时间窗口）
func GetAllTopUps(pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	if err = tx.Model(&TopUp{}).Count(&total).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

func applyTopUpQueryOptions(query *gorm.DB, options TopUpQueryOptions) (*gorm.DB, error) {
	if options.Status != "" {
		query = query.Where("status = ?", options.Status)
	}
	if options.PaymentMethod != "" {
		query = query.Where("payment_method = ?", options.PaymentMethod)
	}
	if options.PaymentProvider != "" {
		query = query.Where("payment_provider = ?", options.PaymentProvider)
	}
	if options.StartTime > 0 {
		query = query.Where("create_time >= ?", options.StartTime)
	}
	if options.EndTime > 0 {
		query = query.Where("create_time <= ?", options.EndTime)
	}
	if strings.TrimSpace(options.Keyword) == "" {
		return query, nil
	}

	keyword := strings.TrimSpace(options.Keyword)
	pattern, err := sanitizeLikePattern(keyword)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(pattern, "%") && len([]rune(keyword)) >= 2 {
		pattern = "%" + pattern + "%"
	}

	conditions := []string{"trade_no LIKE ? ESCAPE '!'"}
	args := []interface{}{pattern}

	if id, err := strconv.Atoi(keyword); err == nil {
		conditions = append(conditions, "id = ?", "user_id = ?")
		args = append(args, id, id)
	}

	userQuery := DB.Unscoped().Model(&User{})
	userQuery = userQuery.Where(
		"username LIKE ? ESCAPE '!' OR email LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'",
		pattern,
		pattern,
		pattern,
	)
	var userIds []int
	if err := userQuery.Limit(searchTopUpCountHardLimit).Pluck("id", &userIds).Error; err != nil {
		common.SysError("failed to search topup users: " + err.Error())
		return nil, errors.New("搜索充值记录失败")
	}
	if len(userIds) > 0 {
		conditions = append(conditions, "user_id IN ?")
		args = append(args, userIds)
	}

	return query.Where("("+strings.Join(conditions, " OR ")+")", args...), nil
}

func attachTopUpUsers(records []*TopUpRecord) error {
	userIdsMap := make(map[int]struct{})
	for _, record := range records {
		if record.UserId > 0 {
			userIdsMap[record.UserId] = struct{}{}
		}
	}
	if len(userIdsMap) == 0 {
		return nil
	}

	userIds := make([]int, 0, len(userIdsMap))
	for id := range userIdsMap {
		userIds = append(userIds, id)
	}

	var users []User
	if err := DB.Unscoped().
		Select("id", "username", "display_name", "email").
		Where("id IN ?", userIds).
		Find(&users).Error; err != nil {
		return err
	}

	userMap := make(map[int]TopUpUserInfo, len(users))
	for _, user := range users {
		userMap[user.Id] = TopUpUserInfo{
			Id:          user.Id,
			Username:    user.Username,
			DisplayName: user.DisplayName,
			Email:       user.Email,
		}
	}

	for _, record := range records {
		if user, ok := userMap[record.UserId]; ok {
			userCopy := user
			record.User = &userCopy
		}
	}
	return nil
}

func attachTopUpSubscriptionPlans(records []*TopUpRecord) error {
	tradeNos := make([]string, 0, len(records))
	for _, record := range records {
		if record.TradeNo != "" {
			tradeNos = append(tradeNos, record.TradeNo)
		}
	}
	if len(tradeNos) == 0 {
		return nil
	}

	var orders []SubscriptionOrder
	if err := DB.Select("trade_no", "plan_id").Where("trade_no IN ?", tradeNos).Find(&orders).Error; err != nil {
		return err
	}
	if len(orders) == 0 {
		return nil
	}

	planIdsMap := make(map[int]struct{}, len(orders))
	planIdByTradeNo := make(map[string]int, len(orders))
	for _, order := range orders {
		planIdsMap[order.PlanId] = struct{}{}
		planIdByTradeNo[order.TradeNo] = order.PlanId
	}

	planIds := make([]int, 0, len(planIdsMap))
	for planId := range planIdsMap {
		planIds = append(planIds, planId)
	}
	var plans []SubscriptionPlan
	if err := DB.Select("id", "title").Where("id IN ?", planIds).Find(&plans).Error; err != nil {
		return err
	}
	planTitleById := make(map[int]string, len(plans))
	for _, plan := range plans {
		planTitleById[plan.Id] = plan.Title
	}

	for _, record := range records {
		planId, ok := planIdByTradeNo[record.TradeNo]
		if !ok {
			continue
		}
		record.SubscriptionPlan = &TopUpSubscriptionPlanInfo{
			Id:    planId,
			Title: planTitleById[planId],
		}
	}
	return nil
}

func GetAllTopUpRecords(pageInfo *common.PageInfo, options TopUpQueryOptions) (records []*TopUpRecord, total int64, err error) {
	query := DB.Model(&TopUp{})
	query, err = applyTopUpQueryOptions(query, options)
	if err != nil {
		return nil, 0, err
	}

	if err = query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var topups []TopUp
	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		return nil, 0, err
	}

	records = make([]*TopUpRecord, 0, len(topups))
	for _, topup := range topups {
		topupCopy := topup
		records = append(records, &TopUpRecord{TopUp: topupCopy})
	}
	if err = attachTopUpUsers(records); err != nil {
		return nil, 0, err
	}
	if err = attachTopUpSubscriptionPlans(records); err != nil {
		return nil, 0, err
	}
	return records, total, nil
}

// searchTopUpCountHardLimit 搜索充值记录时 COUNT 的安全上限，
// 防止对超大表执行无界 COUNT 触发 DoS。
const searchTopUpCountHardLimit = 10000

// SearchUserTopUps 按订单号搜索某用户的充值记录
func SearchUserTopUps(userId int, keyword string, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, topUpQueryCutoff())
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			tx.Rollback()
			return nil, 0, perr
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", pattern)
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to count search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// SearchAllTopUps 按订单号搜索全平台充值记录（管理员使用，不限制时间窗口）
func SearchAllTopUps(keyword string, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&TopUp{})
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			tx.Rollback()
			return nil, 0, perr
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", pattern)
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to count search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

func topUpEffectiveTime(topUp TopUp) int64 {
	if topUp.CompleteTime > 0 {
		return topUp.CompleteTime
	}
	return topUp.CreateTime
}

func GetTopUpOverview(days int, now time.Time) (*TopUpOverview, error) {
	if days != 7 && days != 30 && days != 90 {
		days = 30
	}
	if now.IsZero() {
		now = time.Now()
	}

	location := now.Location()
	todayStart := time.Date(now.In(location).Year(), now.In(location).Month(), now.In(location).Day(), 0, 0, 0, 0, location)
	rangeStart := todayStart.AddDate(0, 0, -(days - 1))
	rangeEnd := todayStart.AddDate(0, 0, 1).Add(-time.Second)

	var topups []TopUp
	if err := DB.Where("status = ?", common.TopUpStatusSuccess).
		Where("(complete_time >= ? AND complete_time <= ?) OR (complete_time = 0 AND create_time >= ? AND create_time <= ?)",
			rangeStart.Unix(),
			rangeEnd.Unix(),
			rangeStart.Unix(),
			rangeEnd.Unix(),
		).
		Find(&topups).Error; err != nil {
		return nil, err
	}

	dailyMap := make(map[string]*TopUpOverviewDaily, days)
	for i := 0; i < days; i++ {
		date := rangeStart.AddDate(0, 0, i).Format("2006-01-02")
		dailyMap[date] = &TopUpOverviewDaily{Date: date}
	}

	type paymentAggregate struct {
		paymentMethod   string
		paymentProvider string
		income          float64
		orders          int
	}
	type userAggregate struct {
		income float64
		orders int
	}

	paymentMap := make(map[string]*paymentAggregate)
	userMap := make(map[int]*userAggregate)
	todayEnd := todayStart.AddDate(0, 0, 1).Add(-time.Second).Unix()
	todayStartUnix := todayStart.Unix()

	overview := &TopUpOverview{}
	for _, topUp := range topups {
		effectiveTime := topUpEffectiveTime(topUp)
		if effectiveTime < rangeStart.Unix() || effectiveTime > rangeEnd.Unix() {
			continue
		}

		overview.RangeIncome += topUp.Money
		overview.RangeOrders++
		if effectiveTime >= todayStartUnix && effectiveTime <= todayEnd {
			overview.TodayIncome += topUp.Money
			overview.TodayOrders++
		}

		date := time.Unix(effectiveTime, 0).In(location).Format("2006-01-02")
		if daily, ok := dailyMap[date]; ok {
			daily.Income += topUp.Money
			daily.Orders++
		}

		paymentKey := topUp.PaymentProvider + "\x00" + topUp.PaymentMethod
		aggregate, ok := paymentMap[paymentKey]
		if !ok {
			aggregate = &paymentAggregate{
				paymentMethod:   topUp.PaymentMethod,
				paymentProvider: topUp.PaymentProvider,
			}
			paymentMap[paymentKey] = aggregate
		}
		aggregate.income += topUp.Money
		aggregate.orders++

		if topUp.UserId > 0 {
			userAgg, ok := userMap[topUp.UserId]
			if !ok {
				userAgg = &userAggregate{}
				userMap[topUp.UserId] = userAgg
			}
			userAgg.income += topUp.Money
			userAgg.orders++
		}
	}

	if overview.RangeOrders > 0 {
		overview.AverageAmount = overview.RangeIncome / float64(overview.RangeOrders)
	}

	overview.Daily = make([]TopUpOverviewDaily, 0, days)
	for i := 0; i < days; i++ {
		date := rangeStart.AddDate(0, 0, i).Format("2006-01-02")
		overview.Daily = append(overview.Daily, *dailyMap[date])
	}

	overview.PaymentMethods = make([]TopUpOverviewPaymentMethod, 0, len(paymentMap))
	for _, aggregate := range paymentMap {
		overview.PaymentMethods = append(overview.PaymentMethods, TopUpOverviewPaymentMethod{
			PaymentMethod:   aggregate.paymentMethod,
			PaymentProvider: aggregate.paymentProvider,
			Income:          aggregate.income,
			Orders:          aggregate.orders,
		})
	}
	sort.SliceStable(overview.PaymentMethods, func(i, j int) bool {
		if overview.PaymentMethods[i].Income == overview.PaymentMethods[j].Income {
			return overview.PaymentMethods[i].Orders > overview.PaymentMethods[j].Orders
		}
		return overview.PaymentMethods[i].Income > overview.PaymentMethods[j].Income
	})

	userIds := make([]int, 0, len(userMap))
	for id := range userMap {
		userIds = append(userIds, id)
	}
	users := make(map[int]TopUpUserInfo, len(userIds))
	if len(userIds) > 0 {
		var rows []User
		if err := DB.Unscoped().
			Select("id", "username", "display_name", "email").
			Where("id IN ?", userIds).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, user := range rows {
			users[user.Id] = TopUpUserInfo{
				Id:          user.Id,
				Username:    user.Username,
				DisplayName: user.DisplayName,
				Email:       user.Email,
			}
		}
	}

	overview.TopUsers = make([]TopUpOverviewTopUser, 0, len(userMap))
	for userId, aggregate := range userMap {
		user := users[userId]
		if user.Id == 0 {
			user.Id = userId
		}
		overview.TopUsers = append(overview.TopUsers, TopUpOverviewTopUser{
			User:   user,
			Income: aggregate.income,
			Orders: aggregate.orders,
		})
	}
	sort.SliceStable(overview.TopUsers, func(i, j int) bool {
		if overview.TopUsers[i].Income == overview.TopUsers[j].Income {
			return overview.TopUsers[i].Orders > overview.TopUsers[j].Orders
		}
		return overview.TopUsers[i].Income > overview.TopUsers[j].Income
	})
	if len(overview.TopUsers) > 10 {
		overview.TopUsers = overview.TopUsers[:10]
	}

	return overview, nil
}

// ManualCompleteTopUp 管理员手动完成订单并给用户充值
func ManualCompleteTopUp(tradeNo string, callerIp string) error {
	if tradeNo == "" {
		return common.NewMessage("Order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var userId int
	var quotaToAdd int
	var payMoney float64
	var paymentMethod string
	var completed bool
	var reward *inviterPercentageReward

	err := DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		// 行级锁，避免并发补单
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return common.NewMessage("Top-up order does not exist")
		}

		// 幂等处理：已成功直接返回
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending {
			return common.NewMessage("Order is not pending payment and cannot be completed")
		}

		// 与各支付渠道回调共用同一额度换算，避免补单与回调入账不一致
		var quotaErr error
		quotaToAdd, quotaErr = topUp.creditedQuota()
		if quotaErr != nil {
			return quotaErr
		}

		// 标记完成
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		// 增加用户额度（立即写库，保持一致性）
		if err := creditTopUpQuota(tx, topUp.UserId, quotaToAdd, nil); err != nil {
			return err
		}
		var subscriptionOrderCount int64
		if err := tx.Model(&SubscriptionOrder{}).Where("trade_no = ?", topUp.TradeNo).Count(&subscriptionOrderCount).Error; err != nil {
			return err
		}
		if subscriptionOrderCount == 0 {
			var rewardErr error
			reward, rewardErr = grantInviterPercentageRewardTx(tx, topUp.UserId, quotaToAdd)
			if rewardErr != nil {
				return rewardErr
			}
		}

		userId = topUp.UserId
		payMoney = topUp.PaymentAmount()
		paymentMethod = topUp.PaymentMethod
		completed = true
		return nil
	})

	if err != nil {
		return err
	}

	if !completed {
		return nil
	}
	syncCreditUserQuotaCache(userId, quotaToAdd, common.LogText("manual topup"))
	recordInviterTopUpReward(reward)
	RecordTopupLog(userId, common.NewMessage("Administrator completed the order, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%f", payMoney)}), callerIp, paymentMethod, "admin")
	return nil
}
func RechargeCreem(referenceId string, customerEmail string, customerName string, callerIp string) (err error) {
	if referenceId == "" {
		return errors.New("payment order number not provided")
	}

	var quota int
	var completed bool
	var reward *inviterPercentageReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderCreem {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		quota, err = topUp.creditedQuota()
		if err != nil {
			return err
		}
		// 构建更新字段，优先使用邮箱，如果邮箱为空则使用用户名
		updateFields := map[string]any{}

		// 如果有客户邮箱，尝试更新用户邮箱（仅当用户邮箱为空时）
		if customerEmail != "" {
			// 先检查用户当前邮箱是否为空
			var user User
			err = tx.Where("id = ?", topUp.UserId).First(&user).Error
			if err != nil {
				return err
			}

			// 如果用户邮箱为空，则更新为支付时使用的邮箱
			if user.Email == "" {
				updateFields["email"] = customerEmail
			}
		}

		if err := creditTopUpQuota(tx, topUp.UserId, quota, updateFields); err != nil {
			return err
		}
		reward, err = grantInviterPercentageRewardTx(tx, topUp.UserId, quota)
		if err != nil {
			return err
		}
		completed = true
		return nil
	})

	if err != nil {
		common.SysError(common.LogText("creem topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	if !completed {
		return nil
	}
	syncCreditUserQuotaCache(topUp.UserId, quota, common.LogText("creem topup"))
	recordInviterTopUpReward(reward)
	RecordTopupLog(topUp.UserId, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Creem", "quota": logger.FormatQuota(quota), "amount": fmt.Sprintf("%.2f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentMethodCreem)

	return nil
}

func RechargeWaffo(tradeNo string, callerIp string) (err error) {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	var quotaToAdd int
	var reward *inviterPercentageReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderWaffo {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil // 幂等：已成功直接返回
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		quotaToAdd, err = topUp.creditedQuota()
		if err != nil {
			return err
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := creditTopUpQuota(tx, topUp.UserId, quotaToAdd, nil); err != nil {
			return err
		}
		reward, err = grantInviterPercentageRewardTx(tx, topUp.UserId, quotaToAdd)
		return err
	})

	if err != nil {
		common.SysError(common.LogText("waffo topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	syncCreditUserQuotaCache(topUp.UserId, quotaToAdd, common.LogText("waffo topup"))

	recordInviterTopUpReward(reward)
	if quotaToAdd > 0 {
		RecordTopupLog(topUp.UserId, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Waffo", "quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%.2f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentMethodWaffo)
	}

	return nil
}

func RechargeWaffoPancake(tradeNo string) (err error) {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	var quotaToAdd int
	var reward *inviterPercentageReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderWaffoPancake {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		quotaToAdd, err = topUp.creditedQuota()
		if err != nil {
			return err
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := creditTopUpQuota(tx, topUp.UserId, quotaToAdd, nil); err != nil {
			return err
		}
		reward, err = grantInviterPercentageRewardTx(tx, topUp.UserId, quotaToAdd)
		return err
	})

	if err != nil {
		common.SysError(common.LogText("waffo pancake topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	syncCreditUserQuotaCache(topUp.UserId, quotaToAdd, common.LogText("waffo pancake topup"))

	recordInviterTopUpReward(reward)
	if quotaToAdd > 0 {
		RecordLog(topUp.UserId, LogTypeTopup, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Waffo Pancake", "quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%.2f", topUp.Money)}))
	}

	return nil
}
