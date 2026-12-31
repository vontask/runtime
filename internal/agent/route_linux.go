package agent

import (
	"net/netip"
	"syscall"
)

// readRoutes returns the IPv4 destinations in every routing table, because VPN clients often use one of their own.
func readRoutes() ([]netip.Prefix, error) {
	content, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_INET)

	if err != nil {
		return nil, err
	}

	messages, err := syscall.ParseNetlinkMessage(content)

	if err != nil {
		return nil, err
	}

	var routes []netip.Prefix

	for index := range messages {
		message := &messages[index]

		if message.Header.Type != syscall.RTM_NEWROUTE || len(message.Data) < syscall.SizeofRtMsg {
			continue
		}

		attributes, err := syscall.ParseNetlinkRouteAttr(message)

		if err != nil {
			return nil, err
		}

		// The second byte of the header is the destination's prefix length.
		length := int(message.Data[1])

		for _, attribute := range attributes {
			address, valid := netip.AddrFromSlice(attribute.Value)

			if attribute.Attr.Type == syscall.RTA_DST && valid {
				routes = append(routes, netip.PrefixFrom(address, length))
			}
		}
	}

	return routes, nil
}
