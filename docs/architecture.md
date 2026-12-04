# 架构设计 —— 单向 Kick 模型

核心原则：**封禁操作与数据 100% 收敛 loginserver**（MySQL 权威 + Redis 会话索引）；
sgate 退化为纯执行器（暴露 Kick gRPC，本地查表踢连接）；**全程单向**：sgate 不反向
调用 loginserver，不存封禁，不存 loginKey。

## 1. 架构原则

1. 封禁**只在 loginserver 写**（HTTP Admin API → MySQL + 本地快照），sgate 无任何封禁存储与判定
2. sgate 不主动上报会话；会话索引由 **loginserver 在 ValidateLoginToken gRPC 校验通过时写入**
   （sgate 过门校验携带 `sgate_id/conn_id/client_ip`；HTTP `/api/v1/login` 是预铸 loginToken
   的工具接口，不写会话索引）
3. 踢人是**单向 RPC**：loginserver → sgate（Kick），sgate 本地查表执行，不落任何数据
4. 踢人失败**不回滚封禁**：权威库先写、踢 best-effort，失败仅告警+计数
5. sgate 无 admin 封禁端点，运维入口唯一

## 2. 会话索引（Redis，仅 loginserver 读写）

**写入点**：sgate LoginGate 过门校验调用 gRPC `ValidateLoginToken` 时携带
`sgate_id/conn_id/client_ip`；loginserver 校验通过后同步写三键（best-effort，写失败
仅告警不阻断校验；BatchValidate 复用同消息但不带上下文，天然跳过）。
索引只是踢人路由，不是在线凭证：

| 键 | 类型 | 值/成员 | TTL |
|---|---|---|---|
| `sess:conn:{sgateId}:{connId}` | hash | `{account_id, ip, login_at}` | 24h |
| `sess:acct:{accountId}` | zset（score=login_at） | 成员 `{sgateId}:{connId}` | 24h |
| `sess:ip:{ip}` | zset（score=login_at） | 成员 `{sgateId}:{connId}` | 24h |

- 清理语义：连接关闭不删除索引（sgate 不反向通知，设计取舍），但并非都靠 TTL
  自然过期——`sess:conn` hash 每连接写一次、不续期，24h 自然过期；`sess:acct`/
  `sess:ip` 为 **zset（score=login_at）**：每次登录 `ZAdd`（更新 score）+
  `ZRemRangeByScore` 裁掉 score 早于 24h 的成员 + `Expire` 续期 24h——成员只
  覆盖「最近 24h 内登录过」的会话，活跃账号/活跃 NAT IP 的集合**不再单调增长**；
  停止登录 24h 后整键过期。超 24h 长在线会话被裁出索引（与 conn hash 过期同
  口径），死条目/无效 Kick 无副作用、漏踢由 BatchValidate 周期安全网兜底；
  升级前的旧版 set 键 `ZAdd` 报 WRONGTYPE 时删键重写（旧条目丢失至该会话下次
  登录重建，同由 BatchValidate 兜底）

## 3. 封禁链路

### 3.1 封禁（HTTP Admin，先库后踢）

```
POST /api/v1/acl/blacklist | /api/v1/acl/banned-role
1. 写 MySQL（权威，upsert）
2. 应用本地快照（本节点立即生效）
3. best-effort 踢人（每台 sgate 2s 超时，失败不回滚）：
   a. 路由：
      纯 IP  → ZRANGE sess:ip:{exact} 解析 sgateId 去重
               （索引缺失/查询失败 → 向全部已知 sgate 下发，各台本地精确匹配）
      账号   → ZRANGE sess:acct 解析 sgateId 去重
   b. 逐台 KickIP(ip) / KickAccounts([accountId...])，
      sgate 本地查表踢连接并回计数
4. 响应带 kicked/missed 统计
```

**落库顺序必须是 1→2→3**：封禁是权威操作，不能依赖踢人成功（sgate 不可达/进程崩溃
时封禁仍生效；被踢漏的人重登会被登录校验拦截）。

### 3.2 解封（HTTP）

删 MySQL 行 + 应用本地快照；**不**做任何会话动作（被踢的人重登自然恢复）。

### 3.3 登录校验

- **Login HTTP**（绑定账号后按 accountId 查快照）——权威拦截，命中不发 token
- **gRPC ValidateLoginToken**（sgate 过门时调，读同一快照）——封禁后已登录会话
  的重校验立即失效；携带 `client_ip` 时先查 IP 黑名单（命中即拒、不碰 Redis，
  快照故障 fail-closed）
- **信任前提**：`/api/v1/login` 不做平台验签（openId+ptId 客户端直传即建号发
  token）——须部署在平台鉴权之后或内网/反代 ACL 内（见 README 登录检测段）；
  平台票据验签需外部凭证，未实施
- **per-IP 登录限速**：`/api/v1/login` 进程内按来源 IP 固定窗口限速
  （`limits.loginRatePerIP`，默认 30 次/10s，0=关闭），超限 HTTP 429（code 1008）；
  实现为 `util/ulimit` 路由守卫（注册处包裹，先于 bind/ACL 执行）；
  计数表有界（8192：先清过期窗口、仍满整表清零），来源 `ClientIP()`（受
  `acl.trustedProxies` 约束，XFF 伪造绕不过）；每 IP 每窗口仅首拒告警防刷屏；
  压测配置置 0（压测机单 IP 高频）；gRPC 校验与 validate 接口不在限速面内

### 3.4 周期安全网（BatchValidateLoginTokens）

