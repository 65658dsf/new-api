package service

import (
	"bytes"
	"context"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
)

// Resolve and validate the very address being dialed. Never forward a
// credential on redirect or opt into a relay's insecure TLS settings.
var monitorDialer = protectedFetchDialer{
	resolver:    net.DefaultResolver,
	dialContext: (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
	getProtection: func() (*common.SSRFProtection, bool, error) {
		policy, enabled, err := currentFetchProtection()
		if err != nil {
			return nil, true, err
		}
		if !enabled {
			policy = &common.SSRFProtection{}
		}
		policy.AllowPrivateIp = false
		policy.ApplyIPFilterForDomain = true
		return policy, true, nil
	},
}
var monitorHTTP = &http.Client{
	Timeout:       12 * time.Second,
	Transport:     &http.Transport{DialContext: monitorDialer.DialContext, IdleConnTimeout: 60 * time.Second, MaxResponseHeaderBytes: 64 << 10},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func monitorRequest(ctx context.Context, method, target string, headers http.Header, body []byte, result any) string {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil {
		return "INVALID_URL"
	}
	if headers != nil {
		req.Header = headers
	}
	resp, err := monitorHTTP.Do(req)
	if err != nil {
		return "REQUEST_FAILED"
	}
	defer resp.Body.Close()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return "INVALID_RESPONSE"
	}
	if resp.StatusCode != http.StatusOK {
		code := "HTTP_" + strconv.Itoa(resp.StatusCode)
		var failure struct {
			Code string `json:"code"`
		}
		if common.Unmarshal(raw, &failure) == nil {
			// Only expose known codes, never upstream error text or headers.
			switch failure.Code {
			case "MAIL_NOT_CONFIGURED", "AUTH_INVALID_TOKEN", "AUTH_FORBIDDEN", "API_ENDPOINT_DISABLED", "BALANCE_INSUFFICIENT", "EMAIL_UNAVAILABLE", "EMAIL_RATE_LIMITED", "EMAIL_INVALID_RECIPIENT", "IDEMPOTENCY_CONFLICT", "OAUTH_INVALID_CLIENT", "OAUTH_INVALID_SCOPE":
				code += "_" + failure.Code
			}
		}
		return code
	}
	if common.Unmarshal(raw, result) != nil {
		return "INVALID_RESPONSE"
	}
	return ""
}

func queryMonitorBalance(ctx context.Context, provider, base, token string) (float64, string) {
	headers := http.Header{"Authorization": {"Bearer " + token}}
	if provider == "sub2api" {
		var usage struct {
			Balance *float64 `json:"balance"`
			Valid   *bool    `json:"isValid"`
			Unit    string   `json:"unit"`
		}
		if problem := monitorRequest(ctx, http.MethodGet, base+"/v1/usage", headers, nil, &usage); problem != "" {
			return 0, "SUB2API_" + problem
		}
		if usage.Valid != nil && !*usage.Valid {
			return 0, "USAGE_DENIED"
		}
		// remaining can describe a key quota or a subscription, not the wallet.
		if usage.Balance == nil {
			return 0, "SUB2API_WALLET_MISSING"
		}
		if usage.Unit != "" && !strings.EqualFold(usage.Unit, "USD") {
			return 0, "SUB2API_UNSUPPORTED_UNIT"
		}
		return *usage.Balance, ""
	}
	if provider != "newapi" && provider != "" {
		return 0, "INVALID_PROVIDER"
	}
	var usage struct {
		Code bool `json:"code"`
		Data struct {
			UserQuota struct {
				Available *int64 `json:"total_available"`
			} `json:"user_quota"`
		} `json:"data"`
	}
	if problem := monitorRequest(ctx, http.MethodGet, base+"/api/usage/token/", headers, nil, &usage); problem != "" {
		return 0, "USAGE_" + problem
	}
	if !usage.Code {
		return 0, "USAGE_DENIED"
	}
	if usage.Data.UserQuota.Available == nil {
		return 0, "USER_QUOTA_MISSING"
	}
	var status struct {
		Success bool `json:"success"`
		Data    struct {
			Unit float64 `json:"quota_per_unit"`
		} `json:"data"`
	}
	if problem := monitorRequest(ctx, http.MethodGet, base+"/api/status", nil, nil, &status); problem != "" {
		return 0, "STATUS_" + problem
	}
	if !status.Success || status.Data.Unit <= 0 {
		return 0, "INVALID_QUOTA_UNIT"
	}
	amount := float64(*usage.Data.UserQuota.Available) / status.Data.Unit
	if math.IsInf(amount, 0) || math.IsNaN(amount) {
		return 0, "INVALID_QUOTA_UNIT"
	}
	return amount, ""
}

func monitorAlertText(m *model.ChannelBalanceMonitor) string {
	text := i18n.Translate("", i18n.MsgBalanceAlertSubject) + "\n" + i18n.Translate("", i18n.MsgBalanceAlertBody, map[string]any{
		"Name":      m.Name,
		"Balance":   strconv.FormatFloat(*m.Balance, 'f', -1, 64),
		"Threshold": strconv.FormatFloat(m.Threshold, 'f', -1, 64),
	})
	if len(m.ProtectedIDs) > 0 {
		var ids []string
		for _, id := range m.ProtectedIDs {
			ids = append(ids, "#"+strconv.Itoa(id))
		}
		text += "\n" + i18n.Translate("", i18n.MsgBalanceProtected, map[string]any{"IDs": strings.Join(ids, ", ")})
	}
	return text
}

func sendMonitorMail(ctx context.Context, m *model.ChannelBalanceMonitor, secret, key, subject, text string) string {
	const origin = "https://oauth.xzncraft.cn"
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"email.send"}, "client_id": {m.ClientID}, "client_secret": {secret}}
	var grant struct {
		Token   string `json:"access_token"`
		Type    string `json:"token_type"`
		Scope   string `json:"scope"`
		Expires int64  `json:"expires_in"`
	}
	headers := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	if problem := monitorRequest(ctx, http.MethodPost, origin+"/api/oauth/token", headers, []byte(form.Encode()), &grant); problem != "" {
		return "OAUTH_" + problem
	}
	if grant.Token == "" || strings.ContainsAny(grant.Token, " \r\n\t") || !strings.EqualFold(grant.Type, "Bearer") || grant.Scope != "email.send" || grant.Expires <= 0 {
		return "OAUTH_INVALID_GRANT"
	}
	data, err := common.Marshal(map[string]string{"to": m.Email, "subject": subject, "text": text})
	if err != nil {
		return "EMAIL_INVALID_REQUEST"
	}
	headers = http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer " + grant.Token}, "Idempotency-Key": {key}}
	var reply struct {
		Code *int `json:"code"`
		Data struct {
			Results []struct {
				Index  *int   `json:"index"`
				Status string `json:"status"`
			} `json:"results"`
		} `json:"data"`
	}
	if problem := monitorRequest(ctx, http.MethodPost, origin+"/api/v1/email/messages", headers, data, &reply); problem != "" {
		return "EMAIL_" + problem
	}
	items := reply.Data.Results
	if reply.Code == nil || *reply.Code != 0 || len(items) != 1 || items[0].Index == nil || *items[0].Index != 0 {
		return "EMAIL_INVALID_RESPONSE"
	}
	switch items[0].Status {
	case "accepted", "rejected", "not_sent", "unknown":
		return items[0].Status
	}
	return "EMAIL_INVALID_RESPONSE"
}
