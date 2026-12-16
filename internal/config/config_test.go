package config

import (
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/streasure/util/component"
	"github.com/streasure/util/uconfig"
)

// TestLoadConfigDerivesServiceKey 冒烟：样例 yaml 可解析，派生服务键可用。
func TestLoadConfigDerivesServiceKey(t *testing.T) {
	cfg, err := LoadConfig(component.NewContainer(), filepath.Join("..", "..", "config", "loginserver.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ServiceKey() == "" {
		t.Fatal("ServiceKey must be derived, got empty")
	}
}

// TestLoadConfigStressSmoke 压测配置可解析（同上口径，防样例文件键名漂移）
func TestLoadConfigStressSmoke(t *testing.T) {
	cfg, err := uconfig.Load[Config](filepath.Join("..", "..", "config", "loginserver_stress.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig stress: %v", err)
	}
	if cfg.ServiceKey() == "" {
		t.Fatal("ServiceKey must be derived, got empty")
	}
}

// TestAdminIPAllowed 白名单匹配口径：精确 IP 与 CIDR 网段均支持，网段内命中、
// 网段外拒绝；前缀主机位自动归一（"192.168.1.1/24" 等价 "192.168.1.0/24"）；
// 非法串解析失败不命中任何来源（fail-closed）；空白名单一律拒绝；
// IPv4-mapped IPv6 来源 Unmap 归一后匹配。
func TestAdminIPAllowed(t *testing.T) {
	cases := []struct {
		name  string
		ips   []string
		src   string
		allow bool
	}{
		{"空名单拒绝", nil, "127.0.0.1", false},
		{"精确命中", []string{"127.0.0.1"}, "127.0.0.1", true},
		{"精确未命中", []string{"127.0.0.1"}, "10.0.0.1", false},
		{"网段内命中", []string{"192.168.1.0/24"}, "192.168.1.42", true},
		{"网段边界命中", []string{"192.168.1.0/24"}, "192.168.1.255", true},
		{"网段外拒绝", []string{"192.168.1.0/24"}, "192.168.2.1", false},
		{"混合条目网段命中", []string{"127.0.0.1", "10.0.0.0/8"}, "10.20.30.40", true},
		{"混合条目精确命中", []string{"127.0.0.1", "10.0.0.0/8"}, "127.0.0.1", true},
		{"主机位非 0 自动归一", []string{"192.168.1.128/24"}, "192.168.1.1", true},
		{"非法串不命中", []string{"not-an-ip"}, "127.0.0.1", false},
		{"IPv4-mapped 来源归一", []string{"10.0.0.0/8"}, "::ffff:10.1.2.3", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &AclConfig{AdminIPs: tc.ips}
			ip, err := netip.ParseAddr(tc.src)
			if err != nil {
				t.Fatalf("parse src %q: %v", tc.src, err)
			}
			if got := a.AdminIPAllowed(ip); got != tc.allow {
				t.Fatalf("AdminIPAllowed(%q) = %v, want %v", tc.src, got, tc.allow)
			}
		})
	}
}
