package dmodel

import (
	"context"
	"time"

	"github.com/streasure/loginserver/internal/errcode"
	"github.com/streasure/util/ugorm/dao"
)

// bannedRoleDAO 封禁角色表 DAO（BaseDao 零可变状态，单例并发安全）
var bannedRoleDAO = dao.NewBaseDao[BannedRole]("banned_role")

// BannedRole 封禁角色（表 banned_role），roleID 为登录 accountId
type BannedRole struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	RoleID    string    `gorm:"column:role_id;size:64" json:"roleId"`
	Reason    string    `gorm:"column:reason;size:255" json:"reason"`
	Operator  string    `gorm:"column:operator;size:64" json:"operator"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (BannedRole) TableName() string { return "banned_role" }

// AddBannedRole 新增封禁角色（按 role_id 唯一键 upsert，重复封禁更新原因与操作者）
func AddBannedRole(ctx context.Context, roleID, reason, operator string) error {
	if roleID == "" {
		return errcode.ErrInvalidRoleID
	}
	db, err := getDB(ctx)
	if err != nil {
		return err
	}
	_, err = bannedRoleDAO.Upsert(ctx, db, &BannedRole{RoleID: roleID, Reason: reason, Operator: operator},
		[]string{"role_id"}, []string{"reason", "operator"})
	return err
}

// DelBannedRole 解除角色封禁，返回影响行数
func DelBannedRole(ctx context.Context, roleID string) (int64, error) {
	if roleID == "" {
		return 0, errcode.ErrInvalidRoleID
	}
	db, err := getDB(ctx)
	if err != nil {
		return 0, err
	}
	return bannedRoleDAO.Delete(ctx, db, dao.Eq("role_id", roleID))
}

// ListBannedRoles 封禁角色列表（按 id 升序；limit<=0 不限制；管理列表接口与 ACL 快照全量加载共用）
func ListBannedRoles(ctx context.Context, limit int) ([]BannedRole, error) {
	db, err := getDB(ctx)
	if err != nil {
		return nil, err
	}
	return bannedRoleDAO.LoadMulti(ctx, db, listScopes(limit)...)
}
