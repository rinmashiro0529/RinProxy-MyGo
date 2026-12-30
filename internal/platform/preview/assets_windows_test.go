//go:build windows && (amd64 || arm64)

package preview

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserRestrictionsLoopbackBlackholeFlags(t *testing.T) {
	required := []string{
		`--host-resolver-rules="MAP * ~NOTFOUND"`,
		`--disable-background-networking`,
		`--dns-prefetch-disable`,
		`--no-pings`,
		`--webrtc-ip-handling-policy=disable_non_proxied_udp`,
		`--proxy-server="socks5://127.0.0.1:9"`,
		`--proxy-bypass-list="<-loopback>"`,
	}
	for _, flag := range required {
		if !strings.Contains(browserRestrictions, flag) {
			t.Fatalf("browserRestrictions missing required flag %s: %s", flag, browserRestrictions)
		}
	}
}

func TestWindowsAssetArchGate(t *testing.T) {
	amd64Dir, err := assetDirectoryForArch("amd64", true)
	if err != nil {
		t.Fatalf("assetDirectoryForArch(amd64): %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(amd64Dir, "WebView2Loader.dll")); statErr == nil {
		f, js, err := verifiedFilesForArch("amd64", amd64Dir)
		if err != nil {
			t.Fatalf("verifiedFilesForArch(amd64) unexpected error: %v", err)
		}
		f.Close()
		if int64(len(js)) != mermaidSize {
			t.Fatalf("mermaid size = %d, want %d", len(js), mermaidSize)
		}

		// Even when files exist on disk, arm64 must fail-closed until verified on ARM64 hardware.
		if fArm, _, err := verifiedFilesForArch("arm64", amd64Dir); !errors.Is(err, errWindowsARM64Unverified) {
			if fArm != nil {
				fArm.Close()
			}
			t.Fatalf("verifiedFilesForArch(arm64) expected errWindowsARM64Unverified, got %v", err)
		}
	}

	// Absent arm64 resource directory must also fail closed.
	arm64Dir, err := assetDirectoryForArch("arm64", true)
	if err == nil {
		if fArm, _, verifyErr := verifiedFilesForArch("arm64", arm64Dir); verifyErr == nil {
			fArm.Close()
			t.Fatal("expected arm64 asset verification to fail closed when unverified/absent")
		}
	}
}
