package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const maxCredentialPoolActionBodyBytes = 4096

func requireRootBrowserSession(c *gin.Context) (service.AuthIdentity, bool) {
	if c.GetBool("use_access_token") {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    "AUTH_SESSION_REQUIRED",
			"message": "a dashboard login session is required",
		})
		return service.AuthIdentity{}, false
	}
	identity, ok := requireBrowserSession(c)
	if !ok {
		return service.AuthIdentity{}, false
	}
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized"), gin.H{"code": "AUTH_FORBIDDEN"})
		return service.AuthIdentity{}, false
	}
	return identity, true
}

func setCredentialPoolNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
}

// GetCredentialPools returns a read-only, secret-free view of credential pools
// for authenticated root dashboard sessions.
func GetCredentialPools(c *gin.Context) {
	setCredentialPoolNoStore(c)
	if _, ok := requireRootBrowserSession(c); !ok {
		return
	}
	status, err := service.GetCredentialPoolWebStatus(service.DefaultSecretResolver())
	if err != nil {
		writeCredentialPoolWebError(c, http.StatusInternalServerError, "POOL_UNAVAILABLE", "Failed to load credentials")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    status,
	})
}

// ManageCredentialPoolAction executes an operator-confirmed credential pool
// lifecycle action bound to a single-use step-up verification proof.
func ManageCredentialPoolAction(c *gin.Context) {
	setCredentialPoolNoStore(c)
	identity, ok := requireRootBrowserSession(c)
	if !ok {
		return
	}
	if c.Request == nil || c.Request.Body == nil {
		writeCredentialPoolWebError(c, http.StatusBadRequest, "POOL_INVALID", "Invalid parameters")
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, maxCredentialPoolActionBodyBytes+1))
	if err != nil || len(rawBody) == 0 || len(rawBody) > maxCredentialPoolActionBodyBytes {
		writeCredentialPoolWebError(c, http.StatusBadRequest, "POOL_INVALID", "Invalid parameters")
		return
	}
	req, err := service.ParseCredentialPoolActionPayload(rawBody)
	if err != nil {
		writeCredentialPoolWebError(c, http.StatusBadRequest, "POOL_INVALID", "Invalid parameters")
		return
	}
	proofContext, err := common.Marshal(req)
	if err != nil {
		writeCredentialPoolWebError(c, http.StatusBadRequest, "POOL_INVALID", "Invalid parameters")
		return
	}
	authorization := middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope:   service.VerificationScopeCredentialPoolManage,
		Context: proofContext,
	})
	if authorization == nil {
		return
	}
	if authorization.AuthSessionIdentity != identity {
		writeCredentialPoolWebError(c, http.StatusForbidden, "POOL_INVALID", "Unauthorized")
		return
	}

	res, err := service.ExecuteCredentialPoolWebAction(req, service.DefaultSecretResolver())

	auditParams := map[string]any{
		"action":            req.Action,
		"pool_id":           req.PoolID,
		"slot_id":           req.SlotID,
		"version_id":        req.VersionID,
		"expected_revision": req.ExpectedRevision,
		"proof_method":      authorization.Method,
	}
	if req.Action == service.CredentialPoolWebActionWeight {
		auditParams["weight"] = req.Weight
	}
	if err != nil {
		status, code, messageKey := mapCredentialPoolWebHTTPError(err)
		auditParams["code"] = code
		auditParams["success"] = false
		writeCredentialPoolWebError(c, status, code, messageKey)
		recordCredentialPoolWebAudit(c, status, false, auditParams)
		return
	}
	auditParams["success"] = true
	if res != nil {
		auditParams["new_revision"] = res.NewRevision
		if res.NewVersionID > 0 {
			auditParams["new_version_id"] = res.NewVersionID
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
	recordCredentialPoolWebAudit(c, http.StatusOK, true, auditParams)
}

func mapCredentialPoolWebHTTPError(err error) (int, string, string) {
	switch {
	case errors.Is(err, service.ErrCredentialPoolWebConflict):
		return http.StatusConflict, "POOL_CONFLICT", "State changed"
	case errors.Is(err, service.ErrCredentialPoolWebBlocked):
		return http.StatusConflict, "POOL_BLOCKED", "Operation failed"
	case errors.Is(err, service.ErrCredentialPoolWebUnavailable):
		return http.StatusServiceUnavailable, "POOL_UNAVAILABLE", "Not available"
	case errors.Is(err, service.ErrCredentialPoolWebInvalid):
		return http.StatusBadRequest, "POOL_INVALID", "Invalid parameters"
	default:
		return http.StatusInternalServerError, "POOL_UNAVAILABLE", "Operation failed"
	}
}

func writeCredentialPoolWebError(c *gin.Context, status int, code, messageKey string) {
	common.ApiErrorStatus(c, status, common.NewMessage(messageKey), gin.H{"code": code})
}

func recordCredentialPoolWebAudit(c *gin.Context, status int, success bool, params map[string]any) {
	route := c.FullPath()
	if route == "" {
		route = "/api/credential-pools/action"
	}
	auditInfo := &model.AuditRequestInfo{
		Method:  c.Request.Method,
		Route:   route,
		Path:    "[redacted]",
		Status:  status,
		Success: success,
	}
	model.RecordOperationAuditLog(
		c.GetInt("id"),
		c.GetInt("role"),
		auditContentEN("credential_pool.manage", params),
		c.ClientIP(),
		"credential_pool.manage",
		params,
		auditOperatorInfo(c),
		auditInfo,
		c,
	)
	markAuditLogged(c)
}
