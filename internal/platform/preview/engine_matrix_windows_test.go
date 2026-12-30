//go:build windows && (amd64 || arm64) && previewmatrix

package preview

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeControllerReadback(t *testing.T) {
	if dir := os.Getenv("CPA_PREVIEW_MATRIX_CHILD_UDF"); dir != "" {
		if os.Getenv("CPA_PREVIEW_MATRIX_MARKER") != "1" {
			t.Fatal("not a preview matrix helper")
		}
		e := &engine{kind: "html", data: dir, doc: `<!doctype html><title>matrix</title>`}
		var observed string
		var result error
		err := runSTA(e, true, os.Getenv("CPA_TEST_DISABLE_GPU") == "1", func(w *runWindow) {
			if result = e.setBounds(320, 240); result != nil {
				quit.Call(0)
				return
			}
			result = verifyMatrixSettings(e)
			if result != nil {
				quit.Call(0)
				return
			}
			result = e.execute(`document.title`, func(v string, er error) { observed = v; result = er; quit.Call(0) })
			if result != nil {
				quit.Call(0)
			}
		})
		if err != nil || result != nil || observed != `"matrix"` {
			t.Fatalf("engine=%v readback=%v document=%q", err, result, observed)
		}
		t.Log("InPrivate=true, IsScriptEnabled=true, IsWebMessageEnabled=false, AreHostObjectsAllowed=false; _22 ALL filter registration succeeded")
		return
	}
	root := t.TempDir()
	profile := filepath.Join(root, "profile")
	t.Cleanup(func() {
		deadline := time.Now().Add(8 * time.Second)
		for {
			if err := os.RemoveAll(profile); err == nil {
				return
			} else if time.Now().After(deadline) {
				t.Error(err)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNativeControllerReadback$", "-test.v")
	cmd.Env = append(os.Environ(), "CPA_PREVIEW_MATRIX_MARKER=1", "CPA_PREVIEW_MATRIX_CHILD_UDF="+filepath.Join(root, "profile"), "TMP="+root, "TEMP="+root, "APPDATA="+root, "LOCALAPPDATA="+root)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(fmt.Sprintf("%v (%v): %s", err, ctx.Err(), out))
	}
	t.Log(string(out))
}

func verifyMatrixSettings(e *engine) error {
	settings, err := object(e.web, 3)
	if err != nil {
		return err
	}
	defer release(settings)
	for _, setting := range [][2]int{{3, 1}, {5, 0}, {15, 0}} {
		if err := readBool(settings, setting[0], int32(setting[1])); err != nil {
			return err
		}
	}
	profile, err := object(e.web, 105)
	if err != nil {
		return err
	}
	defer release(profile)
	return readBool(profile, 4, 1)
}
