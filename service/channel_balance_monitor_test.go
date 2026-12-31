package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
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
	require.NoError(t, db.AutoMigrate(&model.ChannelBalanceMonitor{}, &model.Option{}, &model.SystemTask{}))
	t.Cleanup(func() {
		require.NoError(t, db.Migrator().DropTable(&model.ChannelBalanceMonitor{}, &model.Option{}, &model.SystemTask{}))
	})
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
	input := MonitorInput{Name: "relay", BaseURL: "https://upstream.example/", Token: "sk-private", Threshold: &threshold, IntervalSeconds: 60, Enabled: true}
	sender := BalanceMailInput{Email: "admin@example.org", ClientID: "app", ClientSecret: "app+secret"}
	require.NoError(t, SaveBalanceMailSettings(ctx, sender, false))
	encrypted, err := model.BalanceMailCiphertext(ctx)
	require.NoError(t, err)
	assert.NotContains(t, encrypted, sender.ClientSecret)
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
	for _, secret := range []string{input.Token, sender.ClientSecret} {
		assert.NotContains(t, string(view), secret)
		assert.NotContains(t, stale.Credentials, secret)
	}
	assert.NotContains(t, string(view), stale.Credentials)
	creds, err := monitorSecrets(account)
	require.NoError(t, err)
	assert.Empty(t, creds.Secret)
	input.Token = ""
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
		case "https://upstream.example/v1/usage":
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "Bearer sk-sub2", r.Header.Get("Authorization"))
			body = usage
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
	require.ErrorIs(t, SaveBalanceMailSettings(ctx, BalanceMailInput{Email: sender.Email, ClientID: "different"}, false), ErrMonitorConfig)
	require.NoError(t, SaveBalanceMailSettings(ctx, BalanceMailInput{Email: "new@example.org", ClientID: sender.ClientID}, false))
	outcome = "accepted"
	check(false, "accepted")
	require.Len(t, messages, 5)
	assert.Contains(t, messages[4], "new@example.org")
	assert.NotEqual(t, keys[3], keys[4])
	input.Provider = "sub2api"
	input.BaseURL = "https://upstream.example/v1/"
	_, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.ErrorIs(t, err, ErrMonitorConfig, "switching providers must require a fresh key")
	input.Token = "sk-sub2"
	threshold = 100
	account, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	assert.Nil(t, account.Balance)
	assert.Empty(t, account.MailStatus)
	usage = `{"isValid":true,"mode":"unrestricted","unit":"USD","remaining":98.01754751,"balance":98.01754751}`
	check(false, "accepted")
	check(false, "suppressed")
	require.Len(t, messages, 6)
	assert.Contains(t, messages[5], "98.01754751 USD")
	assert.Contains(t, messages[5], "new@example.org")
	usage = `{"mode":"limited","remaining":0,"quota":{"remaining":0}}`
	check(false, "SUB2API_WALLET_MISSING")
	account, err = model.GetBalanceMonitor(ctx, account.Id)
	require.NoError(t, err)
	require.NotNil(t, account.Balance)
	assert.InDelta(t, 98.01754751, *account.Balance, 1e-8)
	usage = `{"isValid":false,"balance":0}`
	check(false, "USAGE_DENIED")
	usage = `{"isValid":true,"balance":0,"unit":"CNY"}`
	check(false, "SUB2API_UNSUPPORTED_UNIT")
	usage = `{"isValid":true,"remaining":0,"balance":120}`
	check(false, "normal")
	usage = `{"isValid":true,"balance":0}`
	check(false, "accepted")
	require.Len(t, messages, 7)
	assert.Contains(t, messages[6], " 0 USD")
	due, err := model.ListBalanceMonitors(ctx, time.Now().Unix())
	require.NoError(t, err)
	assert.Empty(t, due)
	validGrant := grant
	for _, invalid := range []string{
		`{"access_token":"temporary","expires_in":0,"token_type":"Bearer","scope":"email.send"}`,
		`{"access_token":"temporary","expires_in":3600,"token_type":"Bearer","scope":"client"}`,
	} {
		grant = invalid
		check(true, "OAUTH_INVALID_GRANT")
	}
	grant = validGrant
	require.Len(t, messages, 7)
	for _, channel := range []model.Channel{
		{Id: 1, Group: "default", Models: "a", OtherInfo: `{"other":"preserved"}`},
		{Id: 2, Group: "default", Models: "a"},
		{Id: 3, Group: "default,pro", Models: "a,b"},
		{Id: 4, Group: "default,pro", Models: "a,b", Status: common.ChannelStatusManuallyDisabled},
		{Id: 5, Group: "default", Models: "b"},
		{Id: 6, Group: "pro", Models: "a"},
	} {
		require.NoError(t, db.Create(&channel).Error)
		require.NoError(t, channel.AddAbilities(db))
	}
	for _, ids := range [][]int{{0}, {1, 1}, {8}} {
		input.ChannelIDs = ids
		_, err = SaveBalanceMonitor(ctx, account.Id, input)
		require.ErrorIs(t, err, model.ErrMonitorBinding)
	}
	input.ChannelIDs = []int{2, 1}
	account, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	_, err = SaveBalanceMonitor(ctx, 0, input)
	require.ErrorIs(t, err, model.ErrMonitorBinding)
	check(true, "accepted")
	usage = `{"isValid":true,"balance":100}`
	check(false, "normal")
	usage = `{"isValid":false,"balance":0}`
	check(false, "USAGE_DENIED")
	var active []int
	require.NoError(t, db.Model(&model.Channel{}).Where("status = ?", common.ChannelStatusEnabled).Order("id").Pluck("id", &active).Error)
	assert.Equal(t, []int{1, 2, 3, 5, 6}, active)
	usage = `{"isValid":true,"balance":0}`
	check(false, "channels_disabled")
	check(false, "channels_disabled")
	require.Len(t, messages, 8, "only the explicit test message should be sent")
	input.ChannelIDs = []int{1, 2, 3, 4}
	_, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	check(false, "accepted")
	check(false, "suppressed")
	require.Len(t, messages, 9)
	assert.Contains(t, messages[8], "#3")
	saved, err := model.GetBalanceMonitor(ctx, account.Id)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2}, saved.DisabledIDs)
	assert.Equal(t, []int{3}, saved.ProtectedIDs, "only channel 3 can route pro/b")
	require.True(t, model.UpdateChannelStatus(2, "", common.ChannelStatusManuallyDisabled, "manual operation"))
	usage = `{"isValid":true,"balance":101}`
	check(false, "normal")
	require.NoError(t, db.Model(&model.Channel{}).Where("status = ?", common.ChannelStatusEnabled).Order("id").Pluck("id", &active).Error)
	assert.Equal(t, []int{1, 3, 5, 6}, active)
	require.NoError(t, db.Model(&model.Ability{}).Where("enabled = ?", true).Distinct("channel_id").Order("channel_id").Pluck("channel_id", &active).Error)
	assert.Equal(t, []int{1, 3, 5, 6}, active)
	var restored model.Channel
	require.NoError(t, db.First(&restored, 1).Error)
	assert.Equal(t, "preserved", restored.GetOtherInfo()["other"])
	input.ChannelIDs = []int{1}
	_, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	usage = `{"isValid":true,"balance":0}`
	check(false, "channels_disabled")
	input.ChannelIDs = []int{}
	_, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	input.ChannelIDs = []int{1}
	_, err = SaveBalanceMonitor(ctx, account.Id, input)
	require.NoError(t, err)
	usage = `{"isValid":true,"balance":101}`
	check(false, "normal")
	require.NoError(t, db.First(&restored, 1).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, restored.Status, "a new binding must not inherit a previous hold")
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

