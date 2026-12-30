package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

const phoneHost = "phone.tailcat.invalid:47843"
const maxRequest = 512 << 10
const maxReply = 32 << 20

var errConnection = errors.New("无法连接小爪机，请检查共享状态")
var errSuspended = errors.New("手机已关闭 MCP，连接已保留。重新开启后会自动重连，本次请求未执行。")
var errRemoved = errors.New("手机已移除连接，已停止重试。再次连接请使用手机帮助中的新邀请。")
var errCode = errors.New("配对码无效，请使用小爪机刚生成的完整配对码")
var publicDERP = regexp.MustCompile(`^tc[0-9]+[a-z]*\.ipn\.dev$`)
var hostname = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,62}$`)

type pairing struct {
	Mode    string `json:"mode"`
	Address string `json:"address"`
	Relay   string `json:"relay"`
}
type peer struct {
	ctx                   context.Context
	cancel                context.CancelFunc
	authority, mode, code string
	tc                    *tailcat.Client
	transport             *http.Transport
	recheck               chan struct{}
	agent                 bool
	relay                 string
	firstReady            chan struct{}
}

func fingerprint(k key.NodePublic) string {
	raw := k.Raw32()
	sum := sha256.Sum256(raw[:])
	return fmt.Sprintf("%X-%X-%X", sum[:2], sum[2:4], sum[4:6])
}

// A QR code must not select an arbitrary relay, downgrade TLS or redirect a
// private session to a public DERP. Custom hostnames are confirmed out of band.
func checkInvite(addr tailcat.Addr, relay string) error {
	if len(addr) > 8192 || !strings.HasPrefix(string(addr), "tc") {
		return errCode
	}
	ci, err := tailcat.ParseAddr(addr)
	if err != nil || ci.PresharedKey.IsZero() || ci.ServerPublic.IsZero() || ci.ServerDiscoPublic.IsZero() || len(ci.Region) != 1 || len(ci.Region[0].Nodes) < 1 || len(ci.Region[0].Nodes) > 8 {
		return errCode
	}
	for _, n := range ci.Region[0].Nodes {
		if n.InsecureForTests || n.CertName != "" || (n.DERPPort != 0 && n.DERPPort != 443) || (n.STUNPort != 0 && n.STUNPort != 3478) {
			return errCode
		}
		if relay != "" {
			if len(relay) > 253 || !hostname.MatchString(relay) || relay != n.HostName || n.IPv4 != "" || n.IPv6 != "" {
				return errors.New("请核对两端的私有 DERP 域名")
			}
		} else {
			if !publicDERP.MatchString(n.HostName) {
				return errors.New("私有中继需要手动填写手机端设定的 DERP 域名")
			}
			for _, ip := range []string{n.IPv4, n.IPv6} {
				if ip == "" || ip == "none" {
					continue
				}
				a, e := netip.ParseAddr(ip)
				if e != nil || !a.Unmap().IsGlobalUnicast() || a.Unmap().IsPrivate() {
					return errCode
				}
			}
		}
	}
	return nil
}

func localSource(target netip.Addr) net.IP {
	if !target.Is4() || !target.IsPrivate() {
		return nil
	}
	ifaces, _ := net.Interfaces()
	for _, dev := range ifaces {
		if dev.Flags&net.FlagUp == 0 || dev.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || !lanAdapter(dev) {
			continue
		}
		ips, _ := dev.Addrs()
		for _, v := range ips {
			prefix, err := netip.ParsePrefix(v.String())
			if err != nil || !prefix.Addr().IsPrivate() || prefix.Bits() < 1 || prefix.Addr() == target || !prefix.Contains(target) {
				continue
			}
			return net.IP(prefix.Addr().AsSlice())
		}
	}
	return nil
}

func connect(cfg pairing) (*peer, error) {
	return connectWithKey(cfg, key.NodePrivate{})
}

func connectWithKey(cfg pairing, identity key.NodePrivate) (*peer, error) {
	p := &peer{mode: cfg.Mode}
	addr := strings.TrimSpace(cfg.Address)
	switch cfg.Mode {
	case "tailcat":
		p.relay = strings.ToLower(strings.TrimSpace(cfg.Relay))
		if err := checkInvite(tailcat.Addr(addr), p.relay); err != nil {
			return nil, err
		}
		p.authority = phoneHost
		p.tc = tailcat.NewClient(tailcat.Addr(addr))
		if identity.IsZero() {
			identity = key.NewNode()
		}
		p.tc.Key = identity
		p.tc.Logf = logger.Discard
		p.code = fingerprint(p.tc.PublicKey())
	case "wifi":
		ip, err := netip.ParseAddr(addr)
		if err != nil || localSource(ip) == nil {
			return nil, errors.New("仅接受本机局域网同网段的私有 IPv4 地址")
		}
		p.authority = net.JoinHostPort(ip.String(), "47843")
	default:
		return nil, errCode
	}
	p.init()
	return p, nil
}

func (p *peer) init() {
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.recheck = make(chan struct{}, 1)
	p.firstReady = make(chan struct{})
	// No proxy, redirect, address selected by the model or automatic retry.
	p.transport = &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: 50 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != p.authority || p.ctx.Err() != nil {
				return nil, errConnection
			}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			stop := context.AfterFunc(p.ctx, cancel)
			defer stop()
			if p.tc != nil {
				return p.tc.DialTCPPort(ctx, 47843)
			}
			host, _, _ := net.SplitHostPort(p.authority)
			ip, _ := netip.ParseAddr(host)
			src := localSource(ip)
			if src == nil {
				return nil, errConnection
			}
			d := net.Dialer{LocalAddr: &net.TCPAddr{IP: src}}
			return d.DialContext(ctx, "tcp4", addr)
		},
	}
}

func (p *peer) close() {
	p.cancel()
	p.transport.CloseIdleConnections()
	if p.tc != nil {
		p.tc.Close()
	}
}
func (p *peer) request(ctx context.Context, method, path string, data []byte, headers http.Header) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, "http://"+p.authority+path, bytes.NewReader(data))
	if err != nil {
		return nil, errConnection
	}
	r.Header = headers
	return p.transport.RoundTrip(r)
}
func (p *peer) rpc(ctx context.Context, data []byte) (json.RawMessage, error) {
	if len(data) > maxRequest {
		return nil, errors.New("请求超过手机的 512 KiB 上限")
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	resp, err := p.request(ctx, "POST", "/mcp", data, http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return nil, errConnection
	}
	defer resp.Body.Close()
	// Only an explicit response from the paired Tailcat phone can suspend
	// or retire this pairing. HTTP status alone, Wi-Fi and EOF never can.
	if p.mode == "tailcat" {
		switch resp.Header.Get("X-FieldLens-Session") {
		case "suspended":
			if resp.StatusCode == http.StatusServiceUnavailable {
				return nil, errSuspended
			}
		case "removed":
			if resp.StatusCode == http.StatusGone {
				return nil, errRemoved
			}
		}
	}
	if resp.StatusCode != 200 {
		return nil, errConnection
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	var envelope struct {
		Result json.RawMessage
		ID     int
	}
	if err != nil || len(body) > maxReply || json.Unmarshal(body, &envelope) != nil || envelope.ID != 1 || len(envelope.Result) == 0 {
		return nil, errConnection
	}
	return envelope.Result, nil
}

func (p *peer) probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if p.tc != nil {
		if _, err := p.tc.Ping(ctx); err != nil {
			return errConnection
		}
	}
	raw, err := p.rpc(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"devices","arguments":{}}}`))
	var answer struct{ Content []struct{ Text string } }
	var devices []struct {
		ID      string `json:"device_id"`
		Network string
		Online  bool
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, &answer) == nil && len(answer.Content) == 1 &&
		json.Unmarshal([]byte(answer.Content[0].Text), &devices) == nil && len(devices) == 1 &&
		devices[0].ID == "phone" && devices[0].Network == p.mode && devices[0].Online {
		return nil
	}
	return errConnection
}

