package main

import (
	"context"
	"flag"
	"fmt"
	"reflect"
	"strings"

	internalcomponent "github.com/streasure/loginserver/internal/component"

	"github.com/streasure/loginserver/internal"
	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/httphandler"
	"github.com/streasure/loginserver/internal/rmodel"
	"github.com/streasure/loginserver/internal/service"

	"github.com/streasure/util/component"
	"github.com/streasure/util/netutil"
	"github.com/streasure/util/tlog"
	"github.com/streasure/util/uconfig/reload"
	"github.com/streasure/util/udiscovery"
	"github.com/streasure/util/ugin"
	"github.com/streasure/util/ugorm"
	"github.com/streasure/util/uload"
	"github.com/streasure/util/uperf"
	"github.com/streasure/util/upprof"
	"github.com/streasure/util/uredis"
)

var (
	confFiles  = flag.String("conf", "", "specify config file")
	loggerConf = flag.String("logger", "", "logger config file")
	showVer    = flag.Bool("version", false, "show version")
)

func main() {
	flag.Parse()
	if *showVer {
		fmt.Printf("loginserver version: %s\n", internal.Version)
		return
	}

	// 初始化 tlog
	// 先初始化日志（进程生命周期最先，defer Close 收尾；容器/业务日志统一走 tlog）
	if err := tlog.Init(*loggerConf); err != nil {
		fmt.Printf("failed to initialize tlog: %v\n", err)
		return
	}
	defer tlog.Close()

	// 加载配置：LoadConfig 即登记全局配置（config.Get），仓内构造与消费点
	// 一律请求期取用，不沿构造参数逐层下发
	conf, err := config.LoadConfig(*confFiles)
	if err != nil {
		tlog.Error(context.TODO(), "load config failed error:%v", err)
		return
	}

	// 服务实例装配 + HTTP 路由注册（须在 gin 组件启动前完成）：
	// LoadConfig 已登记全局配置，仓内构造一律 config.Get() 取用、不收配置参数，
	// httphandler 各域路由就近注册，业务经 service.GetAclService()/GetLoginService()
	// 取用，main 不接触 ugin；Redis 数据访问在此构建一次（键前缀取 ServiceKey），
	// 逻辑层经 rmodel.GetRepo() 取用，不内嵌为各 service 字段
	rmodel.NewRepo()
	aclSvc := service.NewAclService()
	loginSvc := service.NewLoginService(aclSvc)
	httphandler.RegisterRoutes()

	// 创建容器
	container := component.NewContainer()

	// 运行时性能参数（GC 调优、内存软上限）：Order 最先，Init 时先于任何业务组件
	// 分配大量内存前应用，Destroy 时恢复应用前的运行时参数
	container.Add(uperf.New(uperf.Config{
		GcPercent:          conf.Perf.GcPercent,
		MemoryLimitPercent: conf.Perf.MemoryLimitPercent,
	}))

	// 组件启动顺序：uperf Order 最先；etcd（注册中心）由 util 默认排在最后启动
	// （Order 最大，销毁时最先注销），其余组件按 Add 顺序——redis 需先于 rpc/ugin
	// （业务组件初始化依赖 redis 客户端）

	// redis：配置解析/校验在 uredis.Config，此处一行创建并注册全局实例
	// （rmodel 经 uredis.GetClient("rdb") 取用）
	container.Add(uredis.Init(conf.Redis))

	// gorm：业务库（白/黑名单、封禁角色、服务器列表），配置形态对齐 ugorm.Config，
	// 须在业务组件（rpc/ugin）之前 Init，dmodel 经 ugorm.GetDbContext 取用
	container.Add(ugorm.NewComponent(&conf.Db))

	// ACL 服务：Start 阶段全量加载黑白名单/封禁角色快照（失败即失败启动），
	// 写路径即时应用增量到本地快照；快照依赖 MySQL，两阶段容器保证此时
	// gorm/redis 已 Init 建连，无需排序依赖
	container.Add(aclSvc)

	// gRPC 业务组件
	rpcServer := service.NewLoginGrpcServer(loginSvc)
	container.Add(rpcServer)

	// etcd
	etcdComp, err := internalcomponent.NewEtcdComponent()
	if err != nil {
		tlog.Error(context.TODO(), "create etcd component failed:%v", err)
		return
	}
	container.Add(etcdComp)

	// SGATE Kick 客户端注册（单向 Kick 模型：封禁落库后按坐标取 sgate 客户端下发
	// KickIP/KickAccounts）。注册即建发现与连接池，发现不可用即启动失败；
	// 注册表挂容器，退出时一次性关闭全部连接与发现
	if err := service.RegisterSgateClients(); err != nil {
		tlog.Error(context.TODO(), "register sgate clients failed:%v", err)
		return
	}
	container.Add(udiscovery.GetRegistry())

	// HTTP 业务组件；uload 自适应准入由 LoadComponent 随容器接入（边界全为 0 时惰性
	// 不生效），gin 中间件经 WithPreMiddleware 显式挂载（util 解耦后不再隐式接线），
	// 与 gRPC 拦截器共享同一状态机；
	// TrustedProxies 防 X-Forwarded-For 伪造（默认只信 TCP 对端，反代后需配置）
	container.Add(internalcomponent.NewLoadComponent(conf.Load))
	container.Add(ugin.NewComponent(conf.ServiceKey, netutil.PortAddr(conf.Ports.HttpAddr),
		ugin.WithAPM(false),
		ugin.WithPreMiddleware(uload.Middleware()),
		ugin.WithTrustedProxies(conf.Acl.TrustedProxies),
	))

	// pprof
	container.Add(upprof.NewUPprofComponent(netutil.PortAddr(conf.Ports.PprofPort)))

	// 配置热更新（周期由 uconfig/reload 写死 10s，无配置项）：周期经
	// config.Load 整份重拉（与启动同一入口，含 ServiceKey 派生），变化时
	// OnSwap 登记新配置 + 运营参数 re-apply；端口/身份/连接类构造期定死，
	// 变更只告警需重启。组件 Order 最大（uconfig/reload 内设定）：最后启动、最先停循环
	reloader, err := reload.New(reload.Config[config.Config]{
		Load: func() (*config.Config, error) {
			return config.Load(*confFiles)
		},
		OnSwap: onConfigSwap,
	})
	if err != nil {
		tlog.Error(context.TODO(), "create config reloader failed:%v", err)
		return
	}
	container.Add(reloader)

	tlog.Info(context.TODO(), "loginserver starting belong:%s serverType:%s zone:%s serverId:%s httpAddr:%d grpcAddr:%d",
		conf.Belong, conf.ServerType, conf.Zone, conf.ServerId, conf.Ports.HttpAddr, conf.Ports.GrpcServiceAddr)

	// 启动所有组件
	if err := container.Serve(); err != nil {
		tlog.Error(context.TODO(), "loginserver serve failed:%v", err)
	}

	tlog.Info(context.TODO(), "loginserver stopped")
}

