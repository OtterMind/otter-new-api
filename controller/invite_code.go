package controller

import (
	"crypto/rand"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	inviteCodeMinLen        = 4
	inviteCodeMaxLen        = 64
	inviteCodeNameMaxLen    = 64
	inviteCodeMaxBatchCount = 100
	inviteCodeGeneratedLen  = 26
	inviteCodeAlphabet      = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type inviteCodeFields struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Group       string `json:"group"`
	MaxUses     int    `json:"max_uses"`
	ExpiredTime int64  `json:"expired_time"`
}

func (fields *inviteCodeFields) normalizeAndValidate() error {
	fields.Name = strings.TrimSpace(fields.Name)
	fields.Group = strings.TrimSpace(fields.Group)
	fields.Code = strings.TrimSpace(fields.Code)
	if utf8.RuneCountInString(fields.Name) > inviteCodeNameMaxLen {
		return common.NewMessage("Invitation code name cannot exceed 64 characters")
	}
	if !model.IsInviteCodeGroupValid(fields.Group) {
		return common.NewMessage("Invalid user group")
	}
	if fields.MaxUses < 0 {
		return common.NewMessage("Maximum uses cannot be negative")
	}
	if fields.MaxUses > math.MaxInt32 {
		return common.NewMessage("Invalid parameters")
	}
	if fields.Code != "" {
		if err := validateInviteCodeString(fields.Code); err != nil {
			return err
		}
		// Keep uniqueness consistent across case-sensitive and insensitive databases.
		fields.Code = strings.ToUpper(fields.Code)
	}
	return nil
}