Login HTTP 成功 → 玩家过 sgate 登录门之间存在极小封禁窗口，且会话索引 TTL 过期后
踢不中。sgate 登录成功后留存 loginKey，每 `batchInterval`（默认 60s）分批
（`batchSize`，默认 200）重校验全部在线会话，失效/被封禁的本地踢下线，收口上述窗口。
items 携带 `client_ip`，**IP 黑名单同为周期兜底对象**：封禁 IP 时若一次性 Kick
全部失败（sgate 短暂离线等），会话至多一个 `batchInterval` 后被重校验踢出，
无需等玩家重连。

## 4. ACL 读写模型（进程内全量快照）

- 启动时从 MySQL 全量加载白/黑名单/封禁角色进内存快照（失败即启动失败）
- 读路径查快照：纯 IP 精确匹配（O(1)，不支持网段/CIDR）
- 写路径落库后即时应用增量（写锁串行化，并发不丢更新）
- 多节点一致性依赖 MySQL 权威源 + 节点重启收敛（写少读多，可接受短暂不同步）

## 5. 踢人下发（loginserver → sgate）

- **SgateClientPool**：`ugrpc.Pool[protoKick.KickClient]`，源为 etcd `SGATE:{zone}`
  Discovery（sgate 自注册 JSON 地址，经地址变换解析出 gRPC 拨号地址）
- 鉴权：单一 `x-internal-token`（loginserver 拨号携带 / sgate 校验，配置同值）
- sgate 侧踢人动作统一为 `kickConn`：先发 KickNotify 再关闭（SendThenClose 保证
  客户端收到通知后才断连），登出/维护/Kick RPC 共用

## 6. 反代真实客户端 IP

- **WS（HTTP 握手）**：`trustedProxies`（精确 IP 列表）命中时从 `X-Real-IP`
  （优先）/`X-Forwarded-For`（最左项）解析真实 IP
- **TCP（无 HTTP 头）**：sgate 侧 `proxyProtocol` 开关，首包解析 PROXY protocol v1
- 均默认关闭；开启前需确认反代拓扑

## 7. 已知取舍

| 决策 | 说明 |
|---|---|
| 无 TTL 临时封禁 | 仅永久封禁入权威库 |
| 无 Bind/Unbind 双向 RPC | 会话索引写入点在 ValidateLoginToken，反向绑定冗余 |
| 会话索引无主动清理 | 连接关闭不通知（避免 sgate 反向依赖）；conn hash 24h 自然过期，acct/ip zset 每次登录裁剪 24h 窗口外成员（详见 §2），BatchValidate 兜底踢漏 |
| 无全局 Session 中心服务 | Redis 四键已满足路由需求，独立服务运维面收益不成比例 |
| Kick 无可靠投递层 | 最终一致场景（登录校验 + BatchValidate 兜底），可靠性层复杂度不成比例 |
| ACL 无跨节点广播 | 写少读多，MySQL 权威 + 重启收敛足够 |
| 无平台验签 | 登录接口假定处于信任边界内（README「信任前提」）；per-IP 登录限速已实施（§3.3），公网可达仍需接入平台票据验签（需外部凭证，未实施）或多源场景网关/SLB 前置限速 |

## 8. 故障模式

启动期一律 fail-fast（组件 Init 失败即退出，不带病运行）；运行期按安全优先收敛：
影响校验权威的故障 fail-closed，best-effort 路径仅告警不阻断。

| 故障 | 启动期 | 运行期 |
|---|---|---|
| Redis 不可达 | uredis Init 逐客户端 Ping，失败即退出 | 登录面核心依赖全断：账号绑定（`bind account failed`）与 token 签发（`generate login token failed`）拒绝，新登录不可用；gRPC 校验回 Internal → sgate fail-closed 拒新登录；BatchValidate 逐条回源失败按 invalid（进程内 token 缓存仅 `ValidateTokenCacheTtl` 默认 1s，几乎立即失效）→ **一个 batchInterval 内全量在线会话被踢下线**（fail-closed，恢复后重登）；会话索引/最近登录写入仅告警 |
| MySQL 不可达 | gorm.Open 拨号失败即退出；ACL 快照全量加载失败即退出 | ACL 读不受影响（内存快照、无周期回源，多节点一致性 = MySQL 权威 + 重启收敛）；管理接口写库失败报错（权威未变）；服务器列表缓存未命中时查询失败；登录主路径（绑定/token/校验）全在 Redis，不受影响 |
| etcd 不可达 | 注册/发现建池失败即退出（`RegisterSgateClients`，发现不可用即启动失败） | 封禁踢人按最后已知发现快照路由，实例上下线不可见时 Kick 失败仅告警（封禁权威在 MySQL 不受影响，漏踢由 BatchValidate 兜底） |
| loginserver 不可达（进程宕机/重启中） | — | 新登录 fail-closed 拒绝（sgate 无连接或 gRPC 失败一律拒，`login.go` 注释明示）；BatchValidate RPC **整体失败按 `rpcFailed` 跳过、不踢**（只有回包逐条 invalid 才踢），在线会话保持在线直至恢复；封禁下发 best-effort 失败仅告警 |
| ACL 快照查询故障 | 加载失败即退出 | 登录 IP/角色检测与 gRPC 校验 fail-closed（拒绝），与命中封禁同口径 |
| 整机过载（uload 越界） | — | loginserver 进入 limp（丢弃/拒绝请求），sgate 侧调用失败按 fail-closed 拒绝登录流量；边界恢复后自愈 |
