# Changelog

loginserver 服务的版本记录。依赖当前一律本地 `replace`，不做
`replace => require` 切换；首个基线 tag 前的早期历史见 git log。

## [Unreleased]

### Added

- `/api/v1/login` 单 IP 固定窗口限速（`limits.loginRatePerIP`，默认 30 次/10s，
  0=关闭）：超限 HTTP 429（code 1008）、限速先于 bind/ACL、每 IP 每窗口仅首拒
  告警；计数表有界 8192（先清过期窗口、仍满整表清零，防随机 IP 打爆）；压测配置
  置 0；留守 429+code 1008 路由契约单测（限速核心单测随抽取迁往 util/ulimit）

- `ValidateLoginTokenWithIP`：gRPC 单条校验与 BatchValidate 先过 IP 黑名单
  （快照 O(1) 短路、不碰 Redis，故障 fail-closed），封禁 IP 纳入周期兜底
  （`fc539fe`）+ 短路单测
- 会话索引踢人路由（`sess:conn/acct/ip`）与 admin 会话查询 API（`c3310e1`），
  `last_login_server` 最近登录记录（`41c48ab`）
- 架构文档 §8 故障模式（`e5d2922`）；登录接口信任前提声明（`db16ed9`）

### Changed

- `LoginService`/`LoginServer` 去服务互嵌字段：封禁检测（IP 黑名单/封禁角色）
  与 gRPC handler 依赖改同包单例直取，与 `httphandler` 登录路径同款写法——
  同包两个包级 var 互相持有不产生任何解耦（构造期接线的残留）；随之
  `NewLoginServer` 构造删除、`NewLoginGrpcServer` 去参（main 少一层实参穿透，
  少一行中间变量）；短路单测改给 ACL 单例快照装数（`t.Cleanup` 还原），
  断言的即生产真实接线
- HTTP 路由注册改回包 `init`：`989e78a` 当年把 blank-import init 换成显式
  `RegisterRoutes()`，是因为注册期要读 `config.Get()`；热更重构（`aecaf99`）
  已把限速阈值改请求期读，注册退化为纯 map 登记——不读配置、不打日志，故
  随 import 完成即可，天然先于 ugin 组件 Init。main 只留一行 blank-import，
  组合根不再关心注册时机与顺序；路由表测试改只读断言（不再自行触发注册）
- 适配 util `ulimit` 新 API：阈值由 `Config.Limit func() int` 字段改为
  `New(cfg, limit)` 构造注入——配置结构体不再装函数（`Config` 回归纯数据），
  超限状态码固定 429（`RejectStatus` 零消费方删除），限速行为不变
- 热更 re-apply 通知链清除：限速阈值改请求期读（`ulimit.Config.Max` 静态
  字段改 `Limit func() int` 动态取值，`ApplyConfig`/`loginRateLimiter` 句柄
  删除——配置热换指针下次判定即生效）；`onConfigSwap`/`restartRequired`
  约 50 行配置域逻辑从 main 迁入 `config.NewReloader(file, onSwapped)`，
  冷字段整单拒绝/先换后登登记收口 config 包，main 热更装配只剩一行，换后
  业务侧刷新（校验缓存窗口重建）经 onSwapped 回调；三段拒绝/放行/自愈
  测试随迁 config 包（`swap` 直调，另补回调断言）
- gRPC 管理拦截器修复热更失效：`AdminAuthUnaryInterceptor` 不再在工厂期捕获
  `config.Get()` 指针，改请求期取用——此前 `adminIPs` 热更只对 HTTP `adminGuard`
  生效，gRPC 侧仍按旧配置判定（与 README「adminIPs 即时生效」不符）；
  补配置换指针后的判定用例
- `acl.adminIPs` 使用说明成文：README「管理接口」章节补条目写法表（精确/网段 ×
  IPv4/IPv6、混合）、判定与边界（族一致与 mapped 归一、fail-closed、非法条目
  静默失效须验证、热更 10s、反代填法）；部署步骤过时注释（「仅精确 IP」）修正；
  登录 ACL 白名单与管理准入白名单两处易混点显式区分；两份样例 yaml 行内注释展开