func validateInviteCodeString(code string) error {
	if len(code) < inviteCodeMinLen || len(code) > inviteCodeMaxLen {
		return common.NewMessage("Invitation code length must be between 4 and 64 characters")
	}
	for i := range len(code) {
		ch := code[i]
		isValid := (ch >= '0' && ch <= '9') ||
			(ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			ch == '-' || ch == '_'
		if !isValid {
			return common.NewMessage("Invitation code can only contain letters, numbers, hyphens, and underscores")
		}
	}
	return nil
}

func ApplyInviteCode(c *gin.Context) {
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	var req struct {
		InviteCode string `json:"invite_code"`
	}
	if c.ContentType() != gin.MIMEJSON || common.DecodeJson(c.Request.Body, &req) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	code := strings.TrimSpace(req.InviteCode)
	if validateInviteCodeString(code) != nil {
		common.ApiErrorT(c, "Invalid or unavailable invitation code")
		return
	}
	invite, err := model.ApplyInviteCode(identity.UserID, strings.ToUpper(code))
	if errors.Is(err, model.ErrInvalidInviteCode) {
		common.ApiErrorT(c, "Invalid or unavailable invitation code")
		return
	}
	if err != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	model.RecordLog(identity.UserID, model.LogTypeSystem, common.NewMessage("Applied invitation code ID {{id}}, joined group {{group}}", map[string]any{
		"id": invite.Id, "group": invite.Group,
	}))
	common.ApiSuccess(c, gin.H{"group": invite.Group})
}

func generateRandomInviteCode() (string, error) {
	maxIdx := big.NewInt(int64(len(inviteCodeAlphabet)))
	var builder strings.Builder
	builder.Grow(inviteCodeGeneratedLen)
	for range inviteCodeGeneratedLen {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		builder.WriteByte(inviteCodeAlphabet[n.Int64()])
	}
	return builder.String(), nil
}

func SearchInviteCodes(c *gin.Context) {
	keyword := c.Query("keyword")
	group := c.Query("group")
	status := c.Query("status")
	pageInfo := common.GetPageQuery(c)
	codes, total, err := model.SearchInviteCodes(keyword, group, status, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(codes)
	common.ApiSuccess(c, pageInfo)
}

func GetInviteCode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	code, err := model.GetInviteCodeById(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Invitation code not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, code)
}

func AddInviteCode(c *gin.Context) {
	var req struct {
		inviteCodeFields
		Count int `json:"count"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	if err := req.normalizeAndValidate(); err != nil {
		common.ApiError(c, err)
		return
	}
	if req.Count == 0 {
		req.Count = 1
	}
	if req.Count < 1 || req.Count > inviteCodeMaxBatchCount {
		common.ApiErrorT(c, "Invitation code count must be between 1 and 100")
		return
	}
	if req.Count > 1 && req.Code != "" {
		common.ApiErrorT(c, "Custom invitation code cannot be used when generating multiple codes")
		return
	}
	if req.ExpiredTime != 0 && req.ExpiredTime <= common.GetTimestamp() {
		common.ApiErrorT(c, "Expiration time cannot be earlier than current time")
		return
	}

	created := make([]*model.InviteCode, 0, req.Count)
	for range req.Count {
		codeValue := req.Code
		if codeValue == "" {
			var err error
			codeValue, err = generateRandomInviteCode()
			if err != nil {
				common.SysError(common.LogText("failed to generate invite code: %s", err.Error()))
				common.ApiErrorT(c, "Failed to create invitation code, please try again later")
				return
			}
		}
		record := &model.InviteCode{
			Code:        codeValue,
			Name:        req.Name,
			Group:       req.Group,
			Status:      common.InviteCodeStatusEnabled,
			MaxUses:     req.MaxUses,
			ExpiredTime: req.ExpiredTime,
			CreatedBy:   c.GetInt("id"),
		}
		created = append(created, record)
	}
	if err := model.CreateInviteCodes(created); err != nil {
		if errors.Is(err, model.ErrDuplicateInviteCode) {
			common.ApiErrorT(c, "Invitation code already exists")
			return
		}
		common.ApiErrorT(c, "Failed to create invitation code, please try again later")
		return
	}

	recordManageAudit(c, "invite_code.create", map[string]any{
		"group":    req.Group,
		"count":    len(created),
		"max_uses": req.MaxUses,
	})
	common.ApiSuccess(c, created)
}

func UpdateInviteCode(c *gin.Context) {
	statusOnly := c.Query("status_only") == "true"
	var req struct {
		inviteCodeFields
		Id     int `json:"id"`
		Status int `json:"status"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.Id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if (statusOnly || req.Status != 0) && req.Status != common.InviteCodeStatusEnabled && req.Status != common.InviteCodeStatusDisabled {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	changes := model.InviteCode{Id: req.Id, Status: req.Status}
	if !statusOnly {
		if err := req.normalizeAndValidate(); err != nil {
			common.ApiError(c, err)
			return
		}
		changes.Code, changes.Name, changes.Group = req.Code, req.Name, req.Group
		changes.MaxUses, changes.ExpiredTime = req.MaxUses, req.ExpiredTime
	}

	existing, err := model.UpdateInviteCode(changes, statusOnly)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Invitation code not found")
			return
		}
		if errors.Is(err, model.ErrDuplicateInviteCode) {
			common.ApiErrorT(c, "Invitation code already exists")
			return
		}
		common.ApiError(c, err)
		return
	}

	recordManageAudit(c, "invite_code.update", map[string]any{
		"id":          existing.Id,
		"group":       existing.Group,
		"status":      existing.Status,
		"status_only": statusOnly,
	})
	common.ApiSuccess(c, gin.H{"id": existing.Id, "status": existing.Status})
}

func DeleteInviteCode(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.DeleteInviteCodeById(id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Invitation code not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "invite_code.delete", map[string]any{"id": id})
	common.ApiSuccess(c, nil)
}

func DeleteInviteCodeBatch(c *gin.Context) {
	var request struct {
		Ids []int `json:"ids"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || len(request.Ids) == 0 || len(request.Ids) > 1000 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	for _, id := range request.Ids {
		if id <= 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	count, err := model.BatchDeleteInviteCodes(request.Ids)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "invite_code.delete_batch", map[string]any{
		"count":                     count,
		"total":                     len(request.Ids),
		"requested_invite_code_ids": request.Ids,
	})
	common.ApiSuccess(c, count)
}
