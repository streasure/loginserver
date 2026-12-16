package config

import (
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/streasure/protocol/enums"
	"github.com/streasure/util/component"
	"github.com/streasure/util/uconfig"
	"github.com/streasure/util/uconfig/reload"
	"github.com/streasure/util/udiscovery"
	"github.com/streasure/util/uetcd"
	"github.com/streasure/util/ugorm"
	"github.com/streasure/util/uload"
	"github.com/streasure/util/uperf"
	"github.com/streasure/util/uredis"
)

type Config struct {
	Belong     string
	ServerType string
	Zone       string
	ServerId   string
	Ports      Ports
	// Redis redis 段完整配置（连接池/超时 + 实例连接信息），校验在 uredis 组件
	// Init 兜底；组件由 uredis.Init(conf.Redis) 一行创建并注册全局。
	Redis  uredis.Config `yaml:"redis"`
	Etcd   uetcd.EtcdInfo
	Limits LimitInfo
	Perf   uperf.Config
	Load   uload.Config `yaml:"load"` // 自适应准入控制（整机 CPU/内存边界），经 LoadComponent 接入 + WithPreMiddleware 注入，全 0 边界时惰性不生效
	Db     ugorm.Config `yaml:"db"`   // 业务库（白/黑名单、封禁角色、服务器列表），yaml 形态对齐 ugorm.Config
	Acl    AclConfig    `yaml:"acl"`  // 黑白名单/封禁检测的缓存与管理接口配置

}

// ServiceKey 按当前身份计算统一服务键，不在配置快照中存储派生字段。
func (c *Config) ServiceKey() string {
	return udiscovery.JoinServiceID(c.Belong, enums.ServerType_SERVER_TYPE_LOGINSERVER, c.Zone)
}

// Uetcd 返回 etcd 连接配置（注册与发现组件共用；LeaseTTL 属注册配置，不在此转换）。
func (c *Config) Uetcd() uetcd.Config {
	return uetcd.Config{
		Endpoints:     c.Etcd.Endpoints,
		ServicePrefix: c.Etcd.ServicePrefix,
	}
}

type Ports struct {
	HttpAddr        int
	GrpcServiceAddr int
	PprofPort       int
}

type LimitInfo struct {
	LoginTokenExpireSeconds int64  `default:"86400"`
	ValidateTokenCacheTtl   string `default:"1s"`
	// LoginRatePerIP /api/v1/login 单 IP 固定窗口（10s）内允许的请求数，0 = 关闭。
	// 进程内计数且有界（超容量先清过期窗口、仍满整表清零，防随机源 IP 打爆计数表）；
	// 超限回 HTTP 429（code 1008）。压测配置须置 0（压测机单 IP 高频打 login）
	LoginRatePerIP int `yaml:"loginRatePerIP" default:"30"`
}

// AclConfig ACL（黑白名单/封禁角色）与管理接口准入配置。
// 白/黑名单/封禁角色走进程内全量快照（启动加载 + 写路径即时应用，无 Redis 依赖）。
type AclConfig struct {
	// AdminIPs 管理接口来源 IP 白名单（HTTP 管理接口与 gRPC 管理类 RPC 共用）：
	// 条目支持精确 IP 或 CIDR 网段（如 "192.168.1.0/24"，主机位自动归一），
	// 仅来源命中条目才放行，空 = 拒绝全部（fail-closed）。来源经 c.ClientIP()
	// （gin，固定只信 TCP 对端）取真实对端，X-Forwarded-For 伪造绕不过。
	AdminIPs []string `yaml:"adminIPs"`
}

// AdminIPAllowed 判断来源 IP 是否命中管理接口白名单：条目为精确 IP 或 CIDR
// 网段（前缀主机位自动归一，"192.168.1.1/24" 等价 "192.168.1.0/24"）；
// IPv4-mapped IPv6 先 Unmap 归一。非法条目解析失败不命中（fail-closed），
// 白名单为空一律 false（fail-closed）。
func (a *AclConfig) AdminIPAllowed(ip netip.Addr) bool {
	if len(a.AdminIPs) == 0 || !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	for _, entry := range a.AdminIPs {
		if addr, err := netip.ParseAddr(entry); err == nil {
			if addr.Unmap() == ip {
				return true
			}
			continue
		}
		if p, err := netip.ParsePrefix(entry); err == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

// defaultConfig 保存启动时加载或热更放行的配置，供消费方经 Get 取用。
var defaultConfig atomic.Pointer[Config]
var reloaderMu sync.Mutex
var reloader *reload.Reloader[Config]

// Get 返回已登记的全局配置。LoadConfig 未调用即 panic（fail-fast）——
// 装配顺序错误在首个取用点立即暴露，而不是留一个 nil 解引用在深处。
func Get() *Config {
	cfg := defaultConfig.Load()
	if cfg == nil {
		panic("config: Get called before LoadConfig")
	}
	return cfg
}

// Set 发布全局配置，由启动加载和热更调用。发布后不得修改配置实例。
func Set(cfg *Config) { defaultConfig.Store(cfg) }

// Load 加载配置文件并派生字段（ServiceKey 等，不进 yaml），不登记全局。
// 启动 LoadConfig 与热更新重载共用本入口，保证解析与派生口径唯一。
func Load(configFile ...string) (*Config, error) {
	cfg, err := uconfig.Load[Config](configFile...)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadConfig 加载配置文件，返回配置实例并登记为全局配置（Get 取用）。
// 本层不做业务校验：连接类（redis/db/etcd）由组件启动期校验兜底即失败，
// 身份与业务参数缺项由消费点按各自语义兜住（adminIPs 空 = fail-closed 拒绝）。
func LoadConfig(container *component.Container, configFile ...string) (*Config, error) {
	cfg, err := Load(configFile...)
	if err != nil {
		return nil, err
	}
	Set(cfg)
	reloaderMu.Lock()
	if reloader != nil {
		reloader.Destroy()
	}
	file := ""
	if len(configFile) > 0 {
		file = configFile[0]
	}
	reloader = newReloader(file)
	container.Add(reloader)
	reloaderMu.Unlock()
	return cfg, nil
}