- `acl.adminIPs` 支持 CIDR 网段：白名单条目由「仅精确 IP」扩为「精确 IP 或
  CIDR 网段」（`netip.ParsePrefix`，主机位自动归一；如 `192.168.1.0/24` 命中
  段内全部来源）——`AclConfig.AdminIPAllowed` 一处匹配，HTTP `adminGuard`
  与 gRPC 管理拦截器同口径；非法条目解析失败不命中任何来源（fail-closed
  口径不变），样例 yaml/README 注释与 config 单测同步
- token 校验缓存去 config ttl 副本：`cacheEntry{ttl, cache}` 请求期比对重建
  删除，`cache` 改直接 `atomic.Pointer[timewindow.Cache]`（nil = 禁用），重建
  收敛到 `RefreshCache()`——装配期调一次、`onConfigSwap` 放行后调一次
  （`ValidateTokenCacheTtl` 属热放行字段，登记新配置随即重建，config.Get()
  与缓存窗口同步换新）；请求期只读 Load，不再持有配置值副本
- service 单例去 atomic 登记：`defaultAcl`/`defaultLogin` 的
  `atomic.Pointer` 与 `NewAclService`/`NewLoginService` 构造登记删除，改
  包级 var 直取（`var loginService = &LoginService{}`，同包依赖同样直取、
  不入字段），与 repo 层同款，运行期只读不写；`GetXxxService()`
  永不返回 nil（原「未装配返回 nil」失败态消失），main 装配与登记契约
  测试同步删除
- repo 层按业务域拆分：单一 `Repo` + `NewRepo()` 组合根登记模式删除，改为
  `AccountRepo`/`LoginTokenRepo`/`ServersRepo`/`SessionRepo` 四个无状态
  repo 类型——包级 var 单例 + `GetXXRepo()` 供 service/httphandler 请求期
  取用；键前缀改请求期读 `config.Get().ServiceKey`（identity 派生、构造期
  定死恒定），共享层只剩 `GetRedisClient`/`getKey`；main 去掉
  `rmodel.NewRepo()` 装配，kick 函数去掉 repo 参数直取 `GetSessionRepo()`
- 配置面收敛：删除 `acl.cacheTtl`（服务器列表 Redis 缓存 TTL 改为 service 层
  写死常量 `serverListCacheTTL` = 5m，固定值无调参价值）与 `acl.trustedProxies`
  （不信任 `X-Forwarded-For`，gin 只信 TCP 对端为 ugin 默认，不传该 option 即可；
  反代后 ClientIP 恒为反代地址，管理白名单直接填反代 IP）——两键从样例 yaml
  删除，残留旧键会因未知键加载失败，需同步清理；`restartRequired` 去掉
  trustedProxies 对比项，AclConfig 只剩 adminIPs
- 配置热更新（`uconfig/reload` 组件，周期写死 10s、无配置项）：
  定时经 `config.Load`（新拆出的共用入口 = uconfig.Load + ServiceKey 派生，
  启动 `LoadConfig` 与热更同源）整份重载，变化时 `config.Set` 登记 +
  `httphandler.ApplyConfig` 调限速阈值；请求期读取点（adminIPs、token 有效期、
  校验缓存窗口、cacheTtl）换指针即时生效——`LoginService` 去掉 `cfg` 捕获字段
  改请求期读、校验缓存由 `sync.Once` 改为 ttl 快照比对（变更即重建，丢弃旧
  窗口仅回源 Redis）、`serversCacheTTL` 登记原子删除改直读 `config.Get()`。
  端口/身份/连接类构造期定死，变更**整单拒绝**（不生效、告警
  `restart required`，文件改回即自愈）——`config.Get()` 恒等于运行现实
- 配置获取收敛为全局单一口径：仓内构造全部去掉 `*config.Config` 参数
  （NewAclService/NewLoginService/NewLoginGrpcServer/AdminAuthUnaryInterceptor/
  RegisterSgateClients/NewEtcdComponent/NewRepo），构造内 `config.Get()`
  取用；`Get` 未登记即 panic（fail-fast，装配顺序错误在首个取用点暴露而非
  深处 nil 解引用）。main 不再向仓内构造下发配置，仅向 util 组件
  （uperf/uredis/ugorm/ugin 等）传配置值——util 无法引用本仓 config 包
