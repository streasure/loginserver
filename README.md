# loginserver

登录服务器：HTTP 提供登录/版本/管理接口（端口 10001），gRPC 提供内部登录校验服务（端口 10002），
pprof（10003）、负载采样 API（10004）。

## 配置

| 文件 | 用途 |
|------|------|
| `config/loginserver.yaml` | 常规配置：etcd / MySQL / Redis / uload 自适应准入 / pprof 等 |
| `config/tlog.yaml` | 常规日志配置（info 级别，写 `./logs/loginserver.log`） |
| `config/loginserver_stress.yaml` | 压测配置：uload 自适应准入全部关闭（不做 CPU/内存限流），仅用于吞吐测量 |
| `config/tlog_stress.yaml` | 压测日志配置：仅 error 级别，避免日志 IO 影响吞吐 |

启动：

```bash
scripts\start.bat                                                    # 构建并以常规配置启动
scripts\start.bat config\loginserver_stress.yaml config\tlog_stress.yaml   # 压测配置
```

或直接：

```bash
loginserver.exe -conf config\loginserver.yaml -logger config\tlog.yaml
```

Linux 用 `scripts/start-linux.sh`，完整步骤（建库、环境变量、systemd）见下方「Linux 部署」。

### 配置参数速查表

**必填项**（连接类缺项/非法值由组件启动期校验兜底即失败；身份与业务参数本层不校验，须按表人工保证）：

| 参数 | 约束 | 说明 |
|------|------|------|
| `belong` / `serverType` / `zone` / `serverId` | 非空 | 服务身份；`serverId` 集群内唯一 |
| `ports.httpAddr` | >0 且 ≠ 另两个端口 | HTTP 监听端口 |
| `ports.grpcServiceAddr` | ≥0 且 ≠ 另两个端口 | gRPC 监听端口 |
| `ports.pprofPort` | >0 且 ≠ 另两个端口 | pprof 端口 |
| `redis.instances` | 非空 | `rmodel` 固定取实例名 `rdb` |
| `etcd.endpoints` / `etcd.servicePrefix` | 非空 | 注册与发现 |
| `db.configs.<名>.host` / `dbname` / `uid` | 非空（至少一个实例） | 业务库；池参数 `maxIdleConns`/`maxOpenConns`/`maxIdleSeconds`/`maxLifeSeconds` 非负 |
| `limits.loginTokenExpireSeconds` | >0（默认 `86400`） | loginToken 有效期（秒） |
| `acl.adminIPs` | 非空（至少 1 条合法条目） | 管理接口来源 IP 白名单（HTTP 管理接口 + gRPC 管理类 RPC 共用；条目为精确 IP 或 CIDR 网段，如 `192.168.1.0/24`），空 = 拒绝全部 |

**可选项与默认值**（未配置即用默认，完整形态见 `config/loginserver.yaml` 行内注释）：

| 参数 | 默认 | 说明 |
|------|------|------|
| `limits.validateTokenCacheTtl` | `1s` | token 校验进程内缓存窗口；`0s` 禁用，撤销生效延迟上界 = 该值 |
| `limits.loginRatePerIP` | `30`（10s 窗口） | `/api/v1/login` 单 IP 限速，`0` 关闭（压测配置须置 0）；超限 HTTP 429 + `code=1008` |
| `perf.gcPercent` | `100` | GOGC 等效值；`0` 跳过。yaml 推荐 `300`（本机压测吞吐最优） |
| `perf.memoryLimitPercent` | `90` | 软内存上限 = 机器总内存 × 百分比；`0` 跳过 |
| `load.cpuLimit` / `memLimit` / `cpuReject` / `memReject` | 全 `0` = 不启用 | 自适应准入软/硬边界（%），硬边界须大于软边界；`interval`/`sustain`/`cooldown`/`release`/`apiAddr` 有默认（`2s`/`3s`/`10s`/`5`/关闭） |
| `etcd.leaseTTL` | `10s` | 注册租约时长 |
| `redis` 池/时长参数 | util 默认 | `readTimeout`/`writeTimeout`/`poolSize` 等，详见 util 文档 uredis 章节 |
| `db` 池参数 | ugorm 默认 | `configs` 组织实例，详见 util 文档 ugorm 章节 |

