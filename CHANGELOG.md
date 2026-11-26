# Changelog

loginserver 服务的版本记录。依赖当前一律本地 `replace`，不做
`replace => require` 切换；首个基线 tag 前的早期历史见 git log。

## [Unreleased]

### Added

- `ValidateLoginTokenWithIP`：gRPC 单条校验与 BatchValidate 先过 IP 黑名单
  （快照 O(1) 短路、不碰 Redis，故障 fail-closed），封禁 IP 纳入周期兜底
  （`fc539fe`）+ 短路单测
- 会话索引踢人路由（`sess:conn/acct/ip`）与 admin 会话查询 API（`c3310e1`），
  `last_login_server` 最近登录记录（`41c48ab`）
- `scripts/e2e_smoke.ps1` 四阶段封禁/踢线冒烟（`6ff7147`）；运维工具
  `grpc_admin`/`grpc_validate_batch`（`74d914c`）
- 架构文档 §8 故障模式（`e5d2922`）；登录接口信任前提声明（`db16ed9`）

### Changed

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
- 删 `RemoveSession` gRPC（`41c48ab`）、死代码与重复逻辑清理
  （`6d9e136`/`2f57b7d`/`ec88b8a`/`13eb411`）
