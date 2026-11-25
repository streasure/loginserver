package service

import (
	"context"
	"testing"
)

// TestValidateLoginTokenWithIP_BlockedIPShortCircuits 封禁 IP 在 token 校验前短路：
// 返回 (false, nil) 且不触 Redis——测试环境无 Redis，若落到 tokenValid 必返回非 nil
// err（fail-closed），故 err==nil 同时证明「先查 IP」的顺序与短路语义。
func TestValidateLoginTokenWithIP_BlockedIPShortCircuits(t *testing.T) {
	// 先消费 GetAclService 的 sync.Once，再换入带黑名单的测试实例
	//（Once 未消费时直赋值会被首次调用覆盖）
	_ = GetAclService()
	old := aclService
	t.Cleanup(func() { aclService = old })

	store := newFakeAclStore()
	store.addBlack("2.2.2.2")
	svc := newTestAclService()
	loadTestData(svc, store)
	aclService = svc

	valid, err := loginService.ValidateLoginTokenWithIP(context.Background(), "acc-1", "tok", "2.2.2.2")
	if err != nil {
		t.Fatalf("blocked ip should short-circuit with nil err (no redis touch), got %v", err)
	}
	if valid {
		t.Fatal("blacklisted ip must be invalid")
	}
}
