package dmodel

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/streasure/loginserver/internal/errcode"
	"github.com/streasure/util/ugorm/dao"
)

// 包级 DAO：BaseDao 零可变状态，单例并发安全（表名绑定见各 TableName）。
var (
	whitelistDAO = dao.NewBaseDao[WhitelistIP]("whitelist_ip")
	blacklistDAO = dao.NewBaseDao[BlacklistIP]("blacklist_ip")
)

// WhitelistIP 白名单 IP（表 whitelist_ip）
type WhitelistIP struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	IP        string    `gorm:"column:ip;size:45" json:"ip"`
	Remark    string    `gorm:"column:remark;size:255" json:"remark"`
	Operator  string    `gorm:"column:operator;size:64" json:"operator"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (WhitelistIP) TableName() string { return "whitelist_ip" }

// BlacklistIP 黑名单 IP（表 blacklist_ip）
type BlacklistIP struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	IP        string    `gorm:"column:ip;size:45" json:"ip"`
	Remark    string    `gorm:"column:remark;size:255" json:"remark"`
	Operator  string    `gorm:"column:operator;size:64" json:"operator"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (BlacklistIP) TableName() string { return "blacklist_ip" }

// NormalizeIP 规范化纯 IP（转 netip 规范字符串，保证查询侧与写入侧同一唯一键，
// 否则按"等价写法"删除会因等值不中而残留）。仅接受纯 IP，网段/CIDR 非法返回 errcode.ErrInvalidIP。
func NormalizeIP(ip string) (string, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", errcode.ErrInvalidIP
	}
	return addr.String(), nil
}

// AddWhitelistIP 新增白名单 IP（按 ip 唯一键 upsert，重复提交更新备注与操作者）
func AddWhitelistIP(ctx context.Context, ip, remark, operator string) error {
	ip, err := NormalizeIP(ip)
	if err != nil {
		return err
	}
	db, err := getDB(ctx)
	if err != nil {
		return err
	}
	_, err = whitelistDAO.Upsert(ctx, db, &WhitelistIP{IP: ip, Remark: remark, Operator: operator},
		[]string{"ip"}, []string{"remark", "operator"})
	return err
}

// DelWhitelistIP 删除白名单 IP，返回影响行数
func DelWhitelistIP(ctx context.Context, ip string) (int64, error) {
	ip, err := NormalizeIP(ip)
	if err != nil {
		return 0, err
	}
	db, err := getDB(ctx)
	if err != nil {
		return 0, err
	}
	return whitelistDAO.Delete(ctx, db, dao.Eq("ip", ip))
}

// AddBlacklistIP 新增黑名单 IP（按 ip 唯一键 upsert，重复提交更新备注与操作者）
func AddBlacklistIP(ctx context.Context, ip, remark, operator string) error {
	ip, err := NormalizeIP(ip)
	if err != nil {
		return err
	}
	db, err := getDB(ctx)
	if err != nil {
		return err
	}
	_, err = blacklistDAO.Upsert(ctx, db, &BlacklistIP{IP: ip, Remark: remark, Operator: operator},
		[]string{"ip"}, []string{"remark", "operator"})
	return err
}

// DelBlacklistIP 删除黑名单 IP，返回影响行数
func DelBlacklistIP(ctx context.Context, ip string) (int64, error) {
	ip, err := NormalizeIP(ip)
	if err != nil {
		return 0, err
	}
	db, err := getDB(ctx)
	if err != nil {
		return 0, err
	}
	return blacklistDAO.Delete(ctx, db, dao.Eq("ip", ip))
}

// ListWhitelistIP 白名单列表（按 id 升序；limit<=0 不限制；管理列表接口与 ACL 快照全量加载共用）
func ListWhitelistIP(ctx context.Context, limit int) ([]WhitelistIP, error) {
	db, err := getDB(ctx)
	if err != nil {
		return nil, err
	}
	return whitelistDAO.LoadMulti(ctx, db, listScopes(limit)...)
}

// ListBlacklistIP 黑名单列表（按 id 升序；limit<=0 不限制）
func ListBlacklistIP(ctx context.Context, limit int) ([]BlacklistIP, error) {
	db, err := getDB(ctx)
	if err != nil {
		return nil, err
	}
	return blacklistDAO.LoadMulti(ctx, db, listScopes(limit)...)
}
