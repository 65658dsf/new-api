package common

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/tidwall/gjson"
)

const APIKeySpendLimitExceeded = "api_key_spend_limit_exceeded"

// IsUpstreamWalletError is for provider errors only. A local wallet rejection
// can carry exactly the same code and text and must keep its own explanation.
func IsUpstreamWalletError(message, code, errorType string) bool {
	for _, value := range []string{code, errorType} {
		switch strings.ToLower(value) {
		case "insufficient_user_quota", "insufficient_quota", "insufficient_balance", "insufficient_funds",
			"billing_hard_limit_reached", APIKeySpendLimitExceeded:
			return true
		}
	}
	lower := strings.ToLower(message)
	for _, phrase := range []string{
		"insufficient user quota", "wallet quota insufficient", "not enough quota to pre-consume",
		"insufficient balance", "insufficient funds", "insufficient credits", "credit balance is too low",
		"you exceeded your current quota", "billing hard limit has been reached",
		"用户额度不足", "使用者額度不足", "用户配额不足", "预扣费额度失败", "預扣費額度失敗",
		"余额不足", "餘額不足", "账户欠费", "钱包欠费",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// PublicErrorFieldsJSON protects diagnostic fields in stored records. Keep
// other fields byte-for-byte, including configured URLs and large integers.
func PublicErrorFieldsJSON(raw string) string {
	return publicErrorFieldsJSON(raw, false)
}

// UserStreamErrorFieldsJSON also hides provider balances in stream diagnostics
// shown in a customer's usage history.
func UserStreamErrorFieldsJSON(raw string) string {
	return publicErrorFieldsJSON(raw, true)
}

func publicErrorFieldsJSON(raw string, hideWallet bool) string {
	if raw == "" {
		return raw
	}
	if !kitutil.Valid(StringToByteSlice(raw)) {
		if PublicErrorText(raw) != raw {
			return "{}"
		}
		return raw
	}

	var out strings.Builder
	last := 0
	replace := func(value gjson.Result, replacement string) {
		out.WriteString(raw[last:value.Index])
		out.WriteString(replacement)
		last = value.Index + len(value.Raw)
	}
	var visit func(gjson.Result, bool)
	visit = func(value gjson.Result, diagnostic bool) {
		switch value.Type {
		case gjson.JSON:
			value.ForEach(func(key, child gjson.Result) bool {
				switch strings.ToLower(key.Str) {
				case "error", "errors", "end_error", "plugin_errors", "database_error", "error_message", "errormessage",
					"last_error", "lasterror", "error_description", "reason", "fail_reason", "failreason",
					"status_reason", "reject_reason", "message", "detail", "description", "content_parts":
					visit(child, true)
				case "address", "host", "hostname", "ip", "port", "url", "endpoint":
					// A transport error can be the object itself, with the
					// connection coordinates alongside its message.
					message := value.Get("message").Str
					if diagnostic || PublicErrorText(message) != message {
						replace(child, "null")
					}
				case "result":
					// Task APIs also use result for a successful asset URL.
					if child.Type == gjson.String && !strings.HasPrefix(child.Str, "http://") && !strings.HasPrefix(child.Str, "https://") && !strings.HasPrefix(child.Str, "data:") {
						visit(child, true)
					} else {
						visit(child, diagnostic)
					}
				default:
					visit(child, diagnostic)
				}
				return true
			})
		case gjson.String:
			if diagnostic {
				if hideWallet && IsUpstreamWalletError(value.Str, "", "") {
					replace(value, strconv.Quote(APIKeySpendLimitExceeded))
				} else if public := PublicErrorText(value.Str); public != value.Str {
					replace(value, strconv.Quote(public))
				}
			}
		}
	}
	root := gjson.Parse(raw)
	visit(root, root.Type == gjson.String)
	if last == 0 {
		return raw
	}
	out.WriteString(raw[last:])
	return out.String()
}
