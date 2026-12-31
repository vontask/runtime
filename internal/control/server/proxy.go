package server

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// locate replaces the address of a trusted proxy with that of the caller it forwarded. Everything behind it, from token
// limits to the audit log, then sees one address. Without trusted proxies the header is ignored, because any caller can
// send it.
func locate(proxies []netip.Prefix, next http.Handler) http.Handler {
	if len(proxies) == 0 {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if caller, found := trace(proxies, r); found {
			forwarded := r.WithContext(r.Context())
			forwarded.RemoteAddr = net.JoinHostPort(caller.String(), "0")

			r = forwarded
		}

		next.ServeHTTP(w, r)
	})
}

// trace walks the chain from the nearest hop and stops at the first address that is not a trusted proxy. Everything
// before that one is the caller's own claim.
func trace(proxies []netip.Prefix, r *http.Request) (netip.Addr, bool) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)

	if err != nil {
		return netip.Addr{}, false
	}

	trusted := func(address netip.Addr) bool {
		return slices.ContainsFunc(proxies, func(network netip.Prefix) bool {
			return network.Contains(address)
		})
	}

	caller := peer.Addr().Unmap().WithZone("")

	if !trusted(caller) {
		return netip.Addr{}, false
	}

	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")

	for _, hop := range slices.Backward(hops) {
		address, err := netip.ParseAddr(strings.TrimSpace(hop))

		if err != nil {
			break
		}

		caller = address.Unmap().WithZone("")

		if !trusted(caller) {
			break
		}
	}

	return caller, true
}
