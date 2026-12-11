package workspace

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"math/bits"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// subnetSize is the prefix length of each network taken from config.SubnetPool.
const subnetSize = 24

// subnetArgs returns `--subnet <prefix>` for `network create`, or nothing when no subnet_pool is set
// (the runtime then picks from its own pools). The chosen /24 overlaps neither an existing network nor
// a host route, so a VPN route (e.g. 192.168.3.0/24 via tun0) is never shadowed by a bridge.
//
// shortcut: two al processes starting at the same moment may pick the same /24; the second
// `network create` then fails and the user retries. Add a retry loop if that shows up in practice.
func (w *Workspace) subnetArgs(ctx context.Context) ([]string, error) {
	if w.p.Config.SubnetPool == "" {
		return nil, nil
	}
	pool, err := netip.ParsePrefix(w.p.Config.SubnetPool)
	if err != nil {
		return nil, fmt.Errorf("subnet_pool: %w", err)
	}
	used, err := w.networkSubnets(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := ReadRoutes(w.p.RouteFile)
	if err != nil {
		return nil, err
	}
	subnet, ok := freeSubnet(pool, append(used, routes...))
	if !ok {
		return nil, fmt.Errorf("subnet_pool %s has no free /%d left: remove unused networks with `%s network prune`", pool, subnetSize, w.p.Runner.Name())
	}
	return []string{"--subnet", subnet.String()}, nil
}

// networkSubnets lists the subnets of all existing networks. Docker reports them under IPAM.Config,
// Podman under subnets.
func (w *Workspace) networkSubnets(ctx context.Context) ([]netip.Prefix, error) {
	ids, err := w.p.Runner.Output(ctx, "network", "ls", "-q")
	if err != nil {
		return nil, err
	}
	if ids == "" {
		return nil, nil
	}
	out, err := w.p.Runner.Output(ctx, append([]string{"network", "inspect"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, err
	}
	var nets []struct {
		IPAM struct {
			Config []struct {
				Subnet string `json:"Subnet"`
			} `json:"Config"`
		} `json:"IPAM"`
		Subnets []struct {
			Subnet string `json:"subnet"`
		} `json:"subnets"`
	}
	if err := json.Unmarshal([]byte(out), &nets); err != nil {
		return nil, fmt.Errorf("parsing network inspect: %w", err)
	}
	var used []netip.Prefix
	for _, n := range nets {
		var subnets []string
		for _, c := range n.IPAM.Config {
			subnets = append(subnets, c.Subnet)
		}
		for _, s := range n.Subnets {
			subnets = append(subnets, s.Subnet)
		}
		for _, s := range subnets {
			if p, err := netip.ParsePrefix(s); err == nil { // IPv6 or empty entries are irrelevant for an IPv4 pool
				used = append(used, p)
			}
		}
	}
	return used, nil
}

// freeSubnet returns the first /24 in pool that overlaps none of used.
func freeSubnet(pool netip.Prefix, used []netip.Prefix) (netip.Prefix, bool) {
	pool = pool.Masked()
	if !pool.Addr().Is4() || pool.Bits() > subnetSize {
		return netip.Prefix{}, false
	}
	start := binary.BigEndian.Uint32(pool.Addr().AsSlice())
	count := uint32(1) << (subnetSize - pool.Bits())
	for i := range count {
		cand := netip.PrefixFrom(netip.AddrFrom4(be4(start+i<<(32-subnetSize))), subnetSize)
		if !overlapsAny(cand, used) {
			return cand, true
		}
	}
	return netip.Prefix{}, false
}

func overlapsAny(p netip.Prefix, used []netip.Prefix) bool {
	return slices.ContainsFunc(used, p.Overlaps)
}

func be4(v uint32) [4]byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b
}

// ReadRoutes parses a Linux /proc/net/route file into the IPv4 prefixes the host routes, without the
// default route (it covers everything and would leave no free subnet). An empty path or a missing
// file (macOS, Windows) yields no routes.
func ReadRoutes(path string) ([]netip.Prefix, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading routes: %w", err)
	}
	var routes []netip.Prefix
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 {
			continue // header
		}
		dst, err1 := hex.DecodeString(f[1])
		mask, err2 := hex.DecodeString(f[7])
		if err1 != nil || err2 != nil || len(dst) != 4 || len(mask) != 4 {
			return nil, fmt.Errorf("%s: malformed line %q", path, line)
		}
		ones := bits.OnesCount32(binary.NativeEndian.Uint32(mask))
		if ones == 0 {
			continue
		}
		// /proc/net/route stores addresses in host byte order.
		addr := netip.AddrFrom4(be4(binary.NativeEndian.Uint32(dst)))
		routes = append(routes, netip.PrefixFrom(addr, ones).Masked())
	}
	return routes, nil
}
