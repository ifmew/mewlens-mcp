package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

//go:embed pair.html
var pairPage []byte

//go:embed third_party/jsQR.js
var qrJS []byte

//go:embed preview.html
var previewPage []byte

//go:embed THIRD_PARTY.txt
var notices []byte

var previewPath = regexp.MustCompile(`^/preview/[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}/$`)

func (c *connector) publish(p *peer, raw json.RawMessage) (json.RawMessage, error) {
	var value struct {
		IsError bool `json:"isError"`
		Links   struct {
			URL   string `json:"url"`
			MJPEG string `json:"mjpeg_url"`
		} `json:"structuredContent"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return nil, errConnection
	}
	if value.IsError {
		return raw, nil
	}
	prefix := "http://" + p.authority
	path := strings.TrimPrefix(value.Links.URL, prefix)
	if !strings.HasPrefix(value.Links.URL, prefix) || !previewPath.MatchString(path) || value.Links.MJPEG != value.Links.URL+"live.mjpg" {
		return nil, errConnection
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current != p || c.phase != "ready" {
		return nil, errConnection
	}
	c.preview = path
	value.Links.URL = "http://" + c.host + path
	value.Links.MJPEG = value.Links.URL + "live.mjpg"
	blob, _ := json.Marshal(value.Links)
	return json.Marshal(map[string]any{"structuredContent": value.Links, "content": []any{map[string]string{"type": "text", "text": string(blob)}}})
}

func newConnector() (c *connector, listener net.Listener, err error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	var b [32]byte
	rand.Read(b[:])
	c = &connector{host: l.Addr().String(), token: hex.EncodeToString(b[:]), phase: "idle"}
	c.open = func() { showWindow(c.address()) }
	return c, l, nil
}
func (c *connector) address() string { return "http://" + c.host + "/#" + c.token }
func (c *connector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	origin := r.Header.Get("Origin")
	site := r.Header.Get("Sec-Fetch-Site")
	if r.Host != c.host || r.URL.IsAbs() || r.URL.RawQuery != "" || r.URL.RawPath != "" ||
		(origin != "" && origin != "http://"+c.host) || (site != "" && site != "none" && site != "same-origin" && r.Header.Get("Sec-Fetch-Mode") != "navigate") {
		w.WriteHeader(403)
		return
	}
	path := r.URL.Path
	if path == "/" && r.Method == "GET" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.Write(pairPage)
		return
	}
	if path == "/qr.js" && r.Method == "GET" {
		h.Set("Content-Type", "text/javascript")
		w.Write(qrJS)
		return
	}
	if path == "/license" && r.Method == "GET" {
		h.Set("Content-Type", "text/plain")
		w.Write(notices)
		return
	}
	if strings.HasPrefix(path, "/preview/") {
		c.view(w, r)
		return
	}
	if r.Method != "POST" || origin != "http://"+c.host || r.Header.Get("X-Pair") != c.token || r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(403)
		return
	}
	h.Set("Content-Type", "application/json")
	switch path {
	case "/connect":
		var cfg pairing
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12<<10))
		if err != nil || json.Unmarshal(body, &cfg) != nil {
			w.WriteHeader(400)
			return
		}
		if err = c.pair(cfg); err != nil {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
	case "/disconnect":
		c.disconnect(nil, "paused")
	case "/status":
	default:
		w.WriteHeader(404)
		return
	}
	json.NewEncoder(w).Encode(c.status())
}

// Only the exact current phone path can be used. Never forward remote HTML,
// scripts, cookies, redirects or general-purpose HTTP requests into localhost.
func (c *connector) view(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	p, path, phase := c.current, c.preview, c.phase
	c.mu.Unlock()
	if p == nil || path == "" {
		w.WriteHeader(410)
		return
	}
	endpoint := r.URL.Path
	// An interrupted viewer may resume only its own Tailcat session. Never
	// disclose the current preview path or restart a microphone or voice call.
	if endpoint == path+"tailcat" && r.Method == "GET" && p.mode == "tailcat" {
		if phase == "reconnecting" {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	if endpoint == path && r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(previewPage)
		return
	}
	if endpoint == "/preview/current" {
		// An old tab must not discover the next pairing's stream.
		w.WriteHeader(410)
		return
	}
	hdr := http.Header{}
	var data []byte
	stream := endpoint == path+"live.mjpg" && r.Method == "GET"
	if !stream {
		if endpoint != path+"voice" || r.Method != "POST" || r.Header.Get("Origin") != "http://"+c.host || r.Header.Get("Content-Type") != "application/octet-stream" {
			w.WriteHeader(404)
			return
		}
		var err error
		data, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		for _, k := range []string{"Content-Type", "X-FieldLens-Voice", "X-Voice-Action", "X-Voice-Id"} {
			hdr.Set(k, r.Header.Get(k))
		}
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	res, err := p.request(ctx, r.Method, endpoint, data, hdr)
	if err != nil {
		if ctx.Err() == nil {
			c.recoverPeer(p)
		}
		w.WriteHeader(502)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		if res.StatusCode >= 400 && res.StatusCode <= 599 {
			w.WriteHeader(res.StatusCode)
		} else {
			w.WriteHeader(502)
		}
		return
	}
	if stream {
		if res.Header.Get("Content-Type") != "multipart/x-mixed-replace; boundary=lens" {
			w.WriteHeader(502)
			return
		}
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=lens")
		w.Header().Set("X-FieldLens-Voice", res.Header.Get("X-FieldLens-Voice"))
		buf := make([]byte, 32<<10)
		ctrl := http.NewResponseController(w)
		for {
			n, err := res.Body.Read(buf)
			if n > 0 {
				ctrl.SetWriteDeadline(time.Now().Add(12 * time.Second))
				if _, e := w.Write(buf[:n]); e != nil {
					return
				}
				if e := ctrl.Flush(); e != nil && !errors.Is(e, http.ErrNotSupported) {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	audio, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
	if err != nil || len(audio) > 64<<10 || res.Header.Get("Content-Type") != "application/octet-stream" {
		w.WriteHeader(502)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Voice-Id", res.Header.Get("X-Voice-Id"))
	w.Header().Set("X-Voice-State", res.Header.Get("X-Voice-State"))
	io.Copy(w, bytes.NewReader(audio))
}
