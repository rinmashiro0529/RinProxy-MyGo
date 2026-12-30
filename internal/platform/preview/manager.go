package preview

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
)

const HelperFlag = "--cpa-preview-helper"

var ErrUnavailable = errors.New("previewUnavailable")
var ErrInvalid = errors.New("invalidPreviewOption")

type Bounds struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
	DPR     float64 `json:"dpr"`
	Visible bool    `json:"visible"`
}
type State struct {
	Open        bool    `json:"open"`
	Kind        string  `json:"kind"`
	Title       string  `json:"title"`
	Mode        string  `json:"mode"`
	Theme       string  `json:"theme"`
	Viewport    string  `json:"viewport"`
	NetworkMode string  `json:"networkMode"`
	Zoom        float64 `json:"zoom"`
	Bounds      Bounds  `json:"bounds"`
}
type document struct {
	State  State
	Source string
	Hosts  []string
	Owner  uintptr
	Data   string
}
type command struct {
	Action string
	State  State
	Hosts  []string
}
type process interface {
	send(command) error
	close() error
	doneChan() <-chan struct{}
}
type Manager struct {
	mu        sync.Mutex
	p         process
	doc       document
	changed   chan struct{}
	hostnames func() ([]string, error)
}

func NewManager(hostnames func() ([]string, error)) *Manager {
	return &Manager{changed: make(chan struct{}), hostnames: hostnames}
}
func (m *Manager) signal() { close(m.changed); m.changed = make(chan struct{}) }
func (m *Manager) Watch() (State, <-chan struct{}, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.doc.State, m.changed, nil
}
func validState(s State) bool {
	b := s.Bounds
	for _, v := range []float64{b.X, b.Y, b.Width, b.Height, b.DPR, s.Zoom} {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 100000 {
			return false
		}
	}
	return (s.Mode == "docked" || s.Mode == "standalone") && (s.Theme == "light" || s.Theme == "dark") && (s.Viewport == "fit" || s.Viewport == "desktop" || s.Viewport == "tablet" || s.Viewport == "mobile") && (s.NetworkMode == "offline" || s.NetworkMode == "public-cdn") && s.Zoom >= .5 && s.Zoom <= 2 && b.Width >= 0 && b.Height >= 0 && (!b.Visible || b.DPR > 0 && b.DPR <= 8)
}
func (m *Manager) stop() error {
	if m.p == nil {
		return nil
	}
	p := m.p
	m.p = nil
	m.doc = document{}
	m.signal()
	return p.close()
}
func (m *Manager) Close() error { m.mu.Lock(); defer m.mu.Unlock(); return m.stop() }
func (m *Manager) SuspendVisibility() func() {
	if m == nil {
		return func() {}
	}
	m.mu.Lock()
	if m.p == nil || !m.doc.State.Open || !m.doc.State.Bounds.Visible {
		m.mu.Unlock()
		return func() {}
	}
	proc := m.p
	hidden := m.doc.State
	hidden.Bounds.Visible = false
	if err := proc.send(command{Action: "bounds", State: hidden}); err != nil {
		m.mu.Unlock()
		return func() {}
	}
	m.doc.State = hidden
	m.signal()
	m.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.p != proc || !m.doc.State.Open || m.doc.State.Bounds.Visible {
				return
			}
			restored := m.doc.State
			restored.Bounds.Visible = true
			if validState(restored) && m.p.send(command{Action: "bounds", State: restored}) == nil {
				m.doc.State = restored
				m.signal()
			}
		})
	}
}
func (m *Manager) launch(d document) error {
	p, err := launchHelper(d)
	if err != nil {
		return err
	}
	m.p = p
	m.doc = d
	m.signal()
	go func() {
		<-p.doneChan()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.p == p {
			m.p = nil
			m.doc = document{}
			m.signal()
		}
	}()
	return nil
}
func (m *Manager) Open(owner uintptr, kind, title, source, mode, theme string, b Bounds) (State, error) {
	s := State{true, kind, title, mode, theme, "fit", "offline", 1, b}
	if !validState(s) || owner == 0 {
		return State{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.stop(); err != nil {
		return State{}, err
	}
	if err := m.launch(document{State: s, Source: source, Owner: owner}); err != nil {
		return State{}, err
	}
	return s, nil
}
func (m *Manager) Change(action, value string, num float64, b Bounds) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.p == nil {
		return State{}, ErrUnavailable
	}
	d := m.doc
	s := d.State
	switch action {
	case "bounds":
		s.Bounds = b
	case "mode":
		s.Mode = value
	case "viewport":
		s.Viewport = value
	case "zoom":
		s.Zoom = num
	case "theme":
		s.Theme = value
	case "network":
		s.NetworkMode = value
	case "reload", "devtools":
	default:
		return State{}, ErrInvalid
	}
	if !validState(s) {
		return State{}, ErrInvalid
	}
	d.State = s
	// A reload creates a pristine first-document navigation, never a token a live page could consume.
	if action == "network" || action == "reload" || action == "theme" {
		d.Hosts = nil
		if s.NetworkMode == "public-cdn" {
			if m.hostnames == nil {
				return State{}, ErrUnavailable
			}
			var err error
			d.Hosts, err = m.hostnames()
			if err != nil {
				return State{}, err
			}
		}
		if err := m.stop(); err != nil {
			return State{}, err
		}
		if err := m.launch(d); err != nil {
			return State{}, err
		}
	} else {
		if err := m.p.send(command{Action: action, State: s}); err != nil {
			return State{}, err
		}
		m.doc = d
		m.signal()
	}
	return s, nil
}
func (m *Manager) Export(ctx context.Context, save func(string) (string, error)) error {
	m.mu.Lock()
	d := m.doc
	m.mu.Unlock()
	if !d.State.Open {
		return ErrUnavailable
	}
	ext := map[string]string{"svg": "svg", "mermaid": "mmd", "html": "html"}[d.State.Kind]
	if ext == "" {
		return ErrInvalid
	}
	path, err := save("artifact." + ext)
	if err != nil || path == "" {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".preview-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(d.Source)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
