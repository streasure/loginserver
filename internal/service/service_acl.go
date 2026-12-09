package service

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/dmodel"
	"github.com/streasure/loginserver/internal/rmodel"
	"github.com/streasure/util/component"
	"github.com/streasure/util/tlog"
	"golang.org/x/sync/singleflight"
)

// ErrIPBlacklisted 登录 IP 命中黑名单
var ErrIPBlacklisted = errors.New("ip blacklisted")

// ErrRoleBanned 角色已被封禁
var ErrRoleBanned = errors.New("role banned")

// aclData 全量 ACL 内存快照（白名单/黑名单/封禁角色）。
// IP 条目一律为规范化纯 IP 键，精确匹配（O(1) 查；不支持网段/CIDR）。
type aclData struct {
	white map[string]struct{}
	black map[string]struct{}
	roles map[string]struct{}
}

func newAclData() *aclData {
	return &aclData{
		white: make(map[string]struct{}),
		black: make(map[string]struct{}),
		roles: make(map[string]struct{}),
	}
}

func (d *aclData) clone() *aclData {
	n := newAclData()
	for k := range d.white {
		n.white[k] = struct{}{}
	}
	for k := range d.black {
		n.black[k] = struct{}{}
	}
	for k := range d.roles {
		n.roles[k] = struct{}{}
	}
	return n
}

// AclService 黑白名单/封禁角色/服务器列表服务。
//
// ACL（白/黑名单/封禁角色）读写模型——进程内全量快照，不设 Redis/回源读层：
//   - Start 阶段从 MySQL 全量加载快照（白/黑名单/封禁角色），加载失败即启动失败（fail-fast）
//   - 读路径：快照查询（零存储依赖，O(1) 纯 IP 精确匹配）；MySQL 抖动不阻断登录/校验
//   - 写路径：MySQL 落库 → 本地快照即时应用（mu 串行化，本节点立即生效）
//   - 多节点同步：依赖 MySQL 权威源 + 节点重启重新加载（写少读多，可接受短暂不同步）。
//     当前无 gen 版本号轮询/写后广播，跨节点新鲜度以对端重启为界——如需收敛加速，
//     正解是事件驱动触发已有 reload()（保持读路径本地），而非把读改成回源
//
// 服务器列表（servers）单独一层：Redis per-key 缓存（TTL 见 cfg.Acl.CacheTtl，
// 经 GetServersCacheTTL 取用）优先，miss 经 sf singleflight 合并回源 MySQL。
//
// 存储依赖不内嵌为字段：Redis 访问经 rmodel.GetRepo()（组合根构建登记）、
// 缓存 TTL 经 GetServersCacheTTL()（NewAclService 装配时登记）取用。
type AclService struct {
	component.BaseComponent
	snap atomic.Pointer[aclData] // 全量快照（写路径原子替换）
	mu   sync.Mutex              // 串行化快照写路径（apply）
	sf   singleflight.Group      // servers 回源合并
}

// defaultAcl 组合根装配的 ACL 服务实例（NewAclService 构造时自动登记）。
// HTTP handler 经 GetAclService 取用，不再向 Handler 逐字段绑定服务。
var defaultAcl atomic.Pointer[AclService]

// GetAclService 返回组合根装配的 ACL 服务（未装配返回 nil）。
func GetAclService() *AclService { return defaultAcl.Load() }

// serversCacheTTL 服务器列表 Redis 缓存 TTL（cfg.Acl.CacheTtl）。组合根经
// NewAclService 装配时登记，ServerList 经 GetServersCacheTTL 取用——与 repo
// 同为取用组合根装配的依赖，不内嵌为 AclService 字段。
var serversCacheTTL atomic.Int64

// GetServersCacheTTL 返回登记的服务器列表缓存 TTL（未装配返回 0，ServerList 视为不写缓存）。
func GetServersCacheTTL() time.Duration {
	return time.Duration(serversCacheTTL.Load())
}

// NewAclService 构造 ACL 服务：登记服务器列表缓存 TTL（配置由组合根显式下发）。
// 快照加载在组件 Start（两阶段容器保证此时 MySQL 已建连），失败即失败启动。
// 构造即登记为默认实例（GetAclService 取用）。
func NewAclService(cfg *config.Config) *AclService {
	serversCacheTTL.Store(int64(cfg.Acl.CacheTtl))
	s := &AclService{}
	defaultAcl.Store(s)
	return s
}

