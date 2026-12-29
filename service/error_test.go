package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResetStatusCode(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		statusCode       int
		statusCodeConfig string
		expectedCode     int
	}{
		{
			name:             "map string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"503"}`,
			expectedCode:     503,
		},
		{
			name:             "map int value",
			statusCode:       429,
			statusCodeConfig: `{"429":503}`,
			expectedCode:     503,
		},
		{
			name:             "skip invalid string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"bad-code"}`,
			expectedCode:     429,
		},
		{
			name:             "skip status code 200",
			statusCode:       200,
			statusCodeConfig: `{"200":503}`,
			expectedCode:     200,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newAPIError := &types.NewAPIError{
				StatusCode: tc.statusCode,
			}
			ResetStatusCode(newAPIError, tc.statusCodeConfig)
			require.Equal(t, tc.expectedCode, newAPIError.StatusCode)
		})
	}
}

func TestRelayErrorHandlerTruncatesInvalidJSONBodyInLog(t *testing.T) {
	withDebugEnabled(t, false)

	body := strings.Repeat("b", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "bad response status code 500", newAPIError.Error())
	require.Contains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), fmt.Sprintf("original_length=%d", len(body)))
	require.NotContains(t, logBuffer.String(), strings.Repeat("b", common.LocalLogContentLimit+1))
}

func TestRelayErrorHandlerKeepsStructuredErrorMessage(t *testing.T) {
	message := strings.Repeat("c", common.LocalLogContentLimit+256)
	body := `{"message":"` + message + `"}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsOpenAIErrorMessage(t *testing.T) {
	message := strings.Repeat("d", common.LocalLogContentLimit+256)
	body := `{"error":{"message":"` + message + `","type":"server_error","code":"server_error"}}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestClientRelayErrorUpstreamWallet(t *testing.T) {
	const original = "Insufficient user quota, remaining quota: ＄-8.698418 (request id: provider-id)"
	const limit = "api_key_spend_limit_exceeded"
	for _, tc := range []struct {
		name string
		body string
	}{
		{"message only", `{"message":"` + original + `"}`},
		{"localized", `{"error":{"message":"用户额度不足, 剩余额度: -8.69"}}`},
		{"plain text", "使用者額度不足，剩餘額度：-8.69"},
		{"code only", `{"error":{"code":"insufficient_balance"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(tc.body))}
			internal := RelayErrorHandler(context.Background(), resp, false)
			require.NotNil(t, internal)
			client := ClientRelayError(internal)
			require.NotNil(t, client)
			assert.Equal(t, http.StatusForbidden, client.StatusCode)
			assert.Equal(t, types.OpenAIError{Message: limit, Code: limit, Type: limit}, client.ToOpenAIError())
			assert.Equal(t, types.ClaudeError{Message: limit, Type: limit}, client.ToClaudeError())
		})
	}
	for _, other := range []*types.NewAPIError{
		types.NewErrorWithStatusCode(errors.New(original), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden),
		types.NewOpenAIError(errors.New("permission denied"), "access_denied", http.StatusForbidden),
		types.NewOpenAIError(errors.New("per-minute quota exceeded"), "rate_limit_exceeded", http.StatusTooManyRequests),
	} {
		assert.Same(t, other, ClientRelayError(other))
	}
}

func TestClientUpstreamEventWallet(t *testing.T) {
	const detail = `{"type":"new_api_error","code":"insufficient_user_quota","message":"Insufficient user quota, remaining quota: -8","metadata":{"balance":-8}}`
	const public = `{"message":"api_key_spend_limit_exceeded","type":"api_key_spend_limit_exceeded","code":"api_key_spend_limit_exceeded","param":""}`
	assert.JSONEq(t, `{"type":"error","error":`+public+`}`,
		ClientUpstreamEvent(`{"type":"error","error":`+detail+`}`))
	assert.JSONEq(t, `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":`+public+`}}`,
		ClientUpstreamEvent(`{"type":"response.failed","response":{"id":"resp_1","error":`+detail+`}}`))
	const ordinary = `{"type":"response.output_text.delta","delta":"Insufficient user quota","error":null}`
	assert.Equal(t, ordinary, ClientUpstreamEvent(ordinary))
}

func TestRelayErrorHandlerTreatsClaudeExtraUsageAsChannelError(t *testing.T) {
	message := "Third-party apps now draw from your extra usage, not your plan limits. Add more at claude.ai/settings/usage and keep going."
	testCases := []struct {
		name string
		body string
	}{
		{
			name: "anthropic error object",
			body: `{"error":{"type":"invalid_request_error","message":"` + message + `"}}`,
		},
		{
			name: "plain text body",
			body: "HTTP 400: " + message,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}

			newAPIError := RelayErrorHandler(context.Background(), resp, false)

			require.NotNil(t, newAPIError)
			require.True(t, types.IsChannelError(newAPIError))
			require.Equal(t, types.ErrorCodeChannelNoAvailableKey, newAPIError.GetErrorCode())
			require.Equal(t, http.StatusTooManyRequests, newAPIError.StatusCode)
			require.Contains(t, newAPIError.Error(), "Third-party apps")
		})
	}
}

func TestRelayErrorHandlerKeepsInvalidJSONBodyInDebugLog(t *testing.T) {
	withDebugEnabled(t, true)

	body := strings.Repeat("e", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.NotContains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), body)
}

func withDebugEnabled(t *testing.T, enabled bool) {
	t.Helper()

	oldDebug := common.DebugEnabled
	common.DebugEnabled = enabled
	t.Cleanup(func() {
		common.DebugEnabled = oldDebug
	})
}
