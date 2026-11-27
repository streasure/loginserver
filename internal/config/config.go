package config

import (
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/streasure/protocol/enums"
	"github.com/streasure/util/uconfig"
	"github.com/streasure/util/udiscovery"
	"github.com/streasure/util/uetcd"
	"github.com/streasure/util/ugorm"
	"github.com/streasure/util/uload"
	"github.com/streasure/util/uperf"
	"github.com/streasure/util/uredis"
)

type Config struct {
	Belong     string `validate:"required"`
	ServerType string `validate:"required"`
	Zone       string `validate:"required"`
	ServerId   string `validate:"required"`
	Ports      Ports  `validate:"required"`
	// Redis redis 段完整配置（连接池/超时 + 实例连接信息），校验在 uredis.Config.Validate；
	// 组件由 uredis.Init(conf.Redis) 一行创建并注册全局。
	Redis  uredis.Config  `yaml:"redis" validate:"required"`
	Etcd   uetcd.EtcdInfo `validate:"required"`
	Limits LimitInfo      `validate:"required"`
	Perf   uperf.Config   `validate:"required"`
	Load   uload.Config   `yaml:"load"` // 自适应准入控制（整机 CPU/内存边界），经 LoadComponent 接入 + WithPreMiddleware 注入，全 0 边界时惰性不生效
	Db     ugorm.Config   `yaml:"db"`   // 业务库（白/黑名单、封禁角色、服务器列表），yaml 形态对齐 ugorm.Config
	Acl    AclConfig      `yaml:"acl"`  // 黑白名单/封禁检测的缓存与管理接口配置
	Sgate  SgateConfig    `yaml:"sgate"`

	// ServiceKey 业务键前缀（gin 组件名 + redis key 前缀）：{belong}/{serverType}:{zone}，
	// serverType 取 yaml 自由串，非 etcd 服务 ID
	ServiceKey string
	// LoginServerKey 自身 etcd 服务 ID（udiscovery.JoinServiceID 约定，供 etcd 注册/自发现）
	LoginServerKey string
}

// Uetcd 返回 etcd 连接配置（注册与发现组件共用；LeaseTTL 属注册配置，不在此转换）。
func (c *Config) Uetcd() uetcd.Config {
	return uetcd.Config{
		Endpoints:     c.Etcd.Endpoints,
		ServicePrefix: c.Etcd.ServicePrefix,
	}
}

// SgateConfig loginserver → sgate 的 Kick 联动配置（单向 Kick 模型）
type SgateConfig struct {
	// InternalToken Kick RPC 客户端携带的 token（sgate 侧 kickInternalToken 校验同值）
	InternalToken string `yaml:"internalToken"`
}

type Ports struct {
	HttpAddr        int `validate:"required"`
	GrpcServiceAddr int `validate:"required"`
	PprofPort       int `validate:"required"`
}

type LimitInfo struct {
	LoginTokenExpireSeconds int64  `default:"86400"`
	ValidateTokenCacheTtl   string `default:"1s"`
	// LoginRatePerIP /api/v1/login 单 IP 固定窗口（10s）内允许的请求数，0 = 关闭。
	// 进程内计数且有界（超容量先清过期窗口、仍满整表清零，防随机源 IP 打爆计数表）；
	// 超限回 HTTP 429（code 1008）。压测配置须置 0（压测机单 IP 高频打 login）
	LoginRatePerIP int `yaml:"loginRatePerIP" default:"30"`
}

// AclConfig ACL（黑白名单/封禁角色）与服务器列表配置。
// 白/黑名单/封禁角色走进程内全量快照（启动加载 + 写路径即时应用，无 Redis 依赖）；
// 服务器列表读写 Redis per-key 缓存，cacheTtl 为该缓存的 TTL。
type AclConfig struct {
	CacheTtl time.Duration `yaml:"cacheTtl" default:"5m"`
	// AdminIPs 管理接口来源 IP 白名单（HTTP 管理接口与 gRPC 管理类 RPC 共用，
	// 仅精确 IP，不支持网段）：仅对端地址命中白名单才放行，空 = 拒绝全部
	// （fail-closed，启动校验必填）。来源经 c.ClientIP()（gin，受 trustedProxies
	// 约束）取真实对端，XFF 伪造绕不过。
	AdminIPs []string `yaml:"adminIPs"`
	// TrustedProxies 信任的反代 IP（仅精确 IP，经 ugin.WithTrustedProxies 接入 gin）：
	// 空 = 只信 TCP 对端，防 X-Forwarded-For 伪造；部署在反代/SLB 之后时必须配置
	TrustedProxies []string `yaml:"trustedProxies"`
}