func TestBalanceConcurrentLastRoute(t *testing.T) {
	db := useProviderPluginDatabase(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBalanceMonitor{}, &model.SystemTask{}))
	t.Cleanup(func() {
		require.NoError(t, db.Migrator().DropTable(&model.ChannelBalanceMonitor{}, &model.SystemTask{}))
	})
	ctx := t.Context()
	var monitors [2]model.ChannelBalanceMonitor
	for i := range monitors {
		c := model.Channel{Group: "default", Models: "a"}
		require.NoError(t, db.Create(&c).Error)
		require.NoError(t, c.AddAbilities(db))
		monitors[i] = model.ChannelBalanceMonitor{Threshold: 10, Balance: new(float64)}
		require.NoError(t, monitors[i].SaveBindings(ctx, []int{c.Id}))
	}
	stale := monitors[0]
	require.NoError(t, monitors[0].Store(ctx))
	_, err := stale.ReconcileBalanceChannels(ctx)
	require.ErrorIs(t, err, model.ErrMonitorChanged)
	var wg sync.WaitGroup
	for i := range monitors {
		wg.Go(func() {
			_, err := monitors[i].ReconcileBalanceChannels(ctx)
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, 1, len(monitors[0].DisabledIDs)+len(monitors[1].DisabledIDs))
	assert.Equal(t, 1, len(monitors[0].ProtectedIDs)+len(monitors[1].ProtectedIDs))
	var n int64
	require.NoError(t, db.Model(&model.Ability{}).Where("enabled = ?", true).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

func TestBalanceMailUpgrade(t *testing.T) {
	db := useProviderPluginDatabase(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBalanceMonitor{}, &model.Option{}))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&model.ChannelBalanceMonitor{}, &model.Option{})) })
	t.Setenv("CRYPTO_SECRET", "monitor-test-key")
	ctx := t.Context()
	var last int
	for _, email := range []string{"admin@example.org", "different@example.org"} {
		row := &model.ChannelBalanceMonitor{Email: email, ClientID: "old", BaseURL: "https://example.org"}
		require.NoError(t, sealMonitorCredentials(row, monitorCredentials{Token: "old-key", Secret: "old-secret"}))
		require.NoError(t, row.Store(ctx))
		last = row.Id
	}
	require.NoError(t, importBalanceMailSettings(ctx))
	settings, err := BalanceMailSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, settings)
	require.NoError(t, model.DeleteBalanceMonitor(ctx, last))
	require.NoError(t, importBalanceMailSettings(ctx))
	settings, err = BalanceMailSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, BalanceMailInput{Email: "admin@example.org", ClientID: "old", ClientSecret: "old-secret"}, settings)
	settings.ClientSecret = "rotated"
	require.NoError(t, SaveBalanceMailSettings(ctx, settings, false))
	require.NoError(t, importBalanceMailSettings(ctx))
	current, err := BalanceMailSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, settings, current)
}
