package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"tailscale.com/types/key"
)

var (
	errStore = errors.New("无法安全保存本机 Tailcat 配对，请检查 Windows 用户目录和数据保护服务")
	errBusy  = errors.New("另一连接器正在使用本机配对，等待它退出后自动恢复")
)

// These fields belong to this application only. Never include them in a
// status result, error, command line or plaintext file.
type savedLink struct {
	Version int
	Address string
	Relay   string
	Key     key.NodePrivate
	Agent   bool
}

type profile struct {
	path string
	lock *os.File
}

func localProfile() *profile {
	root := profileRoot()
	if root == "" {
		return nil
	}
	if !filepath.IsAbs(root) {
		return &profile{}
	}
	return &profile{path: filepath.Join(root, "Xiaozhuaji", "MCP", "tailcat.bin")}
}

func (s *profile) acquire() error {
	if s.lock != nil {
		return nil
	}
	if s.path == "" || os.MkdirAll(filepath.Dir(s.path), 0700) != nil {
		return errStore
	}
	f, err := lockProfile(s.path + ".lock")
	if err != nil {
		return err
	}
	s.lock = f
	return nil
}

func (s *profile) release() {
	if s != nil && s.lock != nil {
		s.lock.Close()
		s.lock = nil
	}
}

func (s *profile) load() (*savedLink, error) {
	if s.lock == nil {
		return nil, errStore
	}
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errStore
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 32<<10))
	if err != nil || len(data) == 0 || len(data) >= 32<<10 {
		return nil, errStore
	}
	raw, err := unseal(data)
	if err != nil {
		return nil, errStore
	}
	defer clear(raw)
	var info savedLink
	if json.Unmarshal(raw, &info) != nil || info.Version != 1 || info.Key.IsZero() || info.Address == "" {
		return nil, errStore
	}
	return &info, nil
}

// Commit before the first dial. Being killed between the phone accepting
// the first stream and its reply must not leave the pinned identity lost.
func (s *profile) save(p *peer) error {
	if s.lock == nil || p.tc == nil || p.tc.Key.IsZero() {
		return errStore
	}
	raw, err := json.Marshal(savedLink{1, string(p.tc.Server), p.relay, p.tc.Key, p.agent})
	if err != nil {
		return errStore
	}
	defer clear(raw)
	data, err := seal(raw)
	if err != nil || len(data) == 0 {
		return errStore
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".tailcat-*.tmp")
	if err != nil {
		return errStore
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || os.Rename(f.Name(), s.path) != nil {
		return errStore
	}
	return nil
}

// Hold the profile lock for the lifetime of this Tailcat client. Windows
// releases it even on TerminateProcess. Never run two clients with one key.
func (c *connector) resume() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != nil || c.store == nil || c.stopping || c.phase == "paused" {
		return nil
	}
	if err := c.store.acquire(); err != nil {
		if err == errBusy {
			c.phase = "busy"
		}
		return err
	}
	info, err := c.store.load()
	if err != nil || info == nil {
		c.store.release()
		c.phase = "idle"
		return err
	}
	p, err := connectWithKey(pairing{Mode: "tailcat", Address: info.Address, Relay: info.Relay}, info.Key)
	if err != nil {
		c.store.release()
		c.phase = "idle"
		return errStore
	}
	p.agent = info.Agent
	if p.agent {
		p.code = ""
	}
	c.current, c.phase = p, "restoring"
	go c.establish(p)
	return nil
}

func (c *connector) resumeOnStart(ctx context.Context) {
	if err := c.resume(); err == errBusy {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
					if c.resume() != errBusy {
						return
					}
				}
			}
		}()
	}
}

// Give a freshly launched server time to re-establish its saved session
// before the host caches tools/list or issues its first read-only query.
func (c *connector) waitRestored(ctx context.Context) {
	c.mu.Lock()
	p := c.current
	restoring := p != nil && c.phase == "restoring"
	c.mu.Unlock()
	if !restoring {
		return
	}
	select {
	case <-p.firstReady:
	case <-p.ctx.Done():
	case <-ctx.Done():
	case <-time.After(20 * time.Second):
	}
}
