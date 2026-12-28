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
	p := &peer{mode: cfg.Mode}
	addr := strings.TrimSpace(cfg.Address)
	switch cfg.Mode {
	case "tailcat":
		if err := checkInvite(tailcat.Addr(addr), strings.ToLower(strings.TrimSpace(cfg.Relay))); err != nil {
			return nil, err
		}
		p.authority = phoneHost
		p.tc = tailcat.NewClient(tailcat.Addr(addr))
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

// Best effort, only from a locally terminated, confirmed Tailcat session.
// A lost network still leaves the phone's own expiry and foreground guard.
func (p *peer) endSharing() {
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	resp, err := p.request(ctx, "POST", "/session/end", nil, http.Header{"X-Fieldlens-Session": {"end"}})
	if err == nil {
		resp.Body.Close()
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

func (p *peer) probe(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if p.tc != nil {
		if _, err := p.tc.Ping(ctx); err != nil {
			return false
		}
	}
	raw, err := p.rpc(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"devices","arguments":{}}}`))
	var answer struct{ Content []struct{ Text string } }
	var devices []struct {
		ID      string `json:"device_id"`
		Network string
		Online  bool
	}
	return err == nil && json.Unmarshal(raw, &answer) == nil && len(answer.Content) == 1 &&
		json.Unmarshal([]byte(answer.Content[0].Text), &devices) == nil && len(devices) == 1 &&
		devices[0].ID == "phone" && devices[0].Network == p.mode && devices[0].Online
}

type state struct {
	Phase       string `json:"phase"`
	Mode        string `json:"mode,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}
type connector struct {
	mu          sync.Mutex
	current     *peer
	phase       string
	preview     string
	host, token string
	open        func()
	lastOpened  time.Time
}

func (c *connector) status() state {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.current; p != nil {
		return state{c.phase, p.mode, p.code}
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
	end := c.phase == "ready" && phase == "idle" && p != nil && p.tc != nil
	c.current = nil
	c.phase = phase
	c.preview = ""
	c.mu.Unlock()
	if p != nil {
		if end {
			p.endSharing()
		}
		p.close()
	}
}

func (c *connector) pair(cfg pairing) error {
	p, err := connect(cfg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.current != nil {
		c.mu.Unlock()
		p.close()
		return errors.New("请先断开当前会话")
	}
	c.current = p
	c.phase = "pending"
	c.mu.Unlock()
	go c.establish(p)
	return nil
}
func (c *connector) establish(p *peer) {
	wait := 12 * time.Second
	if p.tc != nil {
		wait = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(p.ctx, wait)
	defer cancel()
	for !p.probe(ctx) {
		if p.tc == nil || ctx.Err() != nil {
			c.disconnect(p, "failed")
			return
		}
		select {
		case <-ctx.Done():
			c.disconnect(p, "failed")
			return
		case <-time.After(time.Second):
		}
	}
	c.mu.Lock()
	if p != c.current {
		c.mu.Unlock()
		return
	}
	c.phase = "ready"
	c.mu.Unlock()
	// Stop retaining the ephemeral key after the phone goes away.
	if p.tc == nil {
		return
	}
	misses := 0
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		ctx, cancel := context.WithTimeout(p.ctx, 6*time.Second)
		_, err := p.rpc(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		cancel()
		if err == nil {
			misses = 0
			continue
		}
		misses++
		if misses == 2 {
			c.disconnect(p, "lost")
			return
		}
	}
}
