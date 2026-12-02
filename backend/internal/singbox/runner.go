package singbox

import (
	"bufio"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"homeproxy/internal/model"
)

const (
	defaultLogLines = 200
	stopTimeout     = 5 * time.Second
)

// LogBuffer is a thread-safe fixed-capacity ring buffer for process log lines.
type LogBuffer struct {
	mu    sync.Mutex
	lines []string
	cap   int
	next  int
	full  bool
}

// NewLogBuffer creates a LogBuffer retaining up to capacity lines.
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity <= 0 {
		capacity = defaultLogLines
	}
	return &LogBuffer{
		lines: make([]string, capacity),
		cap:   capacity,
	}
}

// Append adds a single log line, overwriting the oldest entry when full.
func (b *LogBuffer) Append(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines[b.next] = line
	b.next = (b.next + 1) % b.cap
	if b.next == 0 {
		b.full = true
	}
}

// Lines returns a chronological copy of buffered log lines.
func (b *LogBuffer) Lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.full {
		out := make([]string, b.next)
		copy(out, b.lines[:b.next])
		return out
	}
	out := make([]string, b.cap)
	n := copy(out, b.lines[b.next:])
	copy(out[n:], b.lines[:b.next])
	return out
}

// Runner manages the lifecycle of the sing-box child process.
type Runner struct {
	mu             sync.Mutex
	binPath        string
	configPath     string
	cmd            *exec.Cmd
	doneCh         chan struct{}
	stopping       bool
	running        bool
	pid            int
	lastError      string
	activeMappings int
	logs           *LogBuffer
}

// NewRunner creates a Runner for the given sing-box binary path (defaults to "sing-box").
func NewRunner(binPath string) *Runner {
	if binPath == "" {
		binPath = "sing-box"
	}
	return &Runner{
		binPath: binPath,
		logs:    NewLogBuffer(defaultLogLines),
	}
}

// Start launches `sing-box run -c <configPath>`.
func (r *Runner) Start(configPath string, activeMappings int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.startLocked(configPath, activeMappings)
}

func (r *Runner) startLocked(configPath string, activeMappings int) error {
	if r.running {
		return fmt.Errorf("sing-box is already running (pid %d)", r.pid)
	}
	if configPath == "" {
		return fmt.Errorf("configPath is required")
	}

	cmd := exec.Command(r.binPath, "run", "-c", configPath)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		r.lastError = err.Error()
		return fmt.Errorf("start sing-box: %w", err)
	}

	doneCh := make(chan struct{})
	r.cmd = cmd
	r.doneCh = doneCh
	r.stopping = false
	r.running = true
	r.pid = cmd.Process.Pid
	r.configPath = configPath
	r.activeMappings = activeMappings
	r.lastError = ""

	go r.consumeLogs(pr)
	go r.waitProcess(cmd, pw, doneCh)

	return nil
}

func (r *Runner) consumeLogs(pr *io.PipeReader) {
	defer pr.Close()
	scanner := bufio.NewScanner(pr)
	for scanner.Scan() {
		r.logs.Append(scanner.Text())
	}
}

func (r *Runner) waitProcess(cmd *exec.Cmd, pw *io.PipeWriter, doneCh chan struct{}) {
	err := cmd.Wait()
	_ = pw.Close()

	r.mu.Lock()
	if r.cmd == cmd {
		r.running = false
		r.pid = 0
		if err != nil && !r.stopping {
			r.lastError = err.Error()
		}
		r.cmd = nil
	}
	r.mu.Unlock()
	close(doneCh)
}

// Stop gracefully terminates the running sing-box process, forcing kill on timeout.
func (r *Runner) Stop() error {
	r.mu.Lock()
	if !r.running || r.cmd == nil {
		r.mu.Unlock()
		return nil
	}
	cmd := r.cmd
	doneCh := r.doneCh
	r.stopping = true
	r.mu.Unlock()

	if cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}

	select {
	case <-doneCh:
		return nil
	case <-time.After(stopTimeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-doneCh
		return nil
	}
}

// Reload restarts sing-box with the updated configuration path and active mapping count.
func (r *Runner) Reload(configPath string, activeMappings int) error {
	if err := r.Stop(); err != nil {
		return fmt.Errorf("stop before reload: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.startLocked(configPath, activeMappings)
}

// Status returns a snapshot of the managed sing-box service status.
func (r *Runner) Status() model.ServiceStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return model.ServiceStatus{
		Running:        r.running,
		PID:            r.pid,
		ConfigPath:     r.configPath,
		LastError:      r.lastError,
		ActiveMappings: r.activeMappings,
	}
}

// Logs returns the buffered recent log lines from sing-box.
func (r *Runner) Logs() []string {
	return r.logs.Lines()
}
