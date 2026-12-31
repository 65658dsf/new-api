package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
)

type MonitorInput struct {
	DisallowBindings bool     `json:"-"`
	ChannelIDs       []int    `json:"channel_ids"`
	Provider         string   `json:"provider"`
	Name             string   `json:"name"`
	BaseURL          string   `json:"base_url"`
	Token            string   `json:"token"`
	Threshold        *float64 `json:"threshold"`
	IntervalSeconds  int      `json:"interval_seconds"`
	Enabled          bool     `json:"enabled"`
}

type monitorCredentials struct{ Token, Secret string }

var ErrMonitorConfig = errors.New("invalid balance monitor configuration")
var ErrMonitorOperate = errors.New("channel operation permission required")
var ErrMonitorKey = errors.New("balance monitor encryption key unavailable")

// Only a persistent installation key can protect credentials across restarts.
// Bind the ciphertext to its destinations to prevent credential substitution.
func monitorCipher() (cipher.AEAD, error) {
	if os.Getenv("CRYPTO_SECRET") == "" && os.Getenv("SESSION_SECRET") == "" {
		return nil, ErrMonitorKey
	}
	key := sha256.Sum256([]byte("new-api/balance-monitor/v1\x00" + common.CryptoSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func monitorCredentialScope(m *model.ChannelBalanceMonitor) []byte {
	// Preserve the original authenticated data for existing New API accounts.
	scope := m.BaseURL + "\x00" + m.ClientID
	if m.Provider != "" && m.Provider != "newapi" {
		scope += "\x00" + m.Provider
	}
	return []byte(scope)
}

func monitorSecrets(m *model.ChannelBalanceMonitor) (monitorCredentials, error) {
	var secrets monitorCredentials
	box, err := monitorCipher()
	if err != nil {
		return secrets, err
	}
	data, err := base64.StdEncoding.DecodeString(m.Credentials)
	if err != nil {
		return secrets, ErrMonitorKey
	}
	clear, err := box.Open(nil, nil, data, monitorCredentialScope(m))
	if err != nil || common.Unmarshal(clear, &secrets) != nil || secrets.Token == "" {
		return monitorCredentials{}, ErrMonitorKey
	}
	return secrets, nil
}

func sealMonitorCredentials(m *model.ChannelBalanceMonitor, secrets monitorCredentials) error {
	box, err := monitorCipher()
	if err != nil {
		return err
	}
	clear, err := common.Marshal(secrets)
	if err != nil {
		return err
	}
	m.Credentials = base64.StdEncoding.EncodeToString(box.Seal(nil, nil, clear, monitorCredentialScope(m)))
	return nil
}

func SaveBalanceMonitor(ctx context.Context, id int, input MonitorInput) (*model.ChannelBalanceMonitor, error) {
	base := strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
	if input.Provider == "" {
		input.Provider = "newapi"
	}
	if input.Provider != "sub2api" && input.Provider != "newapi" {
		return nil, ErrMonitorConfig
	}
	if input.Provider == "sub2api" {
		base = strings.TrimSuffix(base, "/v1")
	}
	u, err := url.Parse(base)
	input.Name = strings.TrimSpace(input.Name)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#\\ \t\r\n") || len(base) > 1024 ||
		input.Name == "" || len(input.Name) > 128 || strings.IndexFunc(input.Name, unicode.IsControl) >= 0 ||
		input.Threshold == nil || *input.Threshold < 0 || math.IsNaN(*input.Threshold) || math.IsInf(*input.Threshold, 0) ||
		input.IntervalSeconds < 60 || input.IntervalSeconds > 86400 || len(input.Token) > 4096 ||
		strings.IndexFunc(input.Token, unicode.IsSpace) >= 0 || strings.IndexFunc(input.Token, unicode.IsControl) >= 0 {
		return nil, ErrMonitorConfig
	}
	m := &model.ChannelBalanceMonitor{}
	sender, err := BalanceMailSettings(ctx)
	if err != nil {
		return nil, err
	}
	var legacySecret string
	tokenChanged := input.Token != ""
	if id != 0 {
		m, err = model.GetBalanceMonitor(ctx, id)
		if err != nil {
			return nil, err
		}
		if m.BusyUntil > time.Now().Unix() {
			return nil, model.ErrMonitorChanged
		}
		old, err := monitorSecrets(m)
		if err != nil && input.Token == "" {
			return nil, err
		}
		if err == nil {
			tokenChanged = tokenChanged && input.Token != old.Token
			if input.Token == "" && base == m.BaseURL && input.Provider == m.Provider {
				input.Token = old.Token
			}
			if sender.ClientID == "" {
				legacySecret = old.Secret
			}
		}
	}
	if input.DisallowBindings && (len(input.ChannelIDs) > 0 || len(m.ChannelIDs) > 0) {
		return nil, ErrMonitorOperate
	}
	if input.Token == "" {
		return nil, ErrMonitorConfig
	}
	if base != m.BaseURL || tokenChanged || m.Provider != input.Provider {
		m.Balance, m.CheckedAt, m.QueryError = nil, 0, ""
	}
	if m.Balance == nil || m.Threshold != *input.Threshold {
		m.AlertKey, m.AlertText, m.MailStatus, m.MailAt = "", "", "", 0
	}
	m.Name, m.BaseURL, m.Provider = input.Name, base, input.Provider
	if sender.ClientID != "" {
		m.SetMailDestination(sender.Email, sender.ClientID)
	}
	if err = sealMonitorCredentials(m, monitorCredentials{Token: input.Token, Secret: legacySecret}); err != nil {
		return nil, err
	}
	m.Threshold, m.IntervalSeconds, m.Enabled = *input.Threshold, input.IntervalSeconds, input.Enabled
	m.NextCheck = 0
	return m, m.SaveBindings(ctx, input.ChannelIDs)
}

func RunBalanceMonitor(ctx context.Context, m *model.ChannelBalanceMonitor, testMail bool) (string, error) {
	now := time.Now().Unix()
	if m.BusyUntil > now {
		return "", model.ErrMonitorChanged
	}
	secrets, err := monitorSecrets(m)
	if err == nil {
		var sender BalanceMailInput
		sender, err = BalanceMailSettings(ctx)
		if err == nil && sender.ClientID != "" {
			changed := m.SetMailDestination(sender.Email, sender.ClientID)
			if changed || secrets.Secret != "" {
				if err := sealMonitorCredentials(m, monitorCredentials{Token: secrets.Token}); err != nil {
					return "", err
				}
			}
			secrets.Secret = sender.ClientSecret
		}
	}
	if err != nil {
		if !testMail {
			m.QueryError, m.CheckedAt = "CREDENTIALS_UNAVAILABLE", now
			m.NextCheck = now + int64(m.IntervalSeconds)
			if saveErr := m.Store(ctx); saveErr != nil {
				return "", saveErr
			}
		}
		return "", err
	}
	m.BusyUntil = now + 90
	if err = m.Store(ctx); err != nil {
		return "", err
	}
	// Finish even if the initiating browser disconnects after the request.
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	var status string
	if testMail {
		if secrets.Secret == "" {
			status = "MAIL_NOT_CONFIGURED"
		} else {
			status = sendMonitorMail(run, m, secrets.Secret, common.GetUUID(), i18n.Translate("", i18n.MsgBalanceTestSubject), i18n.Translate("", i18n.MsgBalanceTestBody, map[string]any{"Name": m.Name}))
		}
	} else {
		amount, problem := queryMonitorBalance(run, m.Provider, m.BaseURL, secrets.Token)
		m.CheckedAt, m.QueryError = time.Now().Unix(), problem
		status = problem
		if problem == "" {
			m.Balance = &amount
			changed, routeErr := m.ReconcileBalanceChannels(run)
			if len(changed) > 0 && amount < m.Threshold {
				CloseActiveWebSocketsForChannels(changed, ChannelDisabledCloseReason)
			}
			switch {
			case routeErr != nil:
				m.QueryError, status = "CHANNEL_UPDATE_FAILED", "CHANNEL_UPDATE_FAILED"
				common.SysError(common.LogText("Balance monitor check failed for account %d", m.Id))
			case amount > m.Threshold:
				m.AlertKey, m.AlertText, m.MailStatus, m.MailAt = "", "", "", 0
				status = "normal"
			case len(m.ChannelIDs) > 0 && amount == m.Threshold:
				status = "normal"
			case len(m.ChannelIDs) > 0 && len(m.ProtectedIDs) == 0 && len(m.DisabledIDs) > 0:
				status = "channels_disabled"
			case secrets.Secret == "":
				status = "MAIL_NOT_CONFIGURED"
				m.MailStatus, m.MailAt = status, 0
			case m.MailStatus == "accepted" || m.MailStatus == "unknown":
				status = "suppressed"
			default:
				if m.AlertKey == "" {
					m.AlertKey = common.GetUUID()
					m.AlertText = monitorAlertText(m)
					// Freeze the request before sending so a lost acknowledgement or a
					// process restart retries exactly the same message with the same key.
					if err = m.Store(run); err != nil {
						return "", err
					}
				}
				subject, body, _ := strings.Cut(m.AlertText, "\n")
				status = sendMonitorMail(run, m, secrets.Secret, m.AlertKey, subject, body)
				m.MailStatus, m.MailAt = status, time.Now().Unix()
				if status == "rejected" || status == "not_sent" {
					m.AlertKey, m.AlertText = "", ""
				}
			}
		}
		m.NextCheck = time.Now().Unix() + int64(m.IntervalSeconds)
	}
	m.BusyUntil = 0
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	return status, m.Store(save)
}

func StartBalanceMonitors() {
	if !common.IsMasterNode {
		return
	}
	if err := importBalanceMailSettings(context.Background()); err != nil {
		common.SysError(common.LogText("Balance monitor mail settings import failed"))
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx := context.Background()
			rows, err := model.ListBalanceMonitors(ctx, time.Now().Unix())
			if err != nil {
				common.SysError(common.LogText("Balance monitor scan failed"))
				continue
			}
			var group sync.WaitGroup
			slots := make(chan struct{}, 4)
			for i := range rows {
				slots <- struct{}{}
				group.Go(func() {
					defer func() { <-slots }()
					if _, err := RunBalanceMonitor(ctx, &rows[i], false); err != nil && !errors.Is(err, model.ErrMonitorChanged) {
						common.SysError(common.LogText("Balance monitor check failed for account %d", rows[i].Id))
					}
				})
			}
			group.Wait()
		}
	}()
}
