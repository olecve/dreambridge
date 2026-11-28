package tui

import (
	"net"
	"sort"
)

// LANAddrs returns this machine's IPv4 addresses on network interfaces that
// are up, excluding loopback. These are the addresses other devices use to
// reach dreambridge.
func LANAddrs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, ip.String())
		}
	}
	// Private LAN addresses first: they are what a phone on Wi-Fi uses.
	sort.SliceStable(out, func(i, j int) bool {
		return net.ParseIP(out[i]).IsPrivate() && !net.ParseIP(out[j]).IsPrivate()
	})
	return out
}