// onConfigSwap 配置热更新回调（reloader OnSwap）：以现役 config.Get() 为
// 基准比对——restartRequired 字段（端口/身份/连接类，构造期冻结给 gin/etcd/
// Redis/gRPC 注册）任一变更即整单拒绝：不登记、不 re-apply，保证 config.Get()
// 永远等于运行现实（与 sgate handleConfigUpdate 的 fail-closed 同款），文件
// 改回即自愈恢复；纯运营参数变更才登记新配置（请求期读取点 adminIPs、token
// 有效期、缓存窗口、cacheTtl 换指针即时生效）+ re-apply（限速阈值）。
// 比对基准取现役而非 reload 基线：拒绝一轮后基线已前移，回改文件时仍按
// 「与运行现实的差异」正确放行。
func onConfigSwap(_ *config.Config, new *config.Config) {
	if changed := restartRequired(config.Get(), new); len(changed) > 0 {
		tlog.Warn(context.TODO(), "config update rejected, restart required, changed:%s", strings.Join(changed, ","))
		return
	}
	config.Set(new)
	httphandler.ApplyConfig(new)
}

// restartRequired 列出「构造期定死、换全局指针不生效」且发生变更的配置段：
// 端口/身份/连接类/运行时参数，这些变更必须重启进程才落地。
func restartRequired(old, new *config.Config) []string {
	var changed []string
	if old.Belong != new.Belong || old.ServerType != new.ServerType ||
		old.Zone != new.Zone || old.ServerId != new.ServerId {
		changed = append(changed, "identity(belong/serverType/zone/serverId)")
	}
	if old.ServiceKey != new.ServiceKey {
		changed = append(changed, "serviceKey")
	}
	if old.Ports != new.Ports {
		changed = append(changed, "ports")
	}
	if !reflect.DeepEqual(old.Redis, new.Redis) {
		changed = append(changed, "redis")
	}
	if !reflect.DeepEqual(old.Db, new.Db) {
		changed = append(changed, "db")
	}
	if !reflect.DeepEqual(old.Etcd, new.Etcd) {
		changed = append(changed, "etcd")
	}
	if !reflect.DeepEqual(old.Perf, new.Perf) {
		changed = append(changed, "perf")
	}
	if !reflect.DeepEqual(old.Load, new.Load) {
		changed = append(changed, "load")
	}
	if !reflect.DeepEqual(old.Acl.TrustedProxies, new.Acl.TrustedProxies) {
		changed = append(changed, "acl.trustedProxies")
	}
	return changed
}