func (s *AclService) Name() string { return "acl service" }

// Start 组件启动：全量加载快照，失败即失败启动。
// 放 Start 而非 Init：容器两阶段（全部组件 Init 完成才进入 Start）保证此时
// ugorm/uredis 已建连，快照加载天然等到 MySQL 就绪，无需用 Order/Add 顺序
// 表达「须在 gorm 之后」的依赖；Start 失败与 Init 失败同为回滚全部已初始化
// 组件后退出，fail-fast 语义等价（业务组件 Add 仍先于 rpc/ugin，失败时
// 对外监听尚未开始，零服务窗口）。
func (s *AclService) Start() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.reload(ctx); err != nil {
		return fmt.Errorf("acl snapshot start: %w", err)
	}
	if d := s.snap.Load(); d != nil {
		tlog.Info(ctx, "acl snapshot loaded white:%d black:%d roles:%d", len(d.white), len(d.black), len(d.roles))
	}
	return nil
}

// CheckLoginIP 登录 IP 检测：白名单放行（跳过黑名单），命中黑名单返回 ErrIPBlacklisted
func (s *AclService) CheckLoginIP(ctx context.Context, clientIP string) error {
	if clientIP == "" {
		// 空 IP 无法比对黑名单（fail-open）：正常链路 sgate 恒带 IP（"unknown" 兜底），
		// 走到这里说明上游取 IP 失败，留痕便于发现链路异常
		tlog.Warn(ctx, "acl check login ip skipped: empty client ip")
		return nil
	}
	white, err := s.IsWhitelistedIP(ctx, clientIP)
	if err != nil {
		return err
	}
	if white {
		return nil
	}
	black, err := s.IsBlacklistedIP(ctx, clientIP)
	if err != nil {
		return err
	}
	if black {
		return ErrIPBlacklisted
	}
	return nil
}

// CheckRole 封禁角色检测：命中返回 ErrRoleBanned
func (s *AclService) CheckRole(ctx context.Context, roleID string) error {
	if roleID == "" {
		return nil
	}
	banned, err := s.IsRoleBanned(ctx, roleID)
	if err != nil {
		return err
	}
	if banned {
		return ErrRoleBanned
	}
	return nil
}

// IsWhitelistedIP 查询 IP 是否在白名单（快照读，纯 IP 精确匹配）。
func (s *AclService) IsWhitelistedIP(ctx context.Context, ip string) (bool, error) {
	key, ok := aclAddrKey(ip)
	if !ok {
		return false, nil
	}
	d, err := s.snapshot(ctx)
	if err != nil {
		return false, err
	}
	_, hit := d.white[key]
	return hit, nil
}

// IsBlacklistedIP 查询 IP 是否在黑名单（快照读，纯 IP 精确匹配）。
func (s *AclService) IsBlacklistedIP(ctx context.Context, ip string) (bool, error) {
	key, ok := aclAddrKey(ip)
	if !ok {
		return false, nil
	}
	d, err := s.snapshot(ctx)
	if err != nil {
		return false, err
	}
	_, hit := d.black[key]
	return hit, nil
}

// IsRoleBanned 查询角色是否被封禁（快照读，零存储依赖）
func (s *AclService) IsRoleBanned(ctx context.Context, roleID string) (bool, error) {
	if roleID == "" {
		return false, nil
	}
	d, err := s.snapshot(ctx)
	if err != nil {
		return false, err
	}
	_, hit := d.roles[roleID]
	return hit, nil
}

// ListWhiteIPs 白名单列表（直查 MySQL，limit<=0 不限制；管理列表接口用）
func (s *AclService) ListWhiteIPs(ctx context.Context, limit int) ([]dmodel.WhitelistIP, error) {
	return dmodel.ListWhitelistIP(ctx, limit)
}

// ListBlackIPs 黑名单列表（直查 MySQL，limit<=0 不限制）
func (s *AclService) ListBlackIPs(ctx context.Context, limit int) ([]dmodel.BlacklistIP, error) {
	return dmodel.ListBlacklistIP(ctx, limit)
}

// ListBannedRoles 封禁角色列表（直查 MySQL，limit<=0 不限制）
func (s *AclService) ListBannedRoles(ctx context.Context, limit int) ([]dmodel.BannedRole, error) {
	return dmodel.ListBannedRoles(ctx, limit)
}

