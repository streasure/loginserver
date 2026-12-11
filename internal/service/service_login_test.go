package service

import (
	"context"
	"testing"

	"github.com/streasure/loginserver/internal/config"
)

// TestValidateLoginTokenWithIP_BlockedIPShortCircuits 封禁 IP 在 token 校验前短路：
// 返回 (false, nil) 且不触 Redis——测试环境无 Redis，若落到 tokenValid 必返回非 nil
// err（fail-closed），故 err==nil 同时证明「先查 IP」的顺序与短路语义。
// ACL 依赖经字段注入，配置经 config.Set 登记后由 Get 取用。
func TestValidateLoginTokenWithIP_BlockedIPShortCircuits(t *testing.T) {
	store := newFakeAclStore()
	store.addBlack("2.2.2.2")
	acl := newTestAclService()
	loadTestData(acl, store)

	config.Set(&config.Config{})
	login := &LoginService{acl: acl}

	valid, err := login.ValidateLoginTokenWithIP(context.Background(), "acc-1", "tok", "2.2.2.2")
	if err != nil {
		t.Fatalf("blocked ip should short-circuit with nil err (no redis touch), got %v", err)
	}
	if valid {
		t.Fatal("blacklisted ip must be invalid")
	}
}

// TestGetServiceReturnsRegisteredInstance 单例恒定：Get 返回同一实例且非 nil
// （HTTP handler 跨包取用的契约）。
func TestGetServiceReturnsRegisteredInstance(t *testing.T) {
	config.Set(&config.Config{})
	if GetAclService() == nil {
		t.Fatal("GetAclService must never return nil")
	}
	if a, b := GetLoginService(), GetLoginService(); a == nil || a != b {
		t.Fatalf("GetLoginService must return the same non-nil instance, got %p / %p", a, b)
	}
}
