package service

import (
	"context"
	"net"
	"net/netip"

	"github.com/streasure/loginserver/internal/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// grpcHealthMethods 健康检查方法（服务发现/探活路径，免管理鉴权）
var openMethods = map[string]struct{}{
	"/loginserver.LoginService/ValidateLoginToken":       {}, // 登录公开路径，由 loginToken 本身鉴权
	"/loginserver.LoginService/BatchValidateLoginTokens": {},
	"/grpc.health.v1.Health/Check":                       {},
	"/grpc.health.v1.Health/Watch":                       {},
}

// AdminAuthUnaryInterceptor 管理类 RPC 准入拦截器：非开放方法的对端 IP 必须命中
// 配置 acl.adminIPs 白名单（精确 IP 或 CIDR 网段）。无对端信息/白名单为空/未命中
// 一律拒绝（fail-closed）。配置请求期经 config.Get() 取用（热更换指针即生效，
// 不得在工厂期捕获 cfg——那会让热更后的 adminIPs 对 gRPC 侧失效）；
// 经 ugrpc.WithGrpcOptions(grpc.ChainUnaryInterceptor(...)) 注入，不改 util。
func AdminAuthUnaryInterceptor() grpc.UnaryServerInterceptor {
	return func(
		ctx context.Context,
		req any,
		info *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (any, error) {
		if _, open := openMethods[info.FullMethod]; open {
			return handler(ctx, req)
		}
		ip, ok := peerIP(ctx)
		if !ok || !config.Get().Acl.AdminIPAllowed(ip) {
			return nil, status.Error(codes.PermissionDenied, "source ip not allowed")
		}
		return handler(ctx, req)
	}
}

// peerIP 提取 gRPC 对端 IP（peer.Addr 形如 "ip:port"）；解析失败返回 false。
func peerIP(ctx context.Context) (netip.Addr, bool) {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return netip.Addr{}, false
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	return ip, err == nil
}