// AddWhiteIP 写入白名单（仅纯 IP）：落库后本地快照即时应用
func (s *AclService) AddWhiteIP(ctx context.Context, ip, remark, operator string) error {
	norm, ok := normalizeAclIP(ip)
	if !ok {
		return dmodel.ErrInvalidIP
	}
	if err := dmodel.AddWhitelistIP(ctx, norm, remark, operator); err != nil {
		return err
	}
	tlog.Info(ctx, "acl add whitelist ip:%s operator:%s", norm, operator)
	s.applyWhiteIP(norm, true)
	return nil
}

// RemoveWhiteIP 删除白名单（仅纯 IP）：落库后本地快照即时应用
func (s *AclService) RemoveWhiteIP(ctx context.Context, ip, operator string) error {
	norm, ok := normalizeAclIP(ip)
	if !ok {
		return dmodel.ErrInvalidIP
	}
	if _, err := dmodel.DelWhitelistIP(ctx, norm); err != nil {
		return err
	}
	tlog.Info(ctx, "acl remove whitelist ip:%s operator:%s", norm, operator)
	s.applyWhiteIP(norm, false)
	return nil
}

// AddBlackIP 写入黑名单（仅纯 IP）
func (s *AclService) AddBlackIP(ctx context.Context, ip, remark, operator string) error {
	norm, ok := normalizeAclIP(ip)
	if !ok {
		return dmodel.ErrInvalidIP
	}
	if err := dmodel.AddBlacklistIP(ctx, norm, remark, operator); err != nil {
		return err
	}
	tlog.Info(ctx, "acl add blacklist ip:%s operator:%s", norm, operator)
	s.applyBlackIP(norm, true)
	// 先落权威库、再 best-effort 踢在线连接（2s 超时/台，失败不回滚）。
	kickIPAfterBan(ctx, rmodel.GetRepo(), norm)
	return nil
}

// RemoveBlackIP 删除黑名单（仅纯 IP）
func (s *AclService) RemoveBlackIP(ctx context.Context, ip, operator string) error {
	norm, ok := normalizeAclIP(ip)
	if !ok {
		return dmodel.ErrInvalidIP
	}
	if _, err := dmodel.DelBlacklistIP(ctx, norm); err != nil {
		return err
	}
	tlog.Info(ctx, "acl remove blacklist ip:%s operator:%s", norm, operator)
	s.applyBlackIP(norm, false)
	return nil
}

// AddBannedRole 封禁角色（HTTP Admin 调用）
func (s *AclService) AddBannedRole(ctx context.Context, roleID, reason, operator string) error {
	if roleID == "" {
		return dmodel.ErrInvalidRoleID
	}
	if err := dmodel.AddBannedRole(ctx, roleID, reason, operator); err != nil {
		return err
	}
	tlog.Info(ctx, "acl add banned role:%s operator:%s", roleID, operator)
	s.applyRole(roleID, true)
	// 先落权威库、再 best-effort 踢在线连接（2s 超时/台，失败不回滚）
	kickAccountAfterBan(ctx, rmodel.GetRepo(), roleID)
	return nil
}

// RemoveBannedRole 解除角色封禁（HTTP Admin 调用）
func (s *AclService) RemoveBannedRole(ctx context.Context, roleID, operator string) error {
	if roleID == "" {
		return dmodel.ErrInvalidRoleID
	}
	if _, err := dmodel.DelBannedRole(ctx, roleID); err != nil {
		return err
	}
	tlog.Info(ctx, "acl remove banned role:%s operator:%s", roleID, operator)
	s.applyRole(roleID, false)
	return nil
}

// ServerList 服务器列表（Redis 缓存优先，miss 单飞回源 MySQL）
func (s *AclService) ServerList(ctx context.Context) ([]dmodel.ServerInfo, error) {
	repo := rmodel.GetRepo()
	if list, ok := repo.GetServersCache(ctx); ok {
		return list, nil
	}
	v, err, _ := s.sf.Do("servers", func() (any, error) {
		loaderCtx := context.WithoutCancel(ctx)
		if list, ok := repo.GetServersCache(loaderCtx); ok {
			return list, nil
		}
		list, err := dmodel.ListServers(loaderCtx)
		if err != nil {
			return nil, err
		}
		// TTL 未装配（0）时跳过写缓存：redis EX 0 为永不过期，不能落键
		if ttl := GetServersCacheTTL(); ttl > 0 {
			if err := repo.SetServersCache(loaderCtx, list, ttl); err != nil {
				tlog.Warn(loaderCtx, "acl: set server list cache failed err:%v", err)
			}
		}
		return list, nil
	})
	if err != nil {
		return nil, err
	}
	list, _ := v.([]dmodel.ServerInfo)
	return list, nil
}

