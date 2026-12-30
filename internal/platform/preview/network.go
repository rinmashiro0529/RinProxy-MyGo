package preview

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
)

const maxResourceBytes = 10 << 20

var errDenied = errors.New("preview resource denied")

type PublicCDNFetcher struct {
	roots    *x509.CertPool
	excluded []string
	lookup   func(context.Context, string, string) ([]netip.Addr, error)
	dial     func(context.Context, string, string) (net.Conn, error)
}

// Supply the hostname (not the URL) of each configured CPA endpoint. An
// unresolvable exclusion fails closed instead of allowing a possible alias.
func NewPublicCDNFetcher(cpaHosts []string) *PublicCDNFetcher {
	return &PublicCDNFetcher{excluded: append([]string(nil), cpaHosts...)}
}

// Fetch never forwards browser headers, cookies, proxy configuration or
// redirect referrers. Dial the very IP checked on this connection, not a name.
func (f *PublicCDNFetcher) Fetch(ctx context.Context, method, rawURL string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if method != http.MethodGet {
		return nil, "", errDenied
	}
	guard := netguard.Guard{Excluded: f.excluded, Lookup: f.lookup, Dial: f.dial}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if e != nil || guard.Validate(ctx, req.URL, true) != nil {
		return nil, "", errDenied
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: f.roots}, DisableKeepAlives: true, MaxResponseHeaderBytes: 65536, DialContext: guard.DialContext}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 || r.Method != "GET" {
			return errDenied
		}
		r.Header = make(http.Header)
		return guard.Validate(ctx, r.URL, true)
	}}
	res, e := client.Do(req)
	if e != nil {
		return nil, "", errDenied
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > maxResourceBytes {
		return nil, "", errDenied
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, maxResourceBytes+1))
	if e != nil || len(data) > maxResourceBytes {
		return nil, "", errDenied
	}
	mt, _, e := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if e != nil {
		mt = "application/octet-stream"
	}
	return data, mt, nil
}
