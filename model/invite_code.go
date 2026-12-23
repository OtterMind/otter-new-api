package model

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	sqlitedriver "github.com/glebarez/go-sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrInvalidInviteCode   = errors.New("invalid or unavailable invitation code")
	ErrDuplicateInviteCode = errors.New("invitation code already exists")
)

type InviteCode struct {
	Id          int    `json:"id"`
	Code        string `json:"code" gorm:"type:varchar(64);uniqueIndex;not null"`
	Name        string `json:"name" gorm:"type:varchar(64);index"`
	Group       string `json:"group" gorm:"type:varchar(64);not null;index"`
	Status      int    `json:"status" gorm:"type:int;default:1;index"`
	MaxUses     int    `json:"max_uses" gorm:"type:int;default:0"`
	UsedCount   int    `json:"used_count" gorm:"type:int;default:0"`
	ExpiredTime int64  `json:"expired_time" gorm:"type:bigint;default:0"`
	CreatedBy   int    `json:"created_by" gorm:"type:int;default:0"`
	CreatedTime int64  `json:"created_time" gorm:"type:bigint"`
	UpdatedTime int64  `json:"updated_time" gorm:"type:bigint"`
}

func IsInviteCodeGroupValid(group string) bool {
	group = strings.TrimSpace(group)
	if group == "" || group == "auto" || len(group) > 64 {
		return false
	}
	return ratio_setting.ContainsGroupRatio(group)
}

// Production dialects wrap driver errors to keep SQL and values private.
func inviteCodeWriteError(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*mysql.MySQLError](err); ok && e.Number == 1062 {
		return ErrDuplicateInviteCode
	}
	if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "23505" {
		return ErrDuplicateInviteCode
	}
	if e, ok := errors.AsType[*sqlitedriver.Error](err); ok && e.Code() == 2067 {
		return ErrDuplicateInviteCode
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ErrDuplicateInviteCode
	}
	return err
}

func SearchInviteCodes(keyword string, group string, status string, startIdx int, num int) ([]*InviteCode, int64, error) {
	var codes []*InviteCode
	var total int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&InviteCode{})

		keyword = strings.TrimSpace(keyword)
		if keyword != "" {
			escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(keyword))
			pattern := "%" + escaped + "%"
			if id, err := strconv.Atoi(keyword); err == nil {
				query = query.Where("id = ? OR LOWER(code) LIKE ? ESCAPE '!' OR LOWER(name) LIKE ? ESCAPE '!'", id, pattern, pattern)
			} else {
				query = query.Where("LOWER(code) LIKE ? ESCAPE '!' OR LOWER(name) LIKE ? ESCAPE '!'", pattern, pattern)
			}
		}

		group = strings.TrimSpace(group)
		if group != "" {
			query = query.Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group})
		}

		status = strings.TrimSpace(status)
		if status != "" {
			now := common.GetTimestamp()
			switch status {
			case "expired":
				query = query.Where(
					"status = ? AND expired_time != 0 AND expired_time <= ?",
					common.InviteCodeStatusEnabled,
					now,
				)
			case "exhausted":
				query = query.Where(
					"status = ? AND (expired_time = 0 OR expired_time > ?) AND max_uses > 0 AND used_count >= max_uses",
					common.InviteCodeStatusEnabled, now,
				)
			case strconv.Itoa(common.InviteCodeStatusEnabled):
				query = query.Where(
					"status = ? AND (expired_time = 0 OR expired_time > ?) AND (max_uses = 0 OR used_count < max_uses)",
					common.InviteCodeStatusEnabled,
					now,
				)
			case strconv.Itoa(common.InviteCodeStatusDisabled):
				query = query.Where("status = ?", common.InviteCodeStatusDisabled)
			}
		}

		if err := query.Count(&total).Error; err != nil {
			return err
		}
		return query.Order("id desc").Limit(num).Offset(startIdx).Find(&codes).Error
	})
	if err != nil {
		return nil, 0, err
	}
	return codes, total, nil
}