**环境变量**：无。全部配置走 yaml（含 `acl.adminIPs` 管理白名单），本服务不读任何环境变量。

**配置热更新**：由 `config.LoadConfig` 接入容器并管理，固定 10s 周期（`uconfig/reload` 写死，无配置项）定时整份重载 yaml；内容未变跳过，加载失败（文件写一半/未知键/格式错）保留旧配置继续服务。ServiceKey 根据当前身份实时派生，不存入配置快照。
**下一次使用时生效**（请求期读取）：`limits.loginRatePerIP`、`limits.loginTokenExpireSeconds`、`limits.validateTokenCacheTtl`（TTL 变化后首次访问重建缓存，未命中回源 Redis）、`acl.adminIPs`。
**需重启生效**（构造期定死）：端口、身份（`belong`/`serverType`/`zone`/`serverId`）、redis/db/etcd 连接参数、`perf`/`load`——这些字段变更会被**整单拒绝**（整个更新不生效，日志告警 `restart required`，文件改回即自愈），保证 `config.Get()` 始终等于运行现实；须重启进程才落地。

配置分层原则：**启动引导配置**（端口/连接串/池参数/白名单）进 yaml，**业务持久状态**（黑白名单/封禁角色/服务器列表）进 MySQL，**运行时可重建状态**（会话索引/列表缓存）进 Redis——数据类配置不放系统参数层，因为连接 Redis/MySQL 本身就需要配置（引导依赖不能自指）；密钥同理：连接串先于一切存在，单独放 env 只增加一层而解决不了引导问题，故随 yaml 部署（`chmod 600` 保护即可）。

### Linux 部署

前置依赖：Go（构建）、MySQL 8、Redis、etcd。各依赖启动期 fail-fast、运行期故障行为见 `docs/architecture.md` §8 故障模式。

```bash
# 1. 构建
go build -o ./loginserver ./cmd/loginserver

# 2. 建库建表（一次性）
mysql -h 127.0.0.1 -u root -proot < sql/create_database.sql
mysql -h 127.0.0.1 -u root -proot < sql/create_tables.sql

# 3. 改 config/loginserver.yaml：redis/db/etcd 连接信息 + acl.adminIPs 管理白名单
#    （默认仅环回；跨机运维追加运维机 IP 或网段，如 "10.1.2.3"、"192.168.1.0/24"，
#     配法详见 README「管理接口（HTTP）」章节；条目非法会静默失效，配完务必验证一次）

# 4. 启动（构建 + 前台运行）
scripts/start-linux.sh

# 或手动：
./loginserver -conf ./config/loginserver.yaml -logger ./config/tlog.yaml
```

验证：

```bash
curl -s -X POST http://127.0.0.1:10001/api/v1/version         # 期望 200（公开接口）
curl -s "http://127.0.0.1:10001/api/v1/acl/blacklist?limit=1" # 期望 200（本机在白名单）
# 白名单外来源调用管理接口 → 403 + code=1006（source ip not allowed）
```

systemd 部署示例：

```ini
# /etc/systemd/system/loginserver.service
[Unit]
Description=loginserver
After=network.target mysql.service redis.service etcd.service

[Service]
Type=simple
WorkingDirectory=/opt/loginserver
ExecStart=/opt/loginserver/loginserver -conf ./config/loginserver.yaml -logger ./config/tlog.yaml
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
```

## 数据库

建库建表脚本（MySQL 8，utf8mb4）：