- 错误码全部集中到新包 `internal/errcode`（原 `dto/errorcode.go` 删除）：
  业务响应码 `Code*`（1001-1008，wire 对外合约）与进程内哨兵 `ErrIPBlacklisted`/
  `ErrRoleBanned`（原定义于 service）、`ErrInvalidIP`/`ErrInvalidRoleID`
  （原定义于 dmodel）同处一册，dmodel/service/httphandler 一律 `errcode.`
  取用；哨兵→响应码映射收进 `CodeMsg`（返回 matched 供调用方分级日志），
  handler 不再手写 `errors.Is` 分支挑响应码——新增带响应码的哨兵只登记 errcode
  一处，消费点零改动
- HTTP 层去除 `Handler` 结构体：handler 全部改为包级函数（导出面收敛到仅
  `RegisterRoutes`），配置改经全局缓存取用——`config.LoadConfig` 加载即登记、
  消费点 `config.Get()` 直读，`RegisterRoutes` 随之改为无参
- 配置加载去除 `validate` 校验层与 `config_test.go`：业务校验全部下放消费点——
  连接类由组件启动期兜底（uredis/ugorm/ugin Init、`NewEtcdComponent` 的
  endpoints 检查），`adminIPs` 空维持 fail-closed 拒绝、`cacheTtl=0` 跳过缓存写；
  `validate:"required"` 结构体标签一并删除（uconfig 只做解析 + 默认值填充、
  不跑 validator，标签本就零消费）
- ACL 快照加载由组件 `Init` 移到 `Start`：容器两阶段（全部组件 Init 完成才
  进入 Start）保证此时 ugorm/uredis 已建连，快照天然等到 MySQL 就绪，消除
  「须在 gorm 之后 Init」的顺序依赖（main 装配注释同轮清理）；失败回滚语义
  等价（Start 失败同样回滚全部已初始化组件后退出），业务组件 Add 仍先于
  rpc/ugin，失败时尚无对外监听
- 服务层去除内嵌存储依赖：`AclService` 删 `repo`/`redisTTL`、`LoginService`/
  `LoginServer` 删 `repo`——原三处各自 `rmodel.NewRepo(cfg.ServiceKey)` 重复
  构建并持有实例，改为组合根 `main` 构建一次、逻辑层经 `rmodel.GetRepo()` 取用
  （与 `httphandler` 既有取用方式同构）；servers 缓存 TTL 经
  `service.GetServersCacheTTL()` 取用（`NewAclService` 装配时登记，未装配=0
  时跳过写缓存，防 redis EX 0 落永不过期键）。`NewLoginServer` 收敛为单参
- 服务键精简：`Config.ServiceKey`/`Config.LoginServerKey` 两字段合并为单一
  `ServiceKey`，统一取 etcd 契约形态 `{belong}/SERVER_TYPE_LOGINSERVER:{zone}`
  （`udiscovery.JoinServiceID` 约定，serverType 取 protocol enums）——gin 组件名、
  Redis 业务键前缀、etcd 注册/发现 ID 三处同值，不再有「业务前缀」与「服务 ID」
  两套字符串。etcd 形态被 sgate `udiscovery.Dial` 的枚举坐标锁定，只能统一到该侧
  （yaml 自由串形态改回会断发现）。Redis 键前缀随之变更：
  `{belong}/LoginServer:{zone}:*` → `{belong}/SERVER_TYPE_LOGINSERVER:{zone}:*`，
  旧前缀键不再读写（无历史数据依赖，无需迁移）
- 管理接口公共段收敛：`handleAdminMutate`/`handleAdminList` 降为 `(c, fn)` 两参
  （`checkAdminIP` 提升为注册处 `adminGuard` 守卫统一包裹，与登录限速 Guard 同
  范式，session 两处手工准入同改）；失败日志/响应不再携带 op/name 参数——
  日志靠 tlog error 级恒定附加的调用栈定位具体路由，响应
  message 固定为 `operation failed`（code 为权威，调用方知自身接口）；失败
  响应 message 由描述性文本（`add whitelist ip failed` 等）改为固定文案
  （无测试/文档依赖该文本）
