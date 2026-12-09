package main

import (
	"context"
	"flag"
	"fmt"

	internalcomponent "github.com/streasure/loginserver/internal/component"

	"github.com/streasure/loginserver/internal"
	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/httphandler"
	"github.com/streasure/loginserver/internal/rmodel"
	"github.com/streasure/loginserver/internal/service"

	"github.com/streasure/util/component"
	"github.com/streasure/util/netutil"
	"github.com/streasure/util/tlog"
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

	// 加载配置：实例由组合根持有，沿构造参数显式下发（包内无全局配置态）
	conf, err := config.LoadConfig(*confFiles)
	if err != nil {
		tlog.Error(context.TODO(), "load config failed error:%v", err)
		return
	}

	// 服务实例装配（依赖注入）+ HTTP 路由注册（须在 gin 组件启动前完成）：
	// LoadConfig 已登记全局配置，httphandler 经 config.Get() 取用、各域路由
	// 就近注册，业务经 service.GetAclService()/GetLoginService() 取用，main
	// 不接触 ugin；Redis 数据访问在此构建一次（键前缀取 ServiceKey），逻辑层
	// 经 rmodel.GetRepo() 取用，不内嵌为各 service 字段
	rmodel.NewRepo(conf.ServiceKey)
	aclSvc := service.NewAclService(conf)
	loginSvc := service.NewLoginService(conf, aclSvc)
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
	rpcServer := service.NewLoginGrpcServer(conf, loginSvc)
	container.Add(rpcServer)

	// etcd
	etcdComp, err := internalcomponent.NewEtcdComponent(conf)
	if err != nil {
		tlog.Error(context.TODO(), "create etcd component failed:%v", err)
		return
	}
	container.Add(etcdComp)

	// SGATE Kick 客户端注册（单向 Kick 模型：封禁落库后按坐标取 sgate 客户端下发
	// KickIP/KickAccounts）。注册即建发现与连接池，发现不可用即启动失败；
	// 注册表挂容器，退出时一次性关闭全部连接与发现
	if err := service.RegisterSgateClients(conf); err != nil {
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

	tlog.Info(context.TODO(), "loginserver starting belong:%s serverType:%s zone:%s serverId:%s httpAddr:%d grpcAddr:%d",
		conf.Belong, conf.ServerType, conf.Zone, conf.ServerId, conf.Ports.HttpAddr, conf.Ports.GrpcServiceAddr)

	// 启动所有组件
	if err := container.Serve(); err != nil {
		tlog.Error(context.TODO(), "loginserver serve failed:%v", err)
	}

	tlog.Info(context.TODO(), "loginserver stopped")
}