| 文件 | 用途 |
|------|------|
| `sql/create_database.sql` | 创建 `loginserver` 库 |
| `sql/create_tables.sql` | 建表：`whitelist_ip`（IP白名单）、`blacklist_ip`（IP黑名单）、`banned_role`（封禁角色）、`server_info`（服务器信息列表） |

```bash
mysql -h 127.0.0.1 -u root -proot < sql/create_database.sql
mysql -h 127.0.0.1 -u root -proot < sql/create_tables.sql
```

## 黑白名单 / 封禁角色（ACL）

登录 `/api/v1/login` **信任前提**：`openId`/`ptId` 由客户端直传，服务端不做平台验签
（无第三方票据集成），知道他人 openId 即可以其身份换取 loginToken。因此该接口必须
部署在**平台鉴权之后**，或收敛于**内网/反代 ACL** 内，端口不对公网暴露。
接口带**单 IP 限速**兜底防单源刷号（`limits.loginRatePerIP`，默认 30 次/10s，0=关闭；
超限 HTTP 429 + `code=1008`，进程内有界计数，压测配置置 0 防误伤）；公网可达场景仍
建议网关/SLB 前置限速，并接入平台票据验签（需外部凭证，本服务未做）。

每次执行两段检测：

1. **IP 黑白名单**（绑定账号前，按对端 IP）：白名单放行并跳过黑名单检查，命中黑名单返回
   `code=1004`（ip blocked）；
2. **封禁角色**（绑定账号后，按 accountId）：命中返回 `code=1005`（role banned），
   不再发放 loginToken。

token 校验（HTTP `/api/v1/validate/token` 与 sgate gRPC `ValidateLoginToken`）在 token
匹配通过后同样检测封禁角色：封禁后已登录会话的重校验立即失效（不主动踢在线，重连即拦），
token 不匹配直接返回 `valid=false`。

读写模型（进程内全量快照，无 Redis 依赖）：

- 启动时从 MySQL 全量加载白/黑名单/封禁角色进内存快照，加载失败即启动失败；
- 读路径查快照：纯 IP 精确匹配（O(1)，不支持网段/CIDR）。注意此「白名单」是
  **登录 ACL**（按登录来源 IP 放行/拦截），与管理接口准入的 `acl.adminIPs`
  是两回事，后者支持网段（见下文「管理接口」）；
- 写路径落库后即时应用增量到本地快照（写锁串行化，并发不丢更新）；
- 多节点一致性依赖 MySQL 权威源 + 节点重启重新加载（写少读多，可接受短暂不同步）。

### 管理接口（HTTP）

管理接口（ACL 增删查、会话列表，服务器列表除外）按**来源 IP 白名单** `acl.adminIPs` 准入：
未命中返回 403 + `code=1006`（source ip not allowed）；增删直接写 MySQL 并同步应用本地快照。
该白名单与上文「登录 ACL」无关（后者管登录放行，此处管管理接口准入）。

**条目写法**（HTTP `adminGuard` 与 gRPC 管理拦截器共用同一判定，命中任意一条即放行）：

| 写法 | 示例 | 语义 |
|------|------|------|
| 精确 IPv4 | `"127.0.0.1"` | 仅该地址放行 |
| 精确 IPv6 | `"::1"` | 仅该地址放行 |
| IPv4 网段 | `"192.168.1.0/24"` | 段内全部来源放行 |
| IPv6 网段 | `"fd00::/8"` | 段内全部来源放行 |
| 混合 | 精确 + 网段混写 | 命中任意一条即放行 |

```yaml
acl:
  adminIPs:
    - "127.0.0.1"        # 精确
    - "::1"              # 精确 IPv6
    - "192.168.1.0/24"   # 网段（主机位自动归一："192.168.1.128/24" 等价此写法）
```

**判定与边界**：

- **来源**：HTTP 取 `ClientIP()`（固定只信 TCP 对端，`X-Forwarded-For` 伪造绕不过）；
  gRPC 取对端连接地址。`ValidateLoginToken`/`BatchValidateLoginTokens`/Health 在免准入
  名单内，不受此白名单影响。
