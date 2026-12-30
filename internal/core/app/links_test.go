package app

import (
	"strings"
	"testing"
)

func TestExternalLinks(t *testing.T) {
	for _, s := range []string{"javascript:alert(1)", "file:///a", "data:text/plain,x", "ms-settings:test", "https://x@y.example", "http://x.example/\t", "https://x.example/ ", "http:///nohost", "https://x.example/" + strings.Repeat("a", 2048), "https://x.example\\other", "https://[abc]", "http://2130706433"} {
		if _, err := ValidateExternalLink(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{"https://bücher.example:8443/x?y=1#z", "https://xn--bcher-kva.example:8443/x?y=1#z"} {
		l, e := ValidateExternalLink(s)
		if e != nil || l.URL != "https://xn--bcher-kva.example:8443/x?y=1#z" || l.UnicodeHost != "bücher.example" || l.ASCIIHost != "xn--bcher-kva.example" {
			t.Fatal(l, e)
		}
	}
}
