//go:build windows && (amd64 || arm64)

package preview

import (
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func Supported() bool { return Availability() == nil }

func Availability() error {
	dir, err := assetDirectory(false)
	if err != nil {
		return errors.New("private preview/ asset directory unavailable")
	}
	f, _, err := verifiedFiles(dir)
	if err != nil {
		return err
	}
	return f.Close()
}

type helper struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     io.ReadCloser
	enc     *json.Encoder
	replies chan string
	done    chan struct{}
	cleanup error
}

func (h *helper) doneChan() <-chan struct{} { return h.done }
func (h *helper) await() error {
	select {
	case r, ok := <-h.replies:
		if ok && r == "ok" {
			return nil
		}
		return ErrUnavailable
	case <-h.done:
		return ErrUnavailable
	case <-time.After(20 * time.Second):
		return errors.New("preview helper timed out")
	}
}
func (h *helper) send(c command) error {
	if err := h.enc.Encode(c); err != nil {
		return err
	}
	return h.await()
}
func (h *helper) close() error {
	h.in.Close()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		h.cmd.Process.Kill()
		<-h.done
	}
	return h.cleanup
}
func purgeProfile(path string) error {
	deadline := time.Now().Add(6 * time.Second)
	for {
		err := os.RemoveAll(path)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func killJob(pid int) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err == nil {
		var p windows.Handle
		p, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
		if err == nil {
			err = windows.AssignProcessToJobObject(job, p)
			windows.CloseHandle(p)
		}
	}
	if err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}
func launchHelper(d document) (process, error) {
	if !Supported() {
		return nil, ErrUnavailable
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return startHelper(exe, []string{HelperFlag}, d)
}
func startHelper(exe string, args []string, d document) (process, error) {
	dir, err := os.MkdirTemp("", "cpa-quota-preview-*")
	if err != nil {
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			purgeProfile(dir)
		}
	}()
	d.Data = filepath.Join(dir, "profile")
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	for _, item := range os.Environ() {
		k, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(strings.ToUpper(k), "WEBVIEW2_") {
			continue
		}
		cmd.Env = append(cmd.Env, item)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	job, err := killJob(cmd.Process.Pid)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, err
	}
	owned = false
	h := &helper{cmd: cmd, in: in, out: out, enc: json.NewEncoder(in), replies: make(chan string, 1), done: make(chan struct{})}
	go func() {
		dec := json.NewDecoder(out)
		for {
			var r string
			if dec.Decode(&r) != nil {
				break
			}
			h.replies <- r
		}
		close(h.replies)
		cmd.Wait()
		windows.CloseHandle(job)
		in.Close()
		h.cleanup = purgeProfile(dir)
		close(h.done)
	}()
	if err = h.enc.Encode(d); err == nil {
		err = h.await()
	}
	if err != nil {
		cleanup := h.close()
		return nil, errors.Join(err, cleanup)
	}
	return h, nil
}

// Invoked before requesting the main instance lock or opening any store. The
// isolated process has exactly two inherited protocol streams, no MyGo page.
func RunHelper() int { return runHelper(os.Stdin, os.Stdout, false, false, nil, nil) }
func runHelper(input io.Reader, output io.Writer, development, disableGPU bool, configure func(*engine), ready func(*runWindow)) int {
	dec := json.NewDecoder(input)
	dec.DisallowUnknownFields()
	var d document
	if err := dec.Decode(&d); err != nil || !validState(d.State) || !filepath.IsAbs(d.Data) {
		return 2
	}
	source, err := renderDocument(d.State.Kind, d.Source, d.State.Theme)
	if err != nil {
		return 2
	}
	e := &engine{kind: d.State.Kind, doc: source, data: d.Data, public: d.State.NetworkMode == "public-cdn", broker: NewPublicCDNFetcher(d.Hosts)}
	if configure != nil {
		configure(e)
	}
	enc := json.NewEncoder(output)
	var mu sync.Mutex
	reply := func(ok bool) {
		mu.Lock()
		defer mu.Unlock()
		s := "error"
		if ok {
			s = "ok"
		}
		if enc.Encode(s) != nil {
			os.Exit(1)
		}
	}
	err = runSTA(e, development, disableGPU, func(w *runWindow) {
		unhook, err := attachWindow(w, d)
		if err != nil {
			reply(false)
			quit.Call(0)
			return
		}
		w.closing = unhook
		reply(true)
		if ready != nil {
			ready(w)
		}
		go func() {
			for {
				var c command
				if err := dec.Decode(&c); err != nil {
					w.enqueue(func() { unhook(); quit.Call(0) })
					return
				}
				w.enqueue(func() {
					if !validState(c.State) {
						reply(false)
						return
					}
					var err error
					switch c.Action {
					case "mode", "bounds", "viewport", "zoom":
						err = applyWindow(w, c.State, d.Owner)
						if err == nil {
							d.State = c.State
						}
					case "devtools":
						err = checkHR("open preview devtools", call(e.web, 51))
					default:
						err = ErrInvalid
					}
					reply(err == nil)
				})
			}
		}()
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