- **族一致**：条目与来源须同为 IPv4 或 IPv6。来源是 IPv4-mapped IPv6（双栈 socket 的
  `::ffff:10.1.2.3`）先归一为 IPv4 再匹配；「放行所有来源」须写两条 `"0.0.0.0/0"` +
  `"::/0"`（IPv4 条目管不住 IPv6 来源，反之亦然）。
- **fail-closed**：白名单为空 = 拒绝全部管理请求。**条目写错会静默失效**——主机名、
  带端口（`"127.0.0.1:8080"`）、点分掩码（`"192.168.1.0/255.255.255.0"`）、省略写法
  （`"127.1"`）均解析失败，不报错、不告警、不命中任何来源；**配置后务必用实际来源
  验证一次**（白名单内 200、白名单外 403）。
- **热更即时生效**：`acl.adminIPs` 属热放行参数，改文件 10s 内生效，无需重启。
- **反代/SLB 后部署**：ClientIP 恒为反代地址（不信任 XFF），白名单填反代 IP 或其所在
  网段（如 `"10.0.0.0/24"`），或在反代层做来源管控。

gRPC 侧管理类 RPC（当前 proto 未暴露，拦截器为未来新增 RPC 的默认护栏）按对端 IP 走
同一 `acl.adminIPs`。

| 方法 | 路径 | 请求体 | 说明 |
|------|------|--------|------|
| POST | `/api/v1/acl/whitelist` | `{"ip":"1.2.3.4","remark":"...","operator":"gm01"}` | 新增白名单 IP（operator 落库审计，可选；仅纯 IP，网段/CIDR 返回参数错误） |
| DELETE | `/api/v1/acl/whitelist` | `{"ip":"1.2.3.4","operator":"gm01"}` | 删除白名单 IP（operator 仅审计日志） |
| GET | `/api/v1/acl/whitelist` | `?limit=` | 白名单列表 |
| POST | `/api/v1/acl/blacklist` | `{"ip":"1.2.3.4","remark":"...","operator":"gm01"}` | 新增黑名单 IP（落库后 best-effort 踢该 IP 在线连接） |
| DELETE | `/api/v1/acl/blacklist` | `{"ip":"1.2.3.4","operator":"gm01"}` | 删除黑名单 IP |
| GET | `/api/v1/acl/blacklist` | `?limit=` | 黑名单列表 |
| POST | `/api/v1/acl/banned-role` | `{"roleId":"...","reason":"...","operator":"gm01"}` | 封禁角色（落库后 best-effort 踢该账号在线连接） |
| DELETE | `/api/v1/acl/banned-role` | `{"roleId":"...","operator":"gm01"}` | 解除角色封禁 |
| GET | `/api/v1/acl/banned-role` | `?limit=` | 封禁角色列表 |
| GET | `/api/v1/sessions` | `?limit=&sgateId=` | 在线会话列表（读 Redis 会话索引） |
| GET | `/api/v1/sessions/account` | `?accountId=` | 账号 → 在线 sgate 反查 |
| GET | `/api/v1/servers` | - | 服务器列表（读缓存，无需 token） |

业务错误码：`1004` IP 命中黑名单、`1005` 角色被封禁、`1006` 管理接口鉴权失败、`1007` 检测/增删失败。

### gRPC 接口（供 sgate 调用）

协议见 `protocol/loginserver/loginserver.proto`：

