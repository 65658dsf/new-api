package service

import (
	"context"
	"encoding/base64"
	"net/mail"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type BalanceMailInput struct {
	Email        string `json:"email"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

const mailContext = "new-api/balance-monitor/shared-mail/v1"

func BalanceMailSettings(ctx context.Context) (BalanceMailInput, error) {
	var settings BalanceMailInput
	encoded, err := model.BalanceMailCiphertext(ctx)
	if err != nil || encoded == "" {
		return settings, err
	}
	box, err := monitorCipher()
	if err != nil {
		return settings, err
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return settings, ErrMonitorKey
	}
	clear, err := box.Open(nil, nil, data, []byte(mailContext))
	if err != nil || common.Unmarshal(clear, &settings) != nil || settings.ClientSecret == "" || settings.ClientID == "" || settings.Email == "" {
		return BalanceMailInput{}, ErrMonitorKey
	}
	return settings, nil
}

func SaveBalanceMailSettings(ctx context.Context, input BalanceMailInput, onlyIfMissing bool) error {
	input.Email = strings.TrimSpace(input.Email)
	input.ClientID = strings.TrimSpace(input.ClientID)
	addr, err := mail.ParseAddress(input.Email)
	if err != nil || addr.Address != input.Email || len(input.Email) > 254 || strings.ContainsAny(input.Email, ",;<>") ||
		input.ClientID == "" || len(input.ClientID) > 255 || strings.IndexFunc(input.ClientID, unicode.IsControl) >= 0 || len(input.ClientSecret) > 4096 {
		return ErrMonitorConfig
	}
	if input.ClientSecret == "" {
		old, err := BalanceMailSettings(ctx)
		if err != nil {
			return err
		}
		if old.ClientID == input.ClientID {
			input.ClientSecret = old.ClientSecret
		}
	}
	if strings.TrimSpace(input.ClientSecret) == "" {
		return ErrMonitorConfig
	}
	box, err := monitorCipher()
	if err != nil {
		return err
	}
	clear, err := common.Marshal(input)
	if err != nil {
		return err
	}
	return model.SaveBalanceMailCiphertext(ctx, base64.StdEncoding.EncodeToString(box.Seal(nil, nil, clear, []byte(mailContext))), onlyIfMissing)
}

// Older installations kept the sender on each account. If they disagree,
// preserve those destinations until an administrator chooses one explicitly.
func importBalanceMailSettings(ctx context.Context) error {
	existing, err := model.BalanceMailCiphertext(ctx)
	if err != nil || existing != "" {
		return err
	}
	rows, err := model.ListBalanceMonitors(ctx, 0)
	if err != nil {
		return err
	}
	var shared BalanceMailInput
	for i := range rows {
		row := &rows[i]
		if row.ClientID == "" {
			continue
		}
		secrets, err := monitorSecrets(row)
		if err != nil {
			return err
		}
		if secrets.Secret == "" {
			continue
		}
		current := BalanceMailInput{Email: row.Email, ClientID: row.ClientID, ClientSecret: secrets.Secret}
		if shared.ClientID != "" && shared != current {
			return nil
		}
		shared = current
	}
	if shared.ClientID == "" {
		return nil
	}
	return SaveBalanceMailSettings(ctx, shared, true)
}