type state struct {
	Phase       string `json:"phase"`
	Mode        string `json:"mode,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}
type connector struct {
	capture     bool // opt-in file capture, fixed before serving stdio
	mu          sync.Mutex
	current     *peer
	store       *profile
	stopping    bool
	phase       string
	preview     string
	toolset     json.RawMessage // last catalog of this session, including during recovery
	host, token string
	open        func()
	lastOpened  time.Time
}

func (c *connector) status() state {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.current; p != nil {
		return state{Phase: c.phase, Mode: p.mode, Fingerprint: p.code}
	}
	if c.phase == "paused" {
		return state{Phase: "idle"}
	}
	return state{Phase: c.phase}
}
func (c *connector) active() *peer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phase != "ready" {
		return nil
	}
	return c.current
}
func (c *connector) disconnect(expected *peer, phase string) {
	c.mu.Lock()
	p := c.current
	if expected != nil && p != expected {
		c.mu.Unlock()
		return
	}
	c.current = nil
	c.phase = phase
	c.preview = ""
	c.toolset = nil
	if p != nil {
		p.cancel()
	}
	c.store.release()
	c.mu.Unlock()
	if p != nil {
		p.close()
	}
}

func (c *connector) pair(cfg pairing) error {
	p, err := connect(cfg)
	if err != nil {
		return err
	}
	return c.startPeer(p)
}

func (c *connector) startPeer(p *peer) error {
	c.mu.Lock()
	old := c.current
	// A fresh explicit invitation can replace a stranded invitation after
	// the phone has revoked it. Never swap out a ready session.
	if c.stopping || old != nil && !(p.tc != nil && old.tc != nil && p.tc.Server != old.tc.Server &&
		(c.phase == "reconnecting" || c.phase == "restoring" || c.phase == "pending" && old.agent && p.agent)) {
		c.mu.Unlock()
		p.close()
		return errors.New("请先断开当前会话")
	}
	if c.store != nil && p.tc != nil {
		if err := c.store.acquire(); err != nil {
			c.mu.Unlock()
			p.close()
			return err
		}
		// A user can pause the local connection, then explicitly deliver
		// the same invitation again. The phone still expects our old key.
		if saved, err := c.store.load(); err == nil && saved != nil && saved.Address == string(p.tc.Server) {
			p.tc = &tailcat.Client{Server: p.tc.Server, Key: saved.Key, Logf: logger.Discard}
			if !p.agent {
				p.code = fingerprint(p.tc.PublicKey())
			}
		}
		if err := c.store.save(p); err != nil {
			if old == nil {
				c.store.release()
			}
			c.mu.Unlock()
			p.close()
			return err
		}
	}
	c.current = p
	c.phase = "pending"
	c.preview, c.toolset = "", nil
	c.mu.Unlock()
	if old != nil {
		old.close()
	}
	go c.establish(p)
	return nil
}

var agentLink = regexp.MustCompile(`^FL1:([a-zA-Z0-9.-]{0,253}):(tc[-_a-zA-Z0-9]+)$`)

// Connection data is delivered only via the MCP request on stdin. Keep
// checkInvite's relay, address and TLS constraints.
func (c *connector) joinAgent(ctx context.Context, link string) (*peer, error) {
	if len(link) > 8450 {
		return nil, errCode
	}
	match := agentLink.FindStringSubmatch(link)
	if match == nil || len(match[2]) < 18 {
		return nil, errCode
	}
	p, err := connect(pairing{Mode: "tailcat", Address: match[2], Relay: match[1]})
	if err != nil {
		return nil, err
	}
	p.agent, p.code = true, ""
	c.mu.Lock()
	old := c.current
	c.mu.Unlock()
	if old != nil && old.agent && old.tc.Server == p.tc.Server {
		// Duplicate delivery must not discard the key already pinned by the phone.
		p.close()
		p = old
	} else if err = c.startPeer(p); err != nil {
		return nil, err
	}
	timer := time.NewTimer(35 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(80 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if p != old {
				c.disconnect(p, "idle")
			}
			return nil, errConnection
		case <-p.ctx.Done():
			if c.status().Phase == "removed" {
				return nil, errRemoved
			}
			return nil, errConnection
		case <-timer.C:
			// Only bound this one stdio request. The same authenticated
			// connector keeps trying without a deadline in the background.
			return nil, errors.New("正在后台自动连接，请保持进程运行，稍后用无参数 devices 查询。")
		case <-tick.C:
			if c.status().Phase == "suspended" {
				return nil, errSuspended
			}
			if c.active() == p {
				return p, nil
			}
		}
	}
}

// Only the per-peer monitor performs retries. A tool failure can wake it,
// but its request body is never queued, copied or replayed.
func (c *connector) recoverPeer(p *peer) {
	c.peerFailure(p, errConnection)
}

// Invoked by the monitor and by foreground requests. A late response
// from an earlier phone must not delete a replacement peer's profile.
func (c *connector) peerFailure(p *peer, err error) {
	c.mu.Lock()
	if p != c.current || p.mode != "tailcat" {
		c.mu.Unlock()
		return
	}
	if err == errRemoved {
		saved := c.store.forget(p) == nil
		c.current, c.phase, c.preview, c.toolset = nil, "removed", "", nil
		if !saved {
			c.phase = "remove_failed"
		}
		c.store.release()
		c.mu.Unlock()
		if saved {
			ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
			if resp, e := p.request(ctx, "POST", "/session/removed", nil, http.Header{"X-FieldLens-Session": {"removed"}}); e == nil {
				resp.Body.Close()
			}
			cancel()
		}
		p.close()
		return
	}
	defer c.mu.Unlock()
	wake := c.phase == "ready"
	if err == errSuspended {
		c.phase, c.preview = "suspended", ""
		select {
		case <-p.firstReady:
		default:
			close(p.firstReady)
		}
	} else if wake || c.phase == "suspended" {
		c.phase = "reconnecting"
	}
	if wake {
		select {
		case p.recheck <- struct{}{}:
		default:
		}
	}
}

func (p *peer) heartbeat() error {
	ctx, cancel := context.WithTimeout(p.ctx, 6*time.Second)
	defer cancel()
	_, err := p.rpc(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	return err
}

func (c *connector) establish(p *peer) {
	delay := time.Second
	for p.ctx.Err() == nil {
		c.mu.Lock()
		if c.current != p {
			c.mu.Unlock()
			return
		}
		phase := c.phase
		c.mu.Unlock()
		if phase == "ready" || phase == "suspended" {
			// During a deliberate pause only a small status heartbeat is
			// sent. No device queries or tool calls until the phone reopens.
			select {
			case <-p.ctx.Done():
				return
			case <-p.recheck:
				continue
			case <-time.After(5 * time.Second):
			}
			if err := p.heartbeat(); err != nil {
				c.peerFailure(p, err)
				continue
			}
			if phase == "ready" {
				continue
			}
		}
		// Always verify devices before enabling tools, including after a pause.
		if err := p.probe(p.ctx); err != nil {
			if p.mode != "tailcat" {
				c.disconnect(p, "failed")
				return
			}
			c.peerFailure(p, err)
			if err == errRemoved {
				return
			}
			if err == errSuspended {
				continue
			}
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, 8*time.Second)
			continue
		}
		delay = time.Second
		c.mu.Lock()
		if c.current != p {
			c.mu.Unlock()
			return
		}
		c.phase = "ready"
		select {
		case <-p.firstReady:
		default:
			close(p.firstReady)
		}
		c.mu.Unlock()
		if p.mode != "tailcat" {
			return
		}
	}
}
