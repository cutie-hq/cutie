package hooks

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"syscall"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// blocked reports addresses a hook may not reach without the operator's
// --hooks-allow-private: loopback, private, link-local, CGNAT (tailnets),
// unspecified and multicast.
func blocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || cgnat.Contains(ip)
}

const privateHint = "hooks may not reach loopback, private or link-local addresses; the server operator can allow them with qt serve --hooks-allow-private"

// dialControl refuses connections to blocked addresses. It runs on the
// address actually dialed, after DNS resolution, so a name that resolves
// (or later re-resolves) to a private address is refused too.
func dialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("hook: unexpected dial address %q", address)
	}
	if blocked(ip) {
		return fmt.Errorf("refusing to connect to %s: %s", ip, privateHint)
	}
	return nil
}

// CheckURL validates a hook URL: http or https with a host and, unless
// allowPrivate, a host that resolves only to public addresses. Delivery
// checks again at dial time; this is the early, readable refusal.
func CheckURL(ctx context.Context, raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return model.Invalid("url must be an absolute http or https URL").With("url", raw)
	}
	if len(raw) > 2048 {
		return model.Invalid("url longer than 2048 characters")
	}
	if allowPrivate {
		return nil
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return model.Invalid("url %q is a loopback address", raw).WithHint(privateHint)
	} else if ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
		return model.Invalid("cannot resolve %q: %v", host, err).WithHint("hook URLs must resolve when created")
	}
	for _, ip := range ips {
		if blocked(ip) {
			return model.Invalid("url %q resolves to %s, a private or loopback address", raw, ip.Unmap()).WithHint(privateHint)
		}
	}
	return nil
}