- 单 IP 登录限速抽为 `util/ulimit` 通用件（按 key 固定窗口 + gin 路由守卫，
  429 status/code/message 走通用配置）：`loginRateLimiter` 与其 5 项核心单测迁往
  util，登录路由注册处包裹 `Guard`，`Login` handler 不再感知限速，
  `Handler` 收敛为 `{cfg}`
- `GetConfig` 全局取用改显式传参（DI）：`config.LoadConfig` 直接返回
  `(*Config, error)`，删除 `GetConfig`/`_defaultConfig`；组合根 main 持实例沿
  构造下发（`NewAclService/NewLoginService/NewLoginGrpcServer/NewRepo/
  AdminAuthUnaryInterceptor/RegisterSgateClients/NewEtcdComponent`）；
  httphandler 收敛为 `Handler{cfg,repo,acl,login,rate}` + `RegisterRoutes(cfg,…)`
  取代 blank-import init 注册，rmodel 转 `Repo` 实例（函数→方法）；测试全部改
  构造注入，消除 `GetConfig().Acl.AdminIPs = …` 全局变异 hack
- httphandler 路由注册分散到各域 handler 文件（`registerLoginRoutes` /
  `registerAclRoutes` / `registerSessionRoutes`，就近绑定对应 Handler 方法），
  main 只调 `RegisterRoutes(cfg)` 不再穿透 service 实参；`Handler` 解绑
  `acl`/`login` 服务字段，业务逻辑改经 `service.GetAclService()` /
  `service.GetLoginService()` 取用组合根装配实例（`New*` 构造即登记默认实例），
  `repo` 字段同改 `rmodel.GetRepo()`，`Handler` 收敛为 `{cfg,rate}`
- 会话索引 `sess:acct/ip` 落地 ZSET 正解：score=login_at，每次登录裁掉 24h
  窗口外成员——活跃账号/NAT IP 集合不再单调增长，踢人查询改 `ZRANGE`，4 项 Redis
  实测单测（写入/去重续期/裁剪）；docs §2/§3.1/§7 与 README 同步
- dmodel 迁移 `util/ugorm/dao` 泛型 BaseDao（`6d532e8`）+ 纯函数/表名单测（`7657245`）
- 管理接口鉴权 adminToken → yaml 来源 IP 白名单 `acl.adminIPs`（`cb15262`），
  空配置一律拒绝 fail-closed（`54dabad`）
- gRPC Kick 客户端迁移 `util/udiscovery` 注册表/句柄（`1f6f442`/`62cd3ff`/`bab5283`）
- ACL 极简重构：删全量快照广播/gen 版本/后台轮询（`4ae4086`）+ 实施审查修复
  批次 11 项（`a61426b`）+ 并发写回归测试（`5ad72cb`）
- 全面移除 CIDR，名单与踢人仅收精确 IP（`f73db72`）；IP 解析收敛 util netutil（`a9fdec1`）
- main 切 `tlog.Init/Close` 直 API（`e20d9f4`）；`refreshLoop` 接入 panicutil（`f7dca5c`）
- 会话索引清理语义纠偏：acct/ip 集合活跃期单调增长，非 TTL 自然过期（`32629e1`）

### Removed

- 移除 ACL prometheus 指标及全部依赖（`f84089f`）
- 移除会话索引旧 set 键 WRONGTYPE 迁移（`WriteSession` 删键重写一次 +
  `isWrongTypeError` + `TestWriteSession_MigratesLegacySet`）——历史兼容路径，
  升级窗口早已过去；残留旧 set 键的处置交由运维清键（漏踢仍由 BatchValidate
  周期安全网兜底）
- 删 `RemoveSession` gRPC（`41c48ab`）、死代码与重复逻辑清理
  （`6d9e136`/`2f57b7d`/`ec88b8a`）
- 项目整理：删过程性脚本与一次性工具（`e2e_smoke.ps1`、`grpc_admin`、
  `grpc_validate*`、`http_login` 等）及过时设计文档（`13eb411`）
