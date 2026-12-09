// Package dmodel MySQL 数据访问层（gorm），表结构见 sql/create_tables.sql。
// 业务层经此读写白/黑名单、封禁角色与服务器列表，不直接接触 gorm。
package dmodel

import (
	"context"

	"github.com/streasure/util/ugorm"
	"github.com/streasure/util/ugorm/dao"
	"gorm.io/gorm"
)

// dbKey 业务库在 loginserver.yaml db.configs 下的键名
const dbKey = "logindb"

func getDB(ctx context.Context) (*gorm.DB, error) {
	return ugorm.GetDbContext(ctx, dbKey)
}

// listScopes 列表通用排序/分页 scope（id 升序；limit<=0 不加 Limit）
func listScopes(limit int) []dao.Scope {
	scopes := []dao.Scope{dao.Order("id ASC")}
	if limit > 0 {
		scopes = append(scopes, dao.Limit(limit))
	}
	return scopes
}
