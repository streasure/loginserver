package dmodel

import (
	"errors"
	"strings"
	"testing"

	"github.com/streasure/loginserver/internal/errcode"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// dryDB 无网络的 DryRun gorm（SkipInitializeWithVersion 跳版本探测、DisableAutomaticPing
// 免拨号、SkipDefaultTransaction——gorm 的 BeginTransaction 回调不判 DryRun 会直接 Begin 拨号）
func dryDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN:                       "user:pass@tcp(127.0.0.1:1)/db",
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DryRun:                 true,
		SkipDefaultTransaction: true,
		DisableAutomaticPing:   true,
		Logger:                 logger.Discard,
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db
}

// TestNormalizeIP 纯 IP 规范化：等价写法归一到同一唯一键，网段/CIDR 一律拒绝
func TestNormalizeIP(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "ipv4 原样", in: "1.2.3.4", want: "1.2.3.4"},
		{name: "ipv4 带空白", in: "  1.2.3.4 ", want: "1.2.3.4"},
		{name: "ipv6 归一", in: "2001:0db8:0000:0000:0000:0000:0000:0001", want: "2001:db8::1"},
		{name: "ipv6 压缩", in: "::1", want: "::1"},
		{name: "CIDR 拒绝", in: "10.0.0.0/8", wantErr: true},
		{name: "网段前缀拒绝", in: "192.168.1.0/24", wantErr: true},
		{name: "空串拒绝", in: "", wantErr: true},
		{name: "非 IP 拒绝", in: "not-an-ip", wantErr: true},
		{name: "带端口拒绝", in: "1.2.3.4:8080", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := NormalizeIP(c.in)
			if c.wantErr {
				if !errors.Is(err, errcode.ErrInvalidIP) {
					t.Errorf("NormalizeIP(%q) err = %v, want errcode.ErrInvalidIP", c.in, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeIP(%q) err = %v", c.in, err)
			}
			if got != c.want {
				t.Errorf("NormalizeIP(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestNormalizeIPIdempotent 幂等：规范化结果再规范必须不变（否则查询侧与写入侧唯一键会漂移）
func TestNormalizeIPIdempotent(t *testing.T) {
	for _, in := range []string{"1.2.3.4", "  10.0.0.1 ", "::1", "2001:db8::1"} {
		once, err := NormalizeIP(in)
		if err != nil {
			t.Fatalf("NormalizeIP(%q) err = %v", in, err)
		}
		twice, err := NormalizeIP(once)
		if err != nil {
			t.Fatalf("NormalizeIP(%q) 第二次 err = %v", once, err)
		}
		if once != twice {
			t.Errorf("NormalizeIP 不幂等: %q -> %q -> %q", in, once, twice)
		}
	}
}

// TestListScopes 列表 scope：恒 id 升序，limit<=0 不加 Limit（ACL 快照全量加载路径）
func TestListScopes(t *testing.T) {
	if got := listScopes(0); len(got) != 1 {
		t.Errorf("listScopes(0) 个数 = %d, want 1（仅排序，不限条数）", len(got))
	}
	if got := listScopes(-1); len(got) != 1 {
		t.Errorf("listScopes(-1) 个数 = %d, want 1（负数不限条数）", len(got))
	}
	if got := listScopes(10); len(got) != 2 {
		t.Errorf("listScopes(10) 个数 = %d, want 2（排序 + Limit）", len(got))
	}
}

// TestListScopesSQL scope 实际作用于 gorm：拼出 id ASC + LIMIT（DryRun 断言，无需真库）
func TestListScopesSQL(t *testing.T) {
	// 经 dao.Query 逃生舱走与生产一致的路径（表名绑定 + scopes 套用）
	q, err := whitelistDAO.Query(t.Context(), dryDB(t), listScopes(5)...)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	var rows []WhitelistIP
	res := q.Find(&rows)
	if res.Error != nil {
		t.Fatalf("Find: %v", res.Error)
	}
	sql := res.Statement.SQL.String()
	for _, want := range []string{"FROM `whitelist_ip`", "ORDER BY id ASC", "LIMIT 5"} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL 缺 %q: %s", want, sql)
		}
	}

	// limit<=0 不生成 LIMIT（ACL 快照全量加载）
	q2, err := whitelistDAO.Query(t.Context(), dryDB(t), listScopes(0)...)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	res2 := q2.Find(&rows)
	if strings.Contains(res2.Statement.SQL.String(), "LIMIT") {
		t.Errorf("limit<=0 不应生成 LIMIT: %s", res2.Statement.SQL.String())
	}
}

// TestDAOInstances 表名绑定与生产一致（防 dao 单例表名笔误）
func TestDAOInstances(t *testing.T) {
	cases := []struct {
		dao  interface{ TableName() string }
		want string
	}{
		{whitelistDAO, "whitelist_ip"},
		{blacklistDAO, "blacklist_ip"},
		{bannedRoleDAO, "banned_role"},
		{serverInfoDAO, "server_info"},
	}
	for _, c := range cases {
		if got := c.dao.TableName(); got != c.want {
			t.Errorf("TableName() = %q, want %q", got, c.want)
		}
	}
}
