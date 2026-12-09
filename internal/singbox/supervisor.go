package singbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
)

// Supervisor manages sing-box directly as a supervised child process inside
// Docker containers or other non-systemd environments.
type Supervisor struct {
	binPath    string
	configPath string
	customArgs []string // optional override for unit tests
	customEnv  []string // optional override for unit tests

	mu         sync.Mutex
	cmd        *exec.Cmd
	exited     chan struct{}
	generation uint64
	running    atomic.Bool
	stopped    atomic.Bool
	lastErr    string
}

var (
	supMu            sync.RWMutex
	activeSupervisor *Supervisor
)

// EnableManaged activates in-process sing-box supervision for Docker / non-systemd deployments.
func EnableManaged(dataRoot string) *Supervisor {
	sup := NewSupervisor(brand.SingBoxBin(), ConfigPath(dataRoot))
	supMu.Lock()
	activeSupervisor = sup
	supMu.Unlock()
	return sup
}

// DisableManaged clears the global supervisor (used in tests or cleanup).
func DisableManaged() {
	supMu.Lock()
	s := activeSupervisor
	activeSupervisor = nil
	supMu.Unlock()
	if s != nil {
		s.Stop()
	}
}

// ActiveSupervisor returns the currently active in-process supervisor, or nil in systemd mode.
func ActiveSupervisor() *Supervisor {
	supMu.RLock()
	defer supMu.RUnlock()
	return activeSupervisor
}

// NewSupervisor constructs an isolated Supervisor for a binary and config path.
func NewSupervisor(binPath, configPath string) *Supervisor {
	return &Supervisor{
		binPath:    binPath,
		configPath: configPath,
	}
}

// Running reports whether the supervised sing-box process is currently alive.
func (s *Supervisor) Running() bool {
	return s.running.Load()
}

// LastError returns the most recent stderr output if sing-box exited unexpectedly.
func (s *Supervisor) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// Start launches sing-box if not already running.
func (s *Supervisor) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped.Store(false)
	if s.running.Load() {
		return nil
	}
	return s.startLocked()
}

// Restart cleanly terminates the running sing-box child and launches a fresh instance.
func (s *Supervisor) Restart() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped.Store(false)
	s.stopLocked()
	return s.startLocked()
}

// Stop terminates the supervised sing-box process and prevents auto-restarts.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped.Store(true)
	s.stopLocked()
}

func (s *Supervisor) stopLocked() {
	s.generation++
	if s.cmd == nil || s.cmd.Process == nil {
		s.running.Store(false)
		return
	}
	cmd := s.cmd
	exited := s.exited
	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
		}
	}
	s.cmd = nil
	s.exited = nil
	s.running.Store(false)
}

func (s *Supervisor) startLocked() error {
	if _, err := os.Stat(s.configPath); err != nil {
		return fmt.Errorf("sing-box 配置文件不存在：%w", err)
	}
	s.generation++
	gen := s.generation

	args := s.customArgs
	if len(args) == 0 {
		args = []string{"run", "-c", s.configPath}
	}
	cmd := exec.Command(s.binPath, args...)
	if len(s.customEnv) > 0 {
		cmd.Env = append(os.Environ(), s.customEnv...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		s.lastErr = err.Error()
		return fmt.Errorf("启动 sing-box 失败：%w", err)
	}

	exited := make(chan struct{})
	s.cmd = cmd
	s.exited = exited
	s.running.Store(true)
	s.lastErr = ""

	go func() {
		err := cmd.Wait()
		close(exited)

		s.mu.Lock()
		isCurrent := s.generation == gen
		if isCurrent {
			s.running.Store(false)
			s.cmd = nil
			s.exited = nil
			if err != nil {
				msg := strings.TrimSpace(stderr.String())
				if msg == "" {
					msg = err.Error()
				}
				s.lastErr = msg
			}
		}
		shouldRespawn := isCurrent && !s.stopped.Load()
		s.mu.Unlock()

		if shouldRespawn {
			// Auto-restart after unexpected crash (bounded backoff).
			time.Sleep(3 * time.Second)
			s.mu.Lock()
			if s.generation == gen && !s.stopped.Load() && !s.running.Load() {
				_ = s.startLocked()
			}
			s.mu.Unlock()
		}
	}()

	// Wait briefly to confirm sing-box did not crash immediately on startup.
	select {
	case <-exited:
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "sing-box 启动后立即退出"
		}
		return errors.New(msg)
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}
