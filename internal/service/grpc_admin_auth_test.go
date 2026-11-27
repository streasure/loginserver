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

// newTestAdminIntercept 用注入配置构造管理准入拦截器（替代原全局配置读取）
func newTestAdminIntercept(adminIPs []string) grpc.UnaryServerInterceptor {
	return AdminAuthUnaryInterceptor(&config.Config{
		Acl: config.AclConfig{AdminIPs: adminIPs},
	})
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
