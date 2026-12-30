package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBalanceMonitor(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := useProviderPluginDatabase(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBalanceMonitor{}))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&model.ChannelBalanceMonitor{})) })
	t.Setenv("CRYPTO_SECRET", "monitor-test-key")
	ctx := t.Context()
	threshold := 5000.0
	dialer := monitorDialer
	dialer.dialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("private address reached network dial")
		return nil, nil
	}
	_, err := dialer.DialContext(ctx, "tcp", "127.0.0.1:443")
	require.Error(t, err)
	assert.ErrorIs(t, monitorHTTP.CheckRedirect(nil, nil), http.ErrUseLastResponse)
	input := MonitorInput{Name: "relay", BaseURL: "https://upstream.example/", Token: "sk-private", Email: "admin@example.org", ClientID: "app", ClientSecret: "app+secret", Threshold: &threshold, IntervalSeconds: 60, Enabled: true}
	for _, target := range []string{"http://upstream.example", "https://user:secret@example.org", "https://example.org?a=b"} {
		bad := input
		bad.BaseURL = target
		_, err := SaveBalanceMonitor(ctx, 0, bad)
		require.ErrorIs(t, err, ErrMonitorConfig)
	}
	account, err := SaveBalanceMonitor(ctx, 0, input)
	require.NoError(t, err)
	stale, err := model.GetBalanceMonitor(ctx, account.Id)
	require.NoError(t, err)
	view, err := common.Marshal(stale)
	require.NoError(t, err)
	for _, secret := range []string{input.Token, input.ClientSecret} {
		assert.NotContains(t, string(view), secret)
		assert.NotContains(t, stale.Credentials, secret)
	}
	assert.NotContains(t, string(view), stale.Credentials)
	input.Token, input.ClientSecret = "", ""
	bad := input
	bad.BaseURL = "https://different.example"
	_, err = SaveBalanceMonitor(ctx, account.Id, bad)
	require.ErrorIs(t, err, ErrMonitorConfig)
	account, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	require.ErrorIs(t, stale.Store(ctx), model.ErrMonitorChanged)
	rows, err := model.ListBalanceMonitors(ctx, time.Now().Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	old := monitorHTTP
	t.Cleanup(func() { monitorHTTP = old })
	usage := `{"code":true,"data":{"total_available":0,"user_quota":{"total_available":1618750000}}}`
	var keys, messages []string
	grant := `{"access_token":"temporary","expires_in":3600,"token_type":"Bearer","scope":"email.send"}`
	outcome := "accepted"
	client := *old
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.String() {
		case "https://upstream.example/api/usage/token/":
			assert.Equal(t, "Bearer sk-private", r.Header.Get("Authorization"))
			body = usage
		case "https://upstream.example/api/status":
			assert.Empty(t, r.Header.Get("Authorization"))
			body = `{"success":true,"data":{"quota_per_unit":500000}}`
		case "https://oauth.xzncraft.cn/api/oauth/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "app+secret", r.Form.Get("client_secret"))
			assert.Equal(t, "email.send", r.Form.Get("scope"))
			body = grant
		case "https://oauth.xzncraft.cn/api/v1/email/messages":
			assert.Equal(t, "Bearer temporary", r.Header.Get("Authorization"))
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			messages = append(messages, string(b))
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			if len(keys) == 1 {
				return nil, errors.New("private transport detail")
			}
			body = `{"code":0,"data":{"results":[{"index":0,"status":"` + outcome + `"}]}}`
		default:
			t.Fatalf("unexpected destination %s", r.URL.Host)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	monitorHTTP = &client
	check := func(test bool, want string) {
		t.Helper()
		current, err := model.GetBalanceMonitor(ctx, account.Id)
		require.NoError(t, err)
		status, err := RunBalanceMonitor(ctx, current, test)
		require.NoError(t, err)
		require.Equal(t, want, status)
	}
	check(false, "EMAIL_REQUEST_FAILED")
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0], "3237.5 USD")
	assert.Contains(t, messages[0], "5000 USD")
	usage = `{"code":true,"data":{"user_quota":{"total_available":0}}}`
	check(false, "accepted")
	check(false, "suppressed")
	require.Len(t, keys, 2)
	assert.NotEmpty(t, keys[0])
	assert.Equal(t, keys[0], keys[1])
	assert.Equal(t, messages[0], messages[1])
	check(true, "accepted")
	check(false, "suppressed")
	require.Len(t, keys, 3)
	assert.NotEqual(t, keys[0], keys[2])
	usage = `{"code":true,"data":{"total_available":12}}`
	check(false, "USER_QUOTA_MISSING")
	usage = `{"code":true,"data":{"user_quota":{"total_available":2500000001}}}`
	check(false, "normal")
	usage = `{"code":true,"data":{"user_quota":{"total_available":2500000000}}}`
	outcome = "unknown"
	check(false, "unknown")
	check(false, "suppressed")
	require.Len(t, keys, 4)
	assert.NotEqual(t, keys[0], keys[3])
	due, err := model.ListBalanceMonitors(ctx, time.Now().Unix())
	require.NoError(t, err)
	assert.Empty(t, due)
	for _, invalid := range []string{
		`{"access_token":"temporary","expires_in":0,"token_type":"Bearer","scope":"email.send"}`,
		`{"access_token":"temporary","expires_in":3600,"token_type":"Bearer","scope":"client"}`,
	} {
		grant = invalid
		check(true, "OAUTH_INVALID_GRANT")
	}
	require.Len(t, messages, 4)
	t.Setenv("CRYPTO_SECRET", "")
	t.Setenv("SESSION_SECRET", "")
	account, err = model.GetBalanceMonitor(ctx, account.Id)
	require.NoError(t, err)
	_, err = RunBalanceMonitor(ctx, account, false)
	require.ErrorIs(t, err, ErrMonitorKey)
	account, err = model.GetBalanceMonitor(ctx, account.Id)
	require.NoError(t, err)
	assert.Equal(t, "CREDENTIALS_UNAVAILABLE", account.QueryError)
	assert.Positive(t, account.NextCheck)
	require.NoError(t, model.DeleteBalanceMonitor(ctx, account.Id))
}
