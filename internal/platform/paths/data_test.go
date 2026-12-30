package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivateLocation(t *testing.T) {
	root := t.TempDir()
	env := "XDG_DATA_HOME"
	switch runtime.GOOS {
	case "windows":
		env = "LOCALAPPDATA"
	case "darwin":
		env = "HOME"
	}
	t.Setenv(env, root)
	want := filepath.Join(root, "CPAQuotaMyGo", "Chat")
	if runtime.GOOS == "darwin" {
		want = filepath.Join(root, "Library", "Application Support", "CPAQuotaMyGo", "Chat")
	}
	p, err := DataDir()
	if err != nil || p != want {
		t.Fatal(p, err)
	}
	if _, err = os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("resolver wrote to disk", err)
	}
	t.Setenv(env, "relative")
	if _, err = DataDir(); err == nil {
		t.Fatal("relative base resolved")
	}
	if runtime.GOOS == "linux" {
		t.Setenv(env, "")
		t.Setenv("HOME", root)
		if p, err = DataDir(); err != nil || p != filepath.Join(root, ".local", "share", "CPAQuotaMyGo", "Chat") {
			t.Fatal(p, err)
		}
	}
}
