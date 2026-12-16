package service

import (
	"context"
	"testing"

	"github.com/streasure/loginserver/internal/config"
)

// TestValidateLoginTokenWithIP_BlockedIPShortCircuits 封禁 IP 在 token 校验前短路：
// 返回 (false, nil) 且不触 Redis——测试环境无 Redis，若落到 tokenValid 必返回非 nil
// err（fail-closed），故 err==nil 同时证明「先查 IP」的顺序与短路语义。
// 封禁检测经包级 aclService 单例取用，测试直接给单例快照装数（用后还原）——
// 断言的即生产真实接线；配置经 config.Set 登记后由 Get 取用。
func TestValidateLoginTokenWithIP_BlockedIPShortCircuits(t *testing.T) {
	store := newFakeAclStore()
	store.addBlack("2.2.2.2")
	t.Cleanup(func() { aclService.snap.Store(newAclData()) })
	loadTestData(aclService, store)

	config.Set(&config.Config{})

	valid, err := loginService.ValidateLoginTokenWithIP(context.Background(), "acc-1", "tok", "2.2.2.2")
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

func TestTokenCacheTracksTTL(t *testing.T) {
	s := &LoginService{}
	setTTL := func(ttl string) {
		cfg := &config.Config{}
		cfg.Limits.ValidateTokenCacheTtl = ttl
		config.Set(cfg)
	}

	setTTL("1h")
	first := s.tokenCache()
	if first.cache == nil {
		t.Fatal("first access should initialize the configured cache")
	}
	first.setCachedToken("account", "token")
	setTTL("1h") // 热更发布新配置，但 TTL 未变。
	if got := s.tokenCache(); got != first {
		t.Fatal("unchanged TTL should keep the current cache")
	}

	setTTL("2h")
	next := s.tokenCache()
	if next == first || next.cache == nil {
		t.Fatal("changed TTL should initialize a new cache")
	}
	if _, ok := next.cachedToken("account"); ok {
		t.Fatal("new cache should not retain entries from the old window")
	}

	for _, ttl := range []string{"", "invalid", "0s", "-1s"} {
		setTTL(ttl)
		if disabled := s.tokenCache(); disabled.cache != nil || s.tokenCache() != disabled {
			t.Errorf("TTL %q should keep a stable disabled cache state", ttl)
		}
	}
	setTTL("1h")
	if resumed := s.tokenCache(); resumed.cache == nil || resumed == first {
		t.Fatal("re-enabling caching should initialize a fresh cache")
	}
}
