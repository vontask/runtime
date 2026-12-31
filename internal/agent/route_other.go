//go:build !linux && !windows

package agent

import (
	"net"
	"net/netip"
)

// readRoutes returns the networks this machine is attached to. Docker runs in a virtual machine on these systems, so
// routes beyond them rarely matter.
func readRoutes() ([]netip.Prefix, error) {
	addresses, err := net.InterfaceAddrs()

	if err != nil {
		return nil, err
	}

	var routes []netip.Prefix

	for _, address := range addresses {
		if route, err := netip.ParsePrefix(address.String()); err == nil && route.Addr().Is4() {
			routes = append(routes, route)
		}
	}

	return routes, nil
}
