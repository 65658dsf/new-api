package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func monitorError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrMonitorOperate):
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
	case errors.Is(err, model.ErrMonitorBinding):
		common.ApiErrorT(c, "A selected channel is missing or already linked to another account.")
	case errors.Is(err, service.ErrMonitorConfig):
		common.ApiErrorT(c, "Check the HTTPS address, credentials, email, threshold and interval")
	case errors.Is(err, service.ErrMonitorKey):
		common.ApiErrorT(c, "Configure a persistent CRYPTO_SECRET or SESSION_SECRET and re-enter both secrets")
	case errors.Is(err, model.ErrMonitorChanged):
		common.ApiErrorT(c, "Account busy or changed. Refresh and retry")
	default:
		common.ApiErrorT(c, "Operation failed")
	}
}

func GetBalanceMailSettings(c *gin.Context) {
	settings, err := service.BalanceMailSettings(c.Request.Context())
	if err != nil {
		monitorError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"email": settings.Email, "client_id": settings.ClientID})
}

func SaveBalanceMailSettings(c *gin.Context) {
	var input service.BalanceMailInput
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10), &input) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.SaveBalanceMailSettings(c.Request.Context(), input, false); err != nil {
		monitorError(c, err)
		return
	}
	recordManageAudit(c, "balance_monitor.mail.save", map[string]any{"secret_changed": input.ClientSecret != ""})
	common.ApiSuccess(c, nil)
}

func ListBalanceMonitors(c *gin.Context) {
	rows, err := model.ListBalanceMonitors(c.Request.Context(), 0)
	if err != nil {
		monitorError(c, err)
		return
	}
	common.ApiSuccess(c, rows)
}

func BalanceChannelOptions(c *gin.Context) {
	options, err := model.BalanceChannelOptions(c.Request.Context())
	if err != nil {
		monitorError(c, err)
		return
	}
	common.ApiSuccess(c, options)
}

func canOperateMonitorChannels(c *gin.Context) bool {
	if c.GetInt("access_token_id") > 0 && !service.AccessTokenScopeGranted(c.GetStringSlice("access_token_scopes"), service.AccessTokenScopeOf(authz.ChannelOperate)) {
		return false
	}
	return authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelOperate)
}

func SaveBalanceMonitor(c *gin.Context) {
	var input service.MonitorInput
	var id int
	if c.Param("id") != "" {
		id, _ = strconv.Atoi(c.Param("id"))
		if id <= 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10), &input) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	input.DisallowBindings = !canOperateMonitorChannels(c)
	row, err := service.SaveBalanceMonitor(c.Request.Context(), id, input)
	if err != nil {
		monitorError(c, err)
		return
	}
	recordManageAudit(c, "balance_monitor.save", map[string]any{"id": row.Id, "channel_ids": row.ChannelIDs})
	common.ApiSuccess(c, row)
}

func DeleteBalanceMonitor(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	if id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.DeleteBalanceMonitor(c.Request.Context(), id); err != nil {
		monitorError(c, err)
		return
	}
	recordManageAudit(c, "balance_monitor.delete", map[string]any{"id": id})
	common.ApiSuccess(c, nil)
}

func CheckBalanceMonitor(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	if id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	ctx := c.Request.Context()
	row, err := model.GetBalanceMonitor(ctx, id)
	if err != nil {
		monitorError(c, err)
		return
	}
	testMail := c.Param("action") == "test-email"
	if !testMail && c.Param("action") != "check" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !testMail && len(row.ChannelIDs) > 0 && !canOperateMonitorChannels(c) {
		monitorError(c, service.ErrMonitorOperate)
		return
	}
	status, err := service.RunBalanceMonitor(ctx, row, testMail)
	if err != nil {
		monitorError(c, err)
		return
	}
	recordManageAudit(c, "balance_monitor."+c.Param("action"), map[string]any{"id": id, "status": status})
	common.ApiSuccess(c, gin.H{"account": row, "status": status})
}
