package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: common.PublicErrorText(desc),
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(common.LogText("error: %s", text))
			text = "request to the upstream address failed"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func claudeThirdPartyExtraUsageError(statusCode int, message string) *types.NewAPIError {
	if statusCode != http.StatusBadRequest {
		return nil
	}
	if !isClaudeThirdPartyExtraUsageMessage(message) {
		return nil
	}
	return types.NewOpenAIError(errors.New(strings.TrimSpace(message)), types.ErrorCodeChannelNoAvailableKey, http.StatusTooManyRequests)
}

func isClaudeThirdPartyExtraUsageMessage(message string) bool {
	lowerMessage := strings.ToLower(message)
	return strings.Contains(lowerMessage, "third-party apps") &&
		strings.Contains(lowerMessage, "extra usage") &&
		strings.Contains(lowerMessage, "settings/usage")
}

// An unstructured upstream response normally keeps only the HTTP status.
// Retain the classification without exposing the raw body to other callers.
type walletResponseError struct{ error }

// ClientRelayError builds the outbound error without changing diagnostics,
// retry decisions or the error passed to report hooks.
func ClientRelayError(err *types.NewAPIError) *types.NewAPIError {
	if err == nil || RelayErrorSource(err) != "upstream" {
		return err
	}
	oai, _ := err.RelayError.(types.OpenAIError)
	if _, wallet := err.Err.(walletResponseError); !wallet && !common.IsUpstreamWalletError(err.Error(), string(err.GetErrorCode()), oai.Type) {
		return err
	}
	const limit = common.APIKeySpendLimitExceeded
	return types.WithOpenAIError(types.OpenAIError{Message: limit, Type: limit, Code: limit}, err.StatusCode)
}

// ClientUpstreamEvent handles errors forwarded directly as SSE or WebSocket
// events. Inspect only protocol error fields, never generated text.
func ClientUpstreamEvent(data string) string {
	if !strings.Contains(data, `"error"`) && !strings.Contains(data, `"upstream_error"`) {
		return data
	}
	event := gjson.Parse(data)
	kind := event.Get("type").Str
	detail := event.Get("error")
	if kind == "response.failed" {
		detail = event.Get("response.error")
	}
	if !detail.Exists() && (kind == "error" || kind == "upstream_error") {
		detail = event
	}
	message := detail.Get("message").Str
	if detail.Type == gjson.String {
		message = detail.Str
	}
	errorType := detail.Get("type").Str
	if !common.IsUpstreamWalletError(message, detail.Get("code").Str, errorType) {
		return data
	}

	const limit = common.APIKeySpendLimitExceeded
	public := types.OpenAIError{Message: limit, Type: limit, Code: limit}
	out := make(map[string]any)
	for _, field := range []string{"type", "status", "event_id", "stream_id", "response_id", "sequence_number"} {
		if value := event.Get(field); value.Exists() {
			out[field] = json.RawMessage(value.Raw)
		}
	}
	switch {
	case kind == "response.failed":
		out["response"] = map[string]any{"id": event.Get("response.id").Str, "status": "failed", "error": public}
	case event.Get("error").Exists():
		out["error"] = public
	default:
		out["message"], out["code"] = limit, limit
	}
	return common.MapToJsonStr(out)
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		if extraUsageErr := claudeThirdPartyExtraUsageError(resp.StatusCode, responseBodyText); extraUsageErr != nil {
			return extraUsageErr
		}
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, common.LogText("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
			if common.IsUpstreamWalletError(responseBodyText, "", "") {
				newApiErr.Err = walletResponseError{newApiErr.Err}
			}
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if extraUsageErr := claudeThirdPartyExtraUsageError(resp.StatusCode, newApiErr.Error()); extraUsageErr != nil {
				return extraUsageErr
			}
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if extraUsageErr := claudeThirdPartyExtraUsageError(resp.StatusCode, message); extraUsageErr != nil {
		return extraUsageErr
	}
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, common.LogText("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if common.IsUpstreamWalletError("", gjson.Get(responseBodyText, "code").Str, gjson.Get(responseBodyText, "error.code").Str) {
		newApiErr.Err = walletResponseError{newApiErr.Err}
	}
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

// TaskErrorWrapper masks the upstream addresses of the task channel in network
// errors; see common.MaskSensitiveInfo.
func TaskErrorWrapper(err error, code string, statusCode int, upstreamURLs ...string) *taskdto.TaskError {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(err.Error())
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(common.LogText("error: %s", common.MaskSensitiveInfo(err.Error(), upstreamURLs...)))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text, upstreamURLs...)
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
// 保留原始 NewAPIError（含错误码、skipRetry 与 recordErrorLog 语义），
// 并在错误来源为本机时标记 LocalError，避免被任务重试和渠道错误处理误判为上游失败。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	cause := apiErr.Err
	if cause == nil {
		cause = errors.New(apiErr.Error())
	}
	return &taskdto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    common.PublicError(cause).Error(),
		StatusCode: apiErr.StatusCode,
		LocalError: RelayErrorSource(apiErr) == "local",
		Error:      apiErr,
	}
}
