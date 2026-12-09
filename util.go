package main

import (
	"log"
	"net"
	"net/netip"
	"strings"
)

// parseInterfaces parses a comma separated list of addresses (with or
// without port) and returns a de-duplicated list of host:port strings,
// using the -port flag when no port is specified.
func parseInterfaces(spec string) []string {
	var inter []string
	uniq := make(map[string]bool)

	for _, host := range strings.Split(spec, ",") {
		if len(host) == 0 {
			continue
		}
		ip, port, err := net.SplitHostPort(host)
		if err != nil {
			switch {
			case strings.Contains(err.Error(), "missing port in address"):
				// 127.0.0.1
				ip = host
			case strings.Contains(err.Error(), "too many colons in address") &&
				// [a:b::c]
				strings.LastIndex(host, "]") == len(host)-1:
				ip = host[1 : len(host)-1]
				port = ""
			case strings.Contains(err.Error(), "too many colons in address"):
				// a:b::c
				ip = host
				port = ""
			default:
				log.Fatalf("Could not parse %s: %s\n", host, err)
			}
		}
		if len(port) == 0 {
			port = *flagport
		}
		host = net.JoinHostPort(ip, port)
		if uniq[host] {
			continue
		}
		uniq[host] = true

		inter = append(inter, host)
	}

	return inter
}

// setServerInfoIP sets the server ID and IP (if not already set) from
// the first non-localhost interface.
func setServerInfoIP(inter []string) {
	for _, host := range inter {
		ip, _, err := net.SplitHostPort(host)
		if err != nil {
			continue
		}

		// default to the first interfaces
		// todo: skip 127.0.0.1 and ::1 ?

		if ip != "127.0.0.1" {
			if len(serverInfo.ID) == 0 {
				serverInfo.ID = ip
			}
			if len(serverInfo.IP) == 0 {
				serverInfo.IP = ip
			}
			return
		}
	}
}

// enumerateAddrs returns the loopback and global unicast addresses
// currently configured on the host, as a comma separated list.
func enumerateAddrs() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		log.Printf("could not list interface addresses: %s", err)
	}
	ips := make([]string, 0)
	for _, addr := range addrs {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr()
		if !(ip.IsLoopback() || ip.IsGlobalUnicast()) {
			continue
		}
		ips = append(ips, ip.String())
	}
	return strings.Join(ips, ",")
}