// snapshot 返回当前快照；未初始化（组件 Start 前的极早请求/单测）时同步加载一次
func (s *AclService) snapshot(ctx context.Context) (*aclData, error) {
	if d := s.snap.Load(); d != nil {
		return d, nil
	}
	if err := s.reload(ctx); err != nil {
		return nil, err
	}
	if d := s.snap.Load(); d != nil {
		return d, nil
	}
	return nil, errors.New("acl snapshot unavailable")
}

// apply 写路径公共段：写锁内 clone 快照、应用增量、原子替换。
// 并发写者经 mu 串行化，后者 clone 到前者结果，不丢更新。
func (s *AclService) apply(mutate func(*aclData)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := newAclData()
	if old := s.snap.Load(); old != nil {
		next = old.clone()
	}
	mutate(next)
	s.snap.Store(next)
}

// applyWhiteIP 白名单增删落地到本地快照（id 为规范化后的纯 IP）
func (s *AclService) applyWhiteIP(id string, add bool) {
	s.apply(func(d *aclData) {
		applyIPExact(d.white, id, add)
	})
}

// applyBlackIP 黑名单增删落地到本地快照
func (s *AclService) applyBlackIP(id string, add bool) {
	s.apply(func(d *aclData) {
		applyIPExact(d.black, id, add)
	})
}

// applyRole 封禁角色增删落地到本地快照
func (s *AclService) applyRole(roleID string, add bool) {
	s.apply(func(d *aclData) {
		if add {
			d.roles[roleID] = struct{}{}
		} else {
			delete(d.roles, roleID)
		}
	})
}

// reload 全量重载快照（从 MySQL 加载全部白/黑名单/封禁角色）
func (s *AclService) reload(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	loaderCtx := context.WithoutCancel(ctx)
	whiteRows, err := dmodel.ListWhitelistIP(loaderCtx, 0)
	if err != nil {
		return err
	}
	blackRows, err := dmodel.ListBlacklistIP(loaderCtx, 0)
	if err != nil {
		return err
	}
	roleRows, err := dmodel.ListBannedRoles(loaderCtx, 0)
	if err != nil {
		return err
	}
	d := newAclData()
	for _, row := range whiteRows {
		key, ok := aclAddrKey(row.IP)
		if !ok {
			tlog.Warn(loaderCtx, "acl reload skip non-ip whitelist entry ip:%s", row.IP)
			continue
		}
		d.white[key] = struct{}{}
	}
	for _, row := range blackRows {
		key, ok := aclAddrKey(row.IP)
		if !ok {
			tlog.Warn(loaderCtx, "acl reload skip non-ip blacklist entry ip:%s", row.IP)
			continue
		}
		d.black[key] = struct{}{}
	}
	for _, row := range roleRows {
		d.roles[row.RoleID] = struct{}{}
	}
	s.snap.Store(d)
	return nil
}

// normalizeAclIP 规范化纯 IP（委托 dmodel.NormalizeIP，单一实现；网段/CIDR 非法）。
// 非法返回 ok=false。
func normalizeAclIP(ip string) (string, bool) {
	norm, err := dmodel.NormalizeIP(ip)
	if err != nil {
		return "", false
	}
	return norm, true
}

// aclAddrKey 解析查询/入库参数为规范 IP 键（仅接受纯 IP；
// 与 dmodel.NormalizeIP 同一 netip 口径，保证写入键与查询键等值匹配）。
// 网段/CIDR/非法串返回 ok=false。
func aclAddrKey(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", false
	}
	return addr.String(), true
}

// applyIPExact 纯 IP 条目增删（reload 与写路径共用同一键口径）。
func applyIPExact(exact map[string]struct{}, id string, add bool) {
	if add {
		exact[id] = struct{}{}
	} else {
		delete(exact, id)
	}
}
