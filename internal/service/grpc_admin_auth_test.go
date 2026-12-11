package service

import (
	"context"
	"net"
	"testing"

	"github.com/streasure/loginserver/internal/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/peer"
)

// peerCtx 构造携带指定对端 IP 的 gRPC 上下文（peer.Addr 形如 "ip:port"）。
func peerCtx(ip string) context.Context {
	return peer.NewContext(context.Background(), &peer.Peer{
		Addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: 4321},
	})
}

// newTestAdminIntercept 登记配置后构造管理准入拦截器（配置经 config.Get 全局取用）
func newTestAdminIntercept(adminIPs []string) grpc.UnaryServerInterceptor {
	config.Set(&config.Config{
		Acl: config.AclConfig{AdminIPs: adminIPs},
	})
	return AdminAuthUnaryInterceptor()
}

func TestAdminAuthUnaryInterceptor(t *testing.T) {
	intercept := newTestAdminIntercept([]string{"127.0.0.1", "10.20.30.40"})

	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }
	info := &grpc.UnaryServerInfo{FullMethod: "/loginserver.LoginService/AddBlacklistIP"}

	// 无对端信息 → 拒绝
	if _, err := intercept(context.Background(), nil, info, handler); err == nil {
		t.Error("missing peer info should be rejected")
	}

	// 白名单外对端 → 拒绝
	if _, err := intercept(peerCtx("203.0.113.9"), nil, info, handler); err == nil {
		t.Error("non-allowlisted peer should be rejected")
	}

	// 精确 IP 命中 → 放行；同网段非精确对端 → 拒绝（CIDR 不再是合法条目）
	for _, ip := range []string{"127.0.0.1", "10.20.30.40"} {
		v, err := intercept(peerCtx(ip), nil, info, handler)
		if err != nil || v != "ok" {
			t.Errorf("allowlisted peer %s: v=%v err=%v", ip, v, err)
		}
	}
	if _, err := intercept(peerCtx("10.20.30.41"), nil, info, handler); err == nil {
		t.Error("same-subnet non-exact peer should be rejected")
	}

	// 开放方法（登录校验/健康检查）无对端信息也放行
	open := &grpc.UnaryServerInfo{FullMethod: "/loginserver.LoginService/ValidateLoginToken"}
	if _, err := intercept(context.Background(), nil, open, handler); err != nil {
		t.Errorf("open method should pass without peer info: %v", err)
	}
}

// TestAdminAuthEmptyAllowlistFailClosed 白名单为空时一律拒绝（fail-closed）：
// 即使对端命中环回等常见地址也不得放行。
func TestAdminAuthEmptyAllowlistFailClosed(t *testing.T) {
	intercept := newTestAdminIntercept(nil)

	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }
	info := &grpc.UnaryServerInfo{FullMethod: "/loginserver.LoginService/AddBlacklistIP"}

	if _, err := intercept(peerCtx("127.0.0.1"), nil, info, handler); err == nil {
		t.Error("empty allowlist must reject loopback peer")
	}
}

// TestAdminAuthSeesConfigSwap 拦截器构造后配置热更换指针（config.Set），
// 判定须按新配置执行——工厂期捕获 cfg 会让热更后的 adminIPs 对 gRPC 侧失效
// （README 承诺 adminIPs 即时生效）。
func TestAdminAuthSeesConfigSwap(t *testing.T) {
	intercept := newTestAdminIntercept([]string{"127.0.0.1"})

	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }
	info := &grpc.UnaryServerInfo{FullMethod: "/loginserver.LoginService/AddBlacklistIP"}

	// 热更放行：白名单改为另一网段 → 原放行对端变拒绝、新网段对端变放行
	config.Set(&config.Config{Acl: config.AclConfig{AdminIPs: []string{"10.0.0.0/8"}}})
	if _, err := intercept(peerCtx("127.0.0.1"), nil, info, handler); err == nil {
		t.Error("peer dropped from swapped-in allowlist must be rejected")
	}
	if _, err := intercept(peerCtx("10.1.2.3"), nil, info, handler); err != nil {
		t.Errorf("peer inside swapped-in cidr must pass: %v", err)
	}
}
