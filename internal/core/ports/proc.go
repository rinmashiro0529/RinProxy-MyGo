package ports

import (
	"context"
	"io"
	"time"
)

// ManagedProcessSpec configures a child CLI or stdio MCP server process.
// Secrets must only be passed through Env or 0600 files, never in Args.
type ManagedProcessSpec struct {
	Command string
	Args    []string
	Env     []string
	Dir     string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

type ManagedProcess interface {
	PID() int
	Wait() error
	Terminate(grace time.Duration) error
	KillTree() error
}

// ProcessSupervisor isolates OS-specific Job Object / process-group management
// and unprivileged directory junction creation behind a pure stdlib port.
type ProcessSupervisor interface {
	Start(ctx context.Context, spec ManagedProcessSpec) (ManagedProcess, error)
	SweepOrphanWorkdirs(baseDir string) (swept int, err error)
	CreateDirLink(linkPath, targetPath string) error
}
