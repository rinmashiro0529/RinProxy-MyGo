package app

import (
	"errors"
	"golang.org/x/net/idna"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ExternalLink struct{ URL, ASCIIHost, UnicodeHost string }

var errInvalidLink = errors.New("invalidExternalLink")

func ValidateExternalLink(raw string) (ExternalLink, error) {
	var no ExternalLink
	if len(raw) > 2048 || !utf8.ValidString(raw) || strings.Contains(raw, "\\") || strings.IndexFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return no, errInvalidLink
	}
	u, e := url.Parse(raw)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return no, errInvalidLink
	}
	name := u.Hostname()
	ascii, display := "", ""
	if ip, e := netip.ParseAddr(name); e == nil {
		if ip.Zone() != "" || strings.HasPrefix(u.Host, "[") != ip.Is6() {
			return no, errInvalidLink
		}
		ascii = ip.String()
		display = ascii
	} else {
		if strings.ContainsAny(u.Host, "[]%") {
			return no, errInvalidLink
		}
		ascii, e = idna.Lookup.ToASCII(name)
		if e != nil || ascii == "" {
			return no, errInvalidLink
		}
		ascii = strings.ToLower(ascii)
		labels := strings.Split(strings.TrimSuffix(ascii, "."), ".")
		if len(strings.TrimSuffix(ascii, ".")) > 253 {
			return no, errInvalidLink
		}
		for _, label := range labels {
			if len(label) == 0 || len(label) > 63 {
				return no, errInvalidLink
			}
		}
		// Browsers can reinterpret numeric final labels using legacy IPv4 syntax.
		end := labels[len(labels)-1]
		if _, e := strconv.ParseUint(end, 0, 64); e == nil || strings.Trim(end, "0123456789") == "" {
			return no, errInvalidLink
		}
		display, e = idna.Lookup.ToUnicode(ascii)
		if e != nil {
			return no, errInvalidLink
		}
	}
	port := u.Port()
	u.Host = ascii
	if port != "" {
		if _, e := strconv.ParseUint(port, 10, 16); e != nil {
			return no, errInvalidLink
		}
		u.Host = net.JoinHostPort(ascii, port)
	} else if strings.Contains(ascii, ":") {
		u.Host = "[" + ascii + "]"
	}
	canonical := u.String()
	if len(canonical) > 2048 {
		return no, errInvalidLink
	}
	return ExternalLink{canonical, ascii, display}, nil
}
