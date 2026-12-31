package agent

import (
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// readRoutes returns the machine's IPv4 destinations.
func readRoutes() ([]netip.Prefix, error) {
	var table *windows.MibIpForwardTable2

	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return nil, err
	}

	defer windows.FreeMibTable(unsafe.Pointer(table))

	rows := table.Rows()
	routes := make([]netip.Prefix, len(rows))

	for index := range rows {
		prefix := &rows[index].DestinationPrefix
		destination := (*windows.RawSockaddrInet4)(unsafe.Pointer(&prefix.Prefix))

		routes[index] = netip.PrefixFrom(netip.AddrFrom4(destination.Addr), int(prefix.PrefixLength))
	}

	return routes, nil
}
