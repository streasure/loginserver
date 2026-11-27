package component

import (
	"fmt"

	"github.com/streasure/loginserver/internal/config"

	"github.com/streasure/util/netutil"
	"github.com/streasure/util/uetcd"
)

// NewEtcdComponent 创建 etcd 注册中心组件（cfg 由组合根显式下发）。
// 服务身份与通告地址直接从 config 构建，不依赖其他组件。
func NewEtcdComponent(cfg *config.Config) (*uetcd.Component, error) {
	if len(cfg.Etcd.Endpoints) == 0 {
		return nil, fmt.Errorf("etcd endpoints is empty")
	}

	serviceKey := cfg.LoginServerKey
	advertiseAddr := netutil.LocalIP() + netutil.PortAddr(cfg.Ports.GrpcServiceAddr)

	comp := uetcd.New(uetcd.ComponentConfig{
		Etcd: cfg.Uetcd(),
		Registration: uetcd.RegistrationConfig{
			ServiceID:  serviceKey,
			InstanceID: cfg.ServerId,
			Address:    advertiseAddr,
			LeaseTTL:   cfg.Etcd.LeaseTTL,
		},
		Discovery: uetcd.DiscoveryConfig{
			ServiceID: serviceKey,
		},
	})
	return comp, nil
}
