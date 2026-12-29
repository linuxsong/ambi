package netimage

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"syscall"

	"github.com/linuxsong/ambi/core"
)

var (
	blockedIPv4Prefixes = [...]netip.Prefix{
		netip.PrefixFrom(netip.AddrFrom4([4]byte{0, 0, 0, 0}), 8),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 0, 0, 0}), 24),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 0, 2, 0}), 24),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 88, 99, 0}), 24),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 18, 0, 0}), 15),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 51, 100, 0}), 24),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{203, 0, 113, 0}), 24),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{240, 0, 0, 0}), 4),
	}

	globalUnicastIPv6Prefix = netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20}), 3)

	blockedIPv6Prefixes = [...]netip.Prefix{
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x01, 0x00, 0x00}), 32),             // 2001::/32 (Teredo)
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x01, 0x00, 0x02, 0x00, 0x00}), 48), // 2001:2::/48 (Benchmarking)
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x01, 0x00, 0x10}), 28),             // 2001:10::/28 (ORCHID)
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x01, 0x00, 0x20}), 28),             // 2001:20::/28 (ORCHIDv2)
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8}), 32),             // 2001:db8::/32 (Documentation)
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x20, 0x02}), 16),                         // 2002::/16 (6to4)
		netip.PrefixFrom(netip.AddrFrom16([16]byte{0x3f, 0xff, 0x00}), 20),                   // 3fff::/20 (RFC 9637 Documentation)
	}
)

func checkTransportHostPolicy(policy HostPolicy, usingDefaultTransport, supportsPublicHostPolicy bool) error {
	if policy != HostPolicyAny && usingDefaultTransport && !supportsPublicHostPolicy {
		return fmt.Errorf("netimage: %s requires a custom Transport on this platform: %w", policy, core.ErrUnsupported)
	}
	return nil
}

func validateURLHostPolicy(u *url.URL, policy HostPolicy) error {
	if policy == HostPolicyAny {
		return nil
	}
	if u == nil {
		return ErrHostBlocked
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || !isAllowedPublicHostASCII(host) {
		return ErrHostBlocked
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ErrHostBlocked
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !isPublicRoutableAddr(addr) {
			return ErrHostBlocked
		}
		return nil
	}
	lastLabel := host
	if dot := strings.LastIndexByte(host, '.'); dot >= 0 {
		lastLabel = host[dot+1:]
	}
	if isNumericOrHexIPv4Label(lastLabel) {
		return ErrHostBlocked
	}
	return nil
}

func isAllowedPublicHostASCII(host string) bool {
	for i := range len(host) {
		b := host[i]
		isAlpha := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		isDigit := b >= '0' && b <= '9'
		if !isAlpha && !isDigit && b != '.' && b != ':' && b != '-' {
			return false
		}
	}
	return true
}

func isNumericOrHexIPv4Label(label string) bool {
	if label == "" {
		return true
	}
	if strings.HasPrefix(label, "0x") {
		return isAllHexDigits(label[2:])
	}
	return isAllASCIIDigits(label)
}

func isAllASCIIDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isAllHexDigits(s string) bool {
	for i := range len(s) {
		b := s[i]
		isDigit := b >= '0' && b <= '9'
		isHex := (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
		if !isDigit && !isHex {
			return false
		}
	}
	return true
}

func isPublicRoutableAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if isSpecialUseAddr(addr) {
		return false
	}
	if addr.Is4() {
		return !matchesAnyPrefix(addr, blockedIPv4Prefixes[:])
	}
	if !globalUnicastIPv6Prefix.Contains(addr) {
		return false
	}
	return !matchesAnyPrefix(addr, blockedIPv6Prefixes[:])
}

func isSpecialUseAddr(addr netip.Addr) bool {
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast()
}

func matchesAnyPrefix(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func controlPublicIPOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrHostBlocked
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !isPublicRoutableAddr(addr) {
		return ErrHostBlocked
	}
	return nil
}
