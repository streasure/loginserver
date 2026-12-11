package config

import (
	"context"
	"reflect"
	"strings"

	"github.com/streasure/util/tlog"
	"github.com/streasure/util/uconfig/reload"
)

// NewReloader 构造配置热更组件：每轮经 Load（与启动同一入口，含 ServiceKey
// 派生）整份重拉，内容变化时先比对冷字段——restartRequired 清单任一变更
// 整单拒绝（不登记，config.Get() 恒等于运行现实），放行即 Set 登记（先换
// 后登）并回调 onSwapped（业务侧换后刷新，可 nil）。重载周期由 util
// uconfig/reload 写死 10s，无配置项；加载失败保留旧值下轮重试。
func NewReloader(file string, onSwapped func(*Config)) *reload.Reloader[Config] {
	return reload.New(
		func() (*Config, error) { return Load(file) },
		func(_, new *Config) { swap(new, onSwapped) },
	)
}

// swap 单轮放行处理：以现役 Get() 为基准比对——restartRequired 字段（端口/
// 身份/连接类，构造期冻结给 gin/etcd/Redis/gRPC 注册）任一变更即整单拒绝：
// 不登记，保证 config.Get() 永远等于运行现实（与 sgate handleConfigUpdate
// 的 fail-closed 同款），文件改回即自愈恢复；纯运营参数变更才登记新配置
// （请求期读取点 adminIPs、token 有效期、限速阈值、校验缓存窗口换指针即
// 生效）。
// 比对基准取现役而非 reload 基线：拒绝一轮后基线已前移，回改文件时仍按
// 「与运行现实的差异」正确放行。
func swap(new *Config, onSwapped func(*Config)) {
	if changed := restartRequired(Get(), new); len(changed) > 0 {
		tlog.Warn(context.TODO(), "config update rejected, restart required, changed:%s", strings.Join(changed, ","))
		return
	}
	Set(new)
	if onSwapped != nil {
		onSwapped(new)
	}
}

// restartRequired 列出「构造期定死、换全局指针不生效」且发生变更的配置段：
// 端口/身份/连接类/运行时参数，这些变更必须重启进程才落地。
func restartRequired(old, new *Config) []string {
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
	return changed
}
