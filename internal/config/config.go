package config

import (
	"net/netip"
	"sync/atomic"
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

	// ReloadInterval 配置热更新周期（uconfig/reload 定时整份重载），0 = 关闭。
	// 运营参数（限速阈值 / token 有效期与校验缓存窗口 / adminIPs / cacheTtl）
	// 即时生效；端口、身份、连接类等构造期定死字段的变更只告警需重启
	ReloadInterval time.Duration `yaml:"reloadInterval" default:"30s"`

	// ServiceKey 唯一服务键：{belong}/{serverType}:{zone}（udiscovery.JoinServiceID
	// 约定，serverType 取 protocol enums）。gin 组件名、Redis 业务键前缀、etcd
	// 注册/发现 ID 三处同值——全系统只此一个键，由 LoadConfig 派生、不进 yaml。
	// 形态被 etcd 坐标约定锁定（拨号方按 enums 拼键），不可改回 yaml 自由串
	ServiceKey string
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

// AclConfig ACL（黑白名单/封禁角色）与服务器列表配置。
// 白/黑名单/封禁角色走进程内全量快照（启动加载 + 写路径即时应用，无 Redis 依赖）；
// 服务器列表读写 Redis per-key 缓存，cacheTtl 为该缓存的 TTL。
type AclConfig struct {
	CacheTtl time.Duration `yaml:"cacheTtl" default:"5m"`
	// AdminIPs 管理接口来源 IP 白名单（HTTP 管理接口与 gRPC 管理类 RPC 共用，
	// 仅精确 IP，不支持网段）：仅对端地址命中白名单才放行，空 = 拒绝全部
	// （fail-closed）。来源经 c.ClientIP()（gin，受 trustedProxies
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

// defaultConfig 组合根加载的全局配置：LoadConfig 加载即登记，仓内消费点
// 一律经 Get 跨包取用（构造函数不收 *config.Config 参数），未登记返回 nil。
var defaultConfig atomic.Pointer[Config]

// Get 返回已登记的全局配置。LoadConfig 未调用即 panic（fail-fast）——
// 装配顺序错误在首个取用点立即暴露，而不是留一个 nil 解引用在深处。
func Get() *Config {
	cfg := defaultConfig.Load()
	if cfg == nil {
		panic("config: Get called before LoadConfig")
	}
	return cfg
}

// Set 登记全局配置（LoadConfig 加载后自动调用；测试可直接登记）。
// 运行期不得改写——配置在装配期定死，无热更新语义。
func Set(cfg *Config) { defaultConfig.Store(cfg) }

// Load 加载配置文件并派生字段（ServiceKey 等，不进 yaml），不登记全局。
// 启动 LoadConfig 与热更新重载共用本入口，保证解析与派生口径唯一。
func Load(configFile ...string) (*Config, error) {
	cfg, err := uconfig.Load[Config](configFile...)
	if err != nil {
		return nil, err
	}
	cfg.ServiceKey = udiscovery.JoinServiceID(cfg.Belong, enums.ServerType_SERVER_TYPE_LOGINSERVER, cfg.Zone)
	return cfg, nil
}

// LoadConfig 加载配置文件，返回配置实例并登记为全局配置（Get 取用）。
// 本层不做业务校验：连接类（redis/db/etcd/trustedProxies）由组件启动期
// 校验兜底即失败，身份与业务参数缺项由消费点按各自语义兜住（adminIPs 空
// = fail-closed 拒绝、cacheTtl=0 = 跳过缓存写）。
func LoadConfig(configFile ...string) (*Config, error) {
	cfg, err := Load(configFile...)
	if err != nil {
		return nil, err
	}
	Set(cfg)
	return cfg, nil
}