func GetInviteCodeById(id int) (*InviteCode, error) {
	if id <= 0 {
		return nil, common.NewMessage("ID is empty")
	}
	var code InviteCode
	if err := DB.First(&code, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &code, nil
}

func CreateInviteCodes(codes []*InviteCode) error {
	now := common.GetTimestamp()
	for _, code := range codes {
		code.CreatedTime, code.UpdatedTime = now, now
	}
	return inviteCodeWriteError(DB.Create(&codes).Error)
}

// Edit only the requested fields, validating limits against the locked count.
func UpdateInviteCode(changes InviteCode, statusOnly bool) (*InviteCode, error) {
	var current InviteCode
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&current, changes.Id).Error; err != nil {
			return err
		}
		fields := []string{"updated_time"}
		current.UpdatedTime = common.GetTimestamp()
		if changes.Status != 0 {
			current.Status = changes.Status
			fields = append(fields, "status")
		}
		if !statusOnly {
			if changes.MaxUses > 0 && changes.MaxUses < current.UsedCount {
				return common.NewMessage("Maximum uses cannot be less than used count")
			}
			if changes.ExpiredTime != current.ExpiredTime && changes.ExpiredTime != 0 && changes.ExpiredTime <= current.UpdatedTime {
				return common.NewMessage("Expiration time cannot be earlier than current time")
			}
			if changes.Code != "" {
				current.Code = changes.Code
				fields = append(fields, "code")
			}
			current.Name, current.Group = changes.Name, changes.Group
			current.MaxUses, current.ExpiredTime = changes.MaxUses, changes.ExpiredTime
			fields = append(fields, "name", "group", "max_uses", "expired_time")
		}
		return tx.Model(&current).Select(fields).Updates(&current).Error
	})
	return &current, inviteCodeWriteError(err)
}

func DeleteInviteCodeById(id int) error {
	if id <= 0 {
		return common.NewMessage("ID is empty")
	}
	res := DB.Delete(&InviteCode{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func BatchDeleteInviteCodes(ids []int) (int64, error) {
	if len(ids) == 0 || len(ids) > 1000 {
		return 0, errors.New("select between 1 and 1000 invitation codes")
	}
	for _, id := range ids {
		if id <= 0 {
			return 0, errors.New("invitation code IDs must be positive")
		}
	}
	res := DB.Where("id IN ?", ids).Delete(&InviteCode{})
	return res.RowsAffected, res.Error
}

// Write first so SQLite does not have to upgrade a read snapshot to a
// writer. The caller rolls back the claim if assigning the group fails.
func ClaimInviteCodeWithTx(tx *gorm.DB, code string) (*InviteCode, error) {
	now := common.GetTimestamp()
	res := tx.Model(&InviteCode{}).
		Where("code = ? AND status = ? AND (expired_time = 0 OR expired_time > ?) AND (max_uses = 0 OR used_count < max_uses)",
			code, common.InviteCodeStatusEnabled, now).
		Updates(map[string]any{
			"used_count":   gorm.Expr("used_count + ?", 1),
			"updated_time": now,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		return nil, ErrInvalidInviteCode
	}
	var invite InviteCode
	if err := tx.Where("code = ?", code).First(&invite).Error; err != nil {
		return nil, err
	}
	// The update may have waited for another registration to release its lock.
	if (invite.ExpiredTime != 0 && invite.ExpiredTime <= common.GetTimestamp()) || !IsInviteCodeGroupValid(invite.Group) {
		return nil, ErrInvalidInviteCode
	}
	return &invite, nil
}

// ApplyInviteCode assigns a registration group to an existing default account.
func ApplyInviteCode(userID int, code string) (*InviteCode, error) {
	var claimed *InviteCode
	err := DB.Transaction(func(tx *gorm.DB) error {
		invite, err := ClaimInviteCodeWithTx(tx, code)
		if err != nil {
			return err
		}
		if invite.Group == "default" {
			return ErrInvalidInviteCode
		}

		// Different codes can race for one account. Compare the locked group
		// in Go because database collations may fold distinct group names.
		var user User
		err = lockForUpdate(tx).Select("id", "group").
			Where("id = ? AND role = ? AND status = ?", userID, common.RoleCommonUser, common.UserStatusEnabled).
			First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInvalidInviteCode
		}
		if err != nil {
			return err
		}
		if user.Group != "default" {
			return ErrInvalidInviteCode
		}
		claimed = invite
		return tx.Model(&user).Update("group", invite.Group).Error
	})
	if err != nil {
		return nil, err
	}
	if err := RefreshUserGroupCache(userID); err != nil {
		common.SysError(common.LogText("Failed to refresh group cache after invitation for user %d: %v", userID, err))
	}
	return claimed, nil
}
