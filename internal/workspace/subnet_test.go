package workspace

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFreeSubnet(t *testing.T) {
	t.Parallel()
	pfx := netip.MustParsePrefix
	tests := []struct {
		name   string
		pool   string
		used   []netip.Prefix
		want   string
		wantOK bool
	}{
		{name: "empty pool start", pool: "172.16.0.0/12", want: "172.16.0.0/24", wantOK: true},
		{name: "skips used /16", pool: "172.16.0.0/12", used: []netip.Prefix{pfx("172.16.0.0/16")}, want: "172.17.0.0/24", wantOK: true},
		{name: "skips overlapping route", pool: "192.168.0.0/22", used: []netip.Prefix{pfx("192.168.0.0/24"), pfx("192.168.1.128/25")}, want: "192.168.2.0/24", wantOK: true},
		{name: "unmasked pool", pool: "10.200.5.7/16", want: "10.200.0.0/24", wantOK: true},
		{name: "exhausted", pool: "192.168.3.0/24", used: []netip.Prefix{pfx("192.168.0.0/16")}},
		{name: "pool smaller than /24", pool: "192.168.3.0/25"},
		{name: "ipv6 pool", pool: "fd00::/64"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := freeSubnet(pfx(tc.pool), tc.used)
			if ok != tc.wantOK || (ok && got.String() != tc.want) {
				t.Errorf("freeSubnet(%s, %v) = %s, %v, want %s, %v", tc.pool, tc.used, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestReadRoutes(t *testing.T) {
	t.Parallel()
	// Default routes via tun0 and wlan, 192.168.0.0/20 on a bridge, 172.31.1.0/24 on tun0 (little-endian hex).
	content := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"tun0\t00000000\t01011FAC\t0003\t0\t0\t50\t00000000\t0\t0\t0\n" +
		"br-1\t0000A8C0\t00000000\t0001\t0\t0\t0\t00F0FFFF\t0\t0\t0\n" +
		"tun0\t00011FAC\t00000000\t0001\t0\t0\t50\t00FFFFFF\t0\t0\t0\n"
	path := filepath.Join(t.TempDir(), "route")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRoutes(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{netip.MustParsePrefix("192.168.0.0/20"), netip.MustParsePrefix("172.31.1.0/24")}
	if !slices.Equal(got, want) {
		t.Errorf("ReadRoutes = %v, want %v", got, want)
	}
	if got, err := ReadRoutes(filepath.Join(t.TempDir(), "missing")); err != nil || got != nil {
		t.Errorf("ReadRoutes(missing) = %v, %v, want nil, nil", got, err)
	}
}

func TestRunWithSubnetPool(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "docker", true)
	f.ws.p.Config.SubnetPool = "172.16.0.0/12"
	routes := filepath.Join(f.root, "route")
	route := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\n" +
		"tun0\t000010AC\t00000000\t0001\t0\t0\t50\t0000FFFF\n" // 172.16.0.0/16 routed by the VPN
	if err := os.WriteFile(routes, []byte(route), 0o644); err != nil {
		t.Fatal(err)
	}
	f.ws.p.RouteFile = routes
	created := map[string]bool{}
	f.runner.reply = func(call string) (string, error) {
		switch {
		case call == "network ls -q":
			return "a b", nil
		case call == "network inspect a b":
			// Docker shape for a, Podman shape for b, plus networks al created earlier in this run.
			subnets := `[{"IPAM":{"Config":[{"Subnet":"172.17.0.0/16"}]}},{"subnets":[{"subnet":"172.18.0.0/24"},{"subnet":"fd00::/64"}]}`
			if created["egress"] {
				subnets += `,{"IPAM":{"Config":[{"Subnet":"172.18.1.0/24"}]}}`
			}
			return subnets + "]", nil
		case call == "network inspect "+egressNetwork && !created["egress"]:
			return "", errors.New("no such network")
		case strings.HasPrefix(call, "network create") && strings.HasSuffix(call, egressNetwork):
			created["egress"] = true
		}
		return "", nil
	}
	if err := f.ws.Run(t.Context(), RunOptions{}); err != nil {
		t.Fatal(err)
	}
	tr := f.transcript()
	for _, want := range []string{
		"network create --subnet 172.18.1.0/24 airlock-egress",
		"network create --internal --label airlock.key=KEY --subnet 172.18.2.0/24 airlock-KEY-RAND",
	} {
		if !strings.Contains(tr, want) {
			t.Errorf("transcript lacks %q:\n%s", want, tr)
		}
	}
}
