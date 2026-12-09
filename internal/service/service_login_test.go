package service

import (
	"context"
	"testing"

	"github.com/streasure/loginserver/internal/config"
)

// TestValidateLoginTokenWithIP_BlockedIPShortCircuits 封禁 IP 在 token 校验前短路：
// 返回 (false, nil) 且不触 Redis——测试环境无 Redis，若落到 tokenValid 必返回非 nil
// err（fail-closed），故 err==nil 同时证明「先查 IP」的顺序与短路语义。
// ACL 依赖经构造注入（NewLoginService），配置经 config.Set 登记后由 Get 取用。
func TestValidateLoginTokenWithIP_BlockedIPShortCircuits(t *testing.T) {
	store := newFakeAclStore()
	store.addBlack("2.2.2.2")
	acl := newTestAclService()
	loadTestData(acl, store)

	config.Set(&config.Config{})
	login := NewLoginService(acl)

	valid, err := login.ValidateLoginTokenWithIP(context.Background(), "acc-1", "tok", "2.2.2.2")
	if err != nil {
		t.Fatalf("blocked ip should short-circuit with nil err (no redis touch), got %v", err)
	}
	if valid {
		t.Fatal("blacklisted ip must be invalid")
	}
}

// TestGetServiceReturnsRegisteredInstance New 构造即登记默认实例、Get 取回
// 同一实例——HTTP handler 跨包取用的契约（登记缺失 = 运行期 nil 解引用）。
func TestGetServiceReturnsRegisteredInstance(t *testing.T) {
	config.Set(&config.Config{})
	acl := NewAclService()
	if got := GetAclService(); got != acl {
		t.Fatalf("GetAclService=%p, want the instance built by NewAclService %p", got, acl)
	}
	login := NewLoginService(acl)
	if got := GetLoginService(); got != login {
		t.Fatalf("GetLoginService=%p, want the instance built by NewLoginService %p", got, login)
	}
}
