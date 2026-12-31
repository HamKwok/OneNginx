package platform

import (
	"net"
	"os"
	"strings"
)

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

// IPv6Supported 探测当前内核是否可用 IPv6 套接字。
func IPv6Supported() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// LanIPv6 返回首选局域网/公网 IPv6 地址（优先公网，其次 ULA）。
func LanIPv6() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	ula := ""
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP
			if ip.To4() != nil || !ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() {
				continue
			}
			if isULA(ip) {
				if ula == "" {
					ula = ip.String()
				}
				continue
			}
			return ip.String()
		}
	}
	return ula
}

func isULA(ip net.IP) bool {
	v16 := ip.To16()
	return v16 != nil && (v16[0]&0xfe) == 0xfc
}

// LanIP 返回首选局域网 IPv4 地址。
func LanIP() string {
	_, ip := detectInterfaces()
	return ip
}

func isPrivateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 10 ||
		(v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) ||
		(v4[0] == 192 && v4[1] == 168)
}

func detectInterfaces() ([]NetInterface, string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []NetInterface{}, "127.0.0.1"
	}
	result := []NetInterface{}
	lanIP := ""
	fallback := ""
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		ipv4, ipv6 := "", ""
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				if v4 := ipnet.IP.To4(); v4 != nil && !v4.IsLoopback() {
					if ipv4 == "" {
						ipv4 = v4.String()
						if lanIP == "" && isPrivateIPv4(v4) {
							lanIP = ipv4
						}
						if fallback == "" {
							fallback = ipv4
						}
					}
				} else if v6 := ipnet.IP.To16(); v6 != nil && ipnet.IP.To4() == nil &&
					ipnet.IP.IsGlobalUnicast() && !ipnet.IP.IsLinkLocalUnicast() {
					if ipv6 == "" {
						ipv6 = ipnet.IP.String()
					}
				}
			}
		}
		if ipv4 == "" && ipv6 == "" && strings.HasPrefix(strings.ToLower(iface.Name), "lo") {
			continue
		}
		result = append(result, NetInterface{Name: iface.Name, IPv4: ipv4, IPv6: ipv6})
	}
	if lanIP == "" {
		lanIP = fallback
	}
	if lanIP == "" {
		lanIP = "127.0.0.1"
	}
	return result, lanIP
}