// AdminIPAllowed 判断来源 IP 是否命中管理接口白名单（精确 IP 匹配，
// IPv4-mapped IPv6 先 Unmap 归一）。白名单为空一律 false（fail-closed）。
func (a *AclConfig) AdminIPAllowed(ip netip.Addr) bool {
	if len(a.AdminIPs) == 0 || !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	for _, entry := range a.AdminIPs {
		if addr, err := netip.ParseAddr(entry); err == nil && addr.Unmap() == ip {
			return true
		}
	}
	return false
}

// LoadConfig 加载并校验配置文件，返回配置实例。
// 实例由组合根（cmd/loginserver/main.go）持有并沿构造参数显式下发——
// 包内无全局配置态（原 GetConfig/_defaultConfig 已移除）。
func LoadConfig(configFile ...string) (*Config, error) {
	cfg, err := uconfig.Load[Config](configFile...)
	if err != nil {
		return nil, err
	}
	if err := validate(cfg); err != nil {
		return nil, fmt.Errorf("config validation: %w", err)
	}

	cfg.ServiceKey = cfg.Belong + "/" + cfg.ServerType + ":" + cfg.Zone
	cfg.LoginServerKey = udiscovery.JoinServiceID(cfg.Belong, enums.ServerType_SERVER_TYPE_LOGINSERVER, cfg.Zone)
	return cfg, nil
}

func validate(cfg *Config) error {
	if cfg.Belong == "" {
		return errors.New("belong is required")
	}
	if cfg.ServerType == "" {
		return errors.New("serverType is required")
	}
	if cfg.Zone == "" {
		return errors.New("zone is required")
	}
	if cfg.Ports.HttpAddr <= 0 {
		return errors.New("ports.httpAddr must be positive")
	}
	if cfg.Ports.GrpcServiceAddr < 0 {
		return errors.New("ports.grpcServiceAddr must be non-negative")
	}
	if cfg.Ports.PprofPort <= 0 {
		return errors.New("ports.pprofPort must be positive")
	}
	if cfg.Ports.HttpAddr == cfg.Ports.GrpcServiceAddr {
		return errors.New("ports.httpAddr and ports.grpcServiceAddr must differ")
	}
	if cfg.Ports.HttpAddr == cfg.Ports.PprofPort {
		return errors.New("ports.httpAddr and ports.pprofPort must differ")
	}
	if cfg.Ports.GrpcServiceAddr == cfg.Ports.PprofPort {
		return errors.New("ports.grpcServiceAddr and ports.pprofPort must differ")
	}
	if err := cfg.Redis.Validate(); err != nil {
		return err
	}
	if cfg.Limits.LoginTokenExpireSeconds <= 0 {
		return errors.New("limits.loginTokenExpireSeconds must be positive")
	}
	if err := cfg.Db.Validate(); err != nil {
		return err
	}
	if cfg.Acl.CacheTtl <= 0 {
		return errors.New("acl.cacheTtl must be positive")
	}
	if len(cfg.Acl.AdminIPs) == 0 {
		return errors.New("acl.adminIPs is required (at least one IP, e.g. 127.0.0.1)")
	}
	for _, ip := range cfg.Acl.AdminIPs {
		if _, err := netip.ParseAddr(ip); err != nil {
			return fmt.Errorf("acl.adminIPs %q is not a valid IP", ip)
		}
	}
	// sgate.internalToken 是封禁踢人链路（KickIP/KickAccounts）的内部鉴权凭据：
	// 空值会导致拨号后全部 Kick 被 sgate 拒绝（封禁踢人静默失效），必须启动即失败
	if cfg.Sgate.InternalToken == "" {
		return errors.New("sgate.internalToken is required")
	}
	for _, proxy := range cfg.Acl.TrustedProxies {
		if _, err := netip.ParseAddr(proxy); err != nil {
			return fmt.Errorf("acl.trustedProxies %q is not a valid IP", proxy)
		}
	}
	return nil
}