| RPC | 说明 |
|-----|------|
| `ValidateLoginToken` | 单次校验 loginToken（sgate LoginGate 过门时调）。携带会话上下文（`sgate_id/conn_id/client_ip`）时写入 Redis 踢人路由索引（TTL 24h），并记录 `last_login_server:{accountId}`（30 天 TTL，供登录 UI 推荐最近登录服务器）；封禁角色在此拦截，`client_ip` 非空时先过 IP 黑名单（命中即拒、不碰 Redis，快照故障 fail-closed） |
| `BatchValidateLoginTokens` | 批量校验（sgate 周期安全网，`loginValidation.batchInterval`）。一次 MGET 预取合并回源，单条失败按 invalid 处理；items 带 `client_ip`，IP 封禁同被周期兜底（踢失败的会话至多一个 batchInterval 后被重校验踢出） |

### 封禁踢人（单向 Kick 模型）

封禁操作与数据 100% 收敛本服务，sgate 退化为纯执行器：

1. HTTP Admin 写 MySQL（权威）→ 应用本地快照；
2. 按会话索引路由出持有目标连接的 sgate，逐台下发 Kick（每台 2s 超时，best-effort，
   失败仅告警计数、不回滚封禁）；纯 IP 走 `sess:ip` 精确索引（索引缺失兜底全量下发），
   账号走 `sess:acct`；
3. sgate 经 etcd `SGATE:{zone}` 自注册，本服务经 `SgateClientPool` 按实例路由；
   内网可达性由系统设置层网段限制收口。

sgate 不反向调用本服务、不存封禁数据；会话索引由 `ValidateLoginToken` 写入，
连接关闭不主动清理（conn hash 24h 自然过期；acct/ip zset 每次登录裁剪 24h
窗口外成员、随活跃登录续期，语义见 `docs/architecture.md` §2）。整体设计见 `docs/architecture.md`。

## 压测

`tools/httpstress` —— HTTP 压测客户端，按轮询分发覆盖全部接口并输出分接口统计：

内置接口注册表（路径与请求体与服务端 dto 对齐）：

| 接口 | 路径 | 请求体 |
|------|------|--------|
| `login` | `/api/v1/login` | `{"openId":"stress-openid","ptid":1}` |
| `version` | `/api/v1/version` | `{}` |
| `validate` | `/api/v1/validate/token` | 真实账号令牌（压测前自动预登录 `/api/v1/login` 获取，命中 token 缓存路径；预登录失败则回退为未命中路径占位凭证） |

| 参数 | 说明 |
|------|------|
| `-base` | 服务基地址，默认 `http://127.0.0.1:10001` |
| `-endpoints` | 压测接口：`all`（默认，三接口轮询混合）或逗号列表 `login,version,validate` 的任意子集 |
| `-c` | 并发连接数（默认 100） |
| `-d` | 压测时长（默认 10s） |
| `-warmup` | 预热时长（默认 2s，预热不计入统计） |

输出整体与每个接口的 ok（2xx）/bad（非 2xx，如准入 503）/failed（传输失败）与
rps/avg/p50/p95/p99/p99.9/max 延迟；压测时长 ≥ 30s 时每 30s 输出一行 progress
（累计量与区间吞吐），用于长时压测观察趋势。

`tools/grpcstress` —— gRPC 压测客户端（ValidateLoginToken）：

| 参数 | 说明 |
|------|------|
| `-target` | gRPC 地址，默认 `127.0.0.1:10002` |
| `-c` | 并发 worker 数（默认 100） |
| `-conn` | 共享连接数（0 = 每 worker 一条连接） |
| `-account-id` / `-login-token` | 请求所用账号/令牌 |
| `-d` / `-warmup` | 压测时长 / 预热时长 |

示例：

```bash
go run ./tools/httpstress -endpoints all -c 100 -d 10s        # 三接口混合
go run ./tools/httpstress -endpoints login -c 100 -d 10s      # 单接口独占
go run ./tools/grpcstress -target 127.0.0.1:10002 -c 100 -d 10s
```

压测前用压测配置启动服务端（关闭准入限流、日志仅 error），得到的吞吐即服务端峰值能力：

```bash
loginserver.exe -conf config\loginserver_stress.yaml -logger config\tlog_stress.yaml
```
