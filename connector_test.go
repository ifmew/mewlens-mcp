package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestAdmission(t *testing.T) {
	n := &tailcfg.DERPNode{HostName: "tc301a.ipn.dev", IPv4: "199.38.181.166"}
	ci := tailcat.ConnInfo{ServerPublic: tailcat.NodePublic{NodePublic: key.NewNode().Public()}, ServerDiscoPublic: tailcat.DiscoPublic{DiscoPublic: key.NewDisco().Public()}, Region: []*tailcfg.DERPRegion{{Nodes: []*tailcfg.DERPNode{n}}}}
	if checkInvite(ci.Addr(), "") == nil {
		t.Fatal("accepted invitation without PSK")
	}
	ci.PresharedKey[0] = 1
	if checkInvite(ci.Addr(), "") != nil {
		t.Fatal("public DERP rejected")
	}
	n.IPv4 = "127.0.0.1"
	if checkInvite(ci.Addr(), "") == nil {
		t.Fatal("unexpected loopback address")
	}
	n.HostName = "derp.example.org"
	n.IPv4 = ""
	a := ci.Addr()
	if checkInvite(a, "") == nil || checkInvite(a, "other.example.org") == nil || checkInvite(a, n.HostName) != nil {
		t.Fatal("private relay pinning failed")
	}
	n.InsecureForTests = true
	if checkInvite(ci.Addr(), n.HostName) == nil {
		t.Fatal("accepted insecure TLS option")
	}
	for _, s := range []string{"", "tcinvalid", "localhost", "https://example.org/", strings.Repeat("t", 8193)} {
		if checkInvite(tailcat.Addr(s), "") == nil {
			t.Fatal("invalid invitation accepted")
		}
	}
	for _, addr := range []string{"127.0.0.1", "::1", "169.254.1.10", "100.64.0.1", "8.8.8.8"} {
		if localSource(netip.MustParseAddr(addr)) != nil {
			t.Fatal("non-LAN address")
		}
	}
}

func TestPairEndpoint(t *testing.T) {
	c := &connector{host: "127.0.0.1:43123", token: "local-only", phase: "idle"}
	for _, tt := range []struct {
		host, origin, token string
		want                int
	}{
		{c.host, "http://" + c.host, c.token, 200},
		{"evil.invalid", "http://" + c.host, c.token, 403},
		{c.host, "http://evil.invalid", c.token, 403},
		{c.host, "", c.token, 403},
		{c.host, "http://" + c.host, "", 403},
	} {
		r := httptest.NewRequest("POST", "/status", nil)
		r.Host = tt.host
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("X-Pair", tt.token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		if w.Code != tt.want || strings.Contains(w.Body.String(), c.token) {
			t.Fatal("pair endpoint guard")
		}
	}
}

func TestStdio(t *testing.T) {
	c := &connector{phase: "idle", token: "must-never-appear"}
	opened := 0
	c.open = func() { opened++ }
	var out bytes.Buffer
	c.serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"devices"}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"connect","arguments":{"address":"reject-me"}}}
`), &out)
	if opened != 1 || strings.Contains(out.String(), c.token) || strings.Contains(out.String(), "reject-me") {
		t.Fatal("pairing data in stdio")
	}
	if bytes.Count(out.Bytes(), []byte("\n")) != 4 {
		t.Fatal("expected 4 responses")
	}
	var msgs = map[string]response{}
	dec := json.NewDecoder(&out)
	for dec.More() {
		var r response
		if e := dec.Decode(&r); e != nil {
			t.Fatal(e)
		}
		msgs[string(r.ID)] = r
	}
	if msgs["3"].Error == nil || len(known) != 9 || !strings.Contains(fmt.Sprint(msgs["1"].Result), "2025-06-18") || !strings.Contains(fmt.Sprint(msgs[`"a"`].Result), "isError:true") {
		t.Fatal("unexpected RPC response")
	}
}

func TestAgentConnection(t *testing.T) {
	c := &connector{phase: "idle", open: func() { t.Fatal("agent handoff opened the browser") }}
	var list struct {
		Tools []struct {
			InputSchema struct{ Properties map[string]any }
		}
	}
	if json.Unmarshal(catalog, &list) != nil || list.Tools[0].InputSchema.Properties["connection"] == nil {
		t.Fatal("missing devices connection parameter")
	}
	for _, code := range []string{"FL1::tc-invalid-example-value", "https://bad.invalid", "FL1::tc" + strings.Repeat("x", 8192), "FL1:127.0.0.1:tc-invalid-value", "not-a-link"} {
		b, _ := json.Marshal(map[string]any{"name": "devices", "arguments": map[string]string{"connection": code}})
		v, f := c.handle(context.Background(), message{Method: "tools/call", Params: b})
		out, _ := json.Marshal(v)
		if f != nil || bytes.Contains(out, []byte(code)) || !bytes.Contains(out, []byte(`"isError":true`)) || c.current != nil {
			t.Fatal("invalid handoff connected or leaked")
		}
	}
}

func TestCaptureOptIn(t *testing.T) {
	ctx := context.Background()
	q := message{Method: "tools/list"}
	call := message{Method: "tools/call", Params: json.RawMessage(`{"name":"capture_status","arguments":{"device_id":"phone"}}`)}
	for _, c := range []*connector{
		{capture: true, phase: "pending", current: &peer{mode: "tailcat"}},
		{capture: true, phase: "ready", current: &peer{mode: "wifi"}},
		{capture: false, phase: "ready", current: &peer{mode: "tailcat"}},
		{capture: true},
	} {
		v, e := c.handle(ctx, q)
		if e != nil || !bytes.Equal(v.(json.RawMessage), catalog) {
			t.Fatal("changed base catalog")
		}
		if _, e = c.handle(ctx, call); e == nil || e.Code != -32602 {
			t.Fatal("capture should not run")
		}
	}
}

func TestCaptureInstructions(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		c := &connector{capture: enabled}
		info, err := c.handle(context.Background(), message{Method: "initialize"})
		if err != nil {
			t.Fatal(err)
		}
		guide := info.(map[string]any)["instructions"].(string)
		for _, name := range []string{"tools/list", "capture_file", "capture_status", "capture_range", "capture_result"} {
			if strings.Contains(guide, name) != enabled {
				t.Fatalf("capture=%v: unexpected guidance for %s", enabled, name)
			}
		}
	}
}

func TestCaptureCatalog(t *testing.T) {
	var tools []any
	entry := func(n string) map[string]any {
		return map[string]any{"name": n, "inputSchema": map[string]string{"type": "object"}}
	}
	tools = append(tools, entry("extra"), entry("devices"))
	raw := func() json.RawMessage { x, _ := json.Marshal(map[string]any{"tools": tools}); return x }
	for name := range captureNames {
		if !bytes.Equal(captureCatalog(raw()), catalog) {
			t.Fatal("partial extension")
		}
		tools = append(tools, entry(name))
	}
	var result struct{ Tools []struct{ Name string } }
	if json.Unmarshal(captureCatalog(raw()), &result) != nil || len(result.Tools) != 15 {
		t.Fatal("expected 9+6")
	}
	for i, v := range result.Tools {
		if i < 9 && !known[v.Name] || i >= 9 && !captureNames[v.Name] {
			t.Fatal("wrong tool exposed")
		}
	}
	// New phones describe read-only tools and mode-specific arguments.
	// Preserve these alongside older definitions with no annotations.
	for _, item := range tools {
		tool := item.(map[string]any)
		if tool["name"] == "capture_range" {
			tool["title"] = "读取指定页或行的图片"
			tool["annotations"] = map[string]bool{"readOnlyHint": true, "openWorldHint": false}
			tool["inputSchema"] = map[string]any{"type": "object", "properties": map[string]any{
				"text_bits": map[string]any{"type": "integer", "default": 2},
			}}
		}
	}
	var merged struct{ Tools []json.RawMessage }
	if err := json.Unmarshal(captureCatalog(raw()), &merged); err != nil || len(merged.Tools) != 15 {
		t.Fatal("missing capture metadata")
	}
	for i, item := range tools[2:] {
		want, _ := json.Marshal(item)
		if !bytes.Equal(merged.Tools[9+i], want) {
			t.Fatalf("connector changed capture definition %d", i)
		}
	}
	tools = append(tools, entry("capture_file"))
	if !bytes.Equal(captureCatalog(raw()), catalog) {
		t.Fatal("duplicate name")
	}
	tools = tools[:len(tools)-1]
	tools[2].(map[string]any)["inputSchema"] = nil
	if !bytes.Equal(captureCatalog(raw()), catalog) {
		t.Fatal("malformed extension")
	}
}

func TestPreviewScopeAndCancellation(t *testing.T) {
	const path = "/preview/b2358643-f097-4e11-b433-d061136c4293/"
	p := &peer{authority: phoneHost}
	p.init()
	c := &connector{phase: "ready", current: p, host: "127.0.0.1:40555"}
	links := func(u string) []byte {
		return []byte(fmt.Sprintf(`{"structuredContent":{"url":"%s","mjpeg_url":"%slive.mjpg"}}`, u, u))
	}
	for _, u := range []string{"https://evil.invalid" + path, "http://" + phoneHost + "/mcp", "http://" + phoneHost + path + "../"} {
		if _, err := c.publish(p, links(u)); err == nil {
			t.Fatal("replaced upstream path")
		}
	}
	raw, err := c.publish(p, links("http://"+phoneHost+path))
	if err != nil || bytes.Contains(raw, []byte(phoneHost)) || bytes.Count(raw, []byte(c.host)) != 4 {
		t.Fatal("preview links were not both rewritten")
	}
	check := func(path string, want int) {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = c.host
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("preview %s got %v", path, w.Code)
		}
	}
	check(path, 200)
	check("/preview/current", 410)
	check(path+"other", 404)
	check(path+"tailcat", 404)
	p.mode = "tailcat"
	check(path+"tailcat", 204)
	c.recoverPeer(p)
	check(path+"tailcat", 503)
	check("/preview/other/tailcat", 404)
	c.disconnect(p, "lost")
	check(path, 410)
	check(path+"tailcat", 410)
	if p.ctx.Err() == nil {
		t.Fatal("active request context not cancelled")
	}
}

func TestNoReplayOrRedirect(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/mcp" || r.Method != "POST" {
			t.Error("unexpected request")
		}
		io.Copy(io.Discard, r.Body)
		http.Redirect(w, r, "/elsewhere", 307)
	}))
	defer server.Close()
	p := &peer{authority: strings.TrimPrefix(server.URL, "http://")}
	p.init()
	p.transport.DialContext = nil
	defer p.close()
	if _, err := p.rpc(context.Background(), []byte("{}")); err == nil || calls != 1 {
		t.Fatal("redirect or replay")
	}
}

func TestSessionSignalsRequireTailcatAndExactStatus(t *testing.T) {
	for _, tc := range []struct {
		mode, signal string
		code         int
		want         error
	}{
		{"wifi", "removed", 410, errConnection},
		{"wifi", "suspended", 503, errConnection},
		{"tailcat", "", 410, errConnection},
		{"tailcat", "removed", 503, errConnection},
		{"tailcat", "suspended", 410, errConnection},
		{"tailcat", "removed", 410, errRemoved},
		{"tailcat", "suspended", 503, errSuspended},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-FieldLens-Session", tc.signal)
			w.WriteHeader(tc.code)
		}))
		p := &peer{mode: tc.mode, authority: strings.TrimPrefix(server.URL, "http://")}
		p.init()
		p.transport.DialContext = nil
		_, err := p.rpc(context.Background(), []byte("{}"))
		p.close()
		server.Close()
		if err != tc.want {
			t.Fatalf("unexpected signal from %s %s %d", tc.mode, tc.signal, tc.code)
		}
	}
}

func TestCloseResumeAndRemove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &peer{mode: "tailcat", authority: phoneHost}
		p.init()
		c := &connector{capture: true, open: func() { t.Error("unexpected browser") }}
		var status, probes, pings, acks atomic.Int32
		p.transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				req, err := http.ReadRequest(bufio.NewReader(server))
				if err != nil {
					return
				}
				body, _ := io.ReadAll(req.Body)
				req.Body.Close()
				if req.URL.Path == "/session/removed" && req.Header.Get("X-FieldLens-Session") == "removed" && req.ContentLength == 0 {
					acks.Add(1)
					fmt.Fprint(server, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
					return
				}
				var reply string
				switch {
				case bytes.Contains(body, []byte("devices")):
					probes.Add(1)
					reply = `{"id":1,"result":{"content":[{"text":"[{\"device_id\":\"phone\",\"network\":\"tailcat\",\"online\":true}]" }]}}`
				case bytes.Contains(body, []byte("ping")):
					pings.Add(1)
					reply = `{"id":1,"result":{}}`
				default:
					t.Error("unexpected tool request while suspended")
					return
				}
				switch status.Load() {
				case 503:
					fmt.Fprint(server, "HTTP/1.1 503 Service Unavailable\r\nX-FieldLens-Session: suspended\r\nContent-Length: 0\r\n\r\n")
				case 410:
					fmt.Fprint(server, "HTTP/1.1 410 Gone\r\nX-FieldLens-Session: removed\r\nContent-Length: 0\r\n\r\n")
				default:
					fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(reply), reply)
				}
			}()
			return client, nil
		}
		if err := c.startPeer(p); err != nil {
			t.Fatal(err)
		}
		defer c.disconnect(nil, "idle")
		synctest.Wait()
		if c.active() != p {
			t.Fatal("did not connect")
		}
		status.Store(503)
		time.Sleep(time.Minute)
		synctest.Wait()
		if c.status().Phase != "suspended" || c.active() != nil || probes.Load() != 1 || pings.Load() < 2 {
			t.Fatal("close was treated as a network outage")
		}
		q := message{Method: "tools/call", Params: json.RawMessage(`{"name":"take_photo","arguments":{"device_id":"phone"}}`)}
		v, _ := c.handle(context.Background(), q)
		if !strings.Contains(fmt.Sprint(v), "已关闭 MCP") {
			t.Fatal("missing pause status")
		}
		status.Store(200)
		time.Sleep(8 * time.Second)
		synctest.Wait()
		if c.active() != p || probes.Load() != 2 {
			t.Fatal("did not revalidate devices on resume")
		}
		c.peerFailure(&peer{mode: "tailcat"}, errRemoved)
		if c.active() != p {
			t.Fatal("stale peer removed current profile")
		}
		status.Store(410)
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if c.status().Phase != "removed" || acks.Load() != 1 || p.ctx.Err() == nil {
			t.Fatal("removal not acknowledged")
		}
		count := pings.Load()
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if probes.Load() != 2 || count != pings.Load() || acks.Load() != 1 {
			t.Fatal("retried after removal")
		}
	})
}

// Keep the real HTTP, monitor, retry timers and MCP dispatch. Only the
// network is simulated, so a day-long outage fits in a unit test.
func TestAutomaticReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &peer{mode: "tailcat", authority: phoneHost}
		p.init()
		c := &connector{capture: true, open: func() { t.Error("unexpected browser") }}
		var online atomic.Bool
		var commands, probes atomic.Int32
		p.transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				req, err := http.ReadRequest(bufio.NewReader(server))
				if err != nil {
					return
				}
				body, _ := io.ReadAll(req.Body)
				req.Body.Close()
				if bytes.Contains(body, []byte("act_and_observe")) {
					commands.Add(1)
					// Simulate losing the reply after an action was executed.
					online.Store(false)
					return
				}
				probes.Add(1)
				if !online.Load() {
					return
				}
				reply := `{"jsonrpc":"2.0","id":1,"result":{}}`
				if bytes.Contains(body, []byte("devices")) {
					reply = `{"id":1,"result":{"content":[{"text":"[{\"device_id\":\"phone\",\"network\":\"tailcat\",\"online\":true}]" }]}}`
				}
				fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(reply), reply)
			}()
			return client, nil
		}
		if err := c.startPeer(p); err != nil {
			t.Fatal(err)
		}
		defer c.disconnect(nil, "idle")
		expect := func(want string) {
			t.Helper()
			synctest.Wait()
			if got := c.status().Phase; got != want {
				t.Fatalf("phase %s, want %s", got, want)
			}
		}
		time.Sleep(2 * time.Hour)
		expect("pending")
		online.Store(true)
		time.Sleep(10 * time.Second)
		expect("ready")
		online.Store(false)
		time.Sleep(100 * time.Second)
		expect("reconnecting")
		offline := func(name string) {
			t.Helper()
			v, f := c.handle(context.Background(), message{Method: "tools/call", Params: json.RawMessage(`{"name":"` + name + `","arguments":{}}`)})
			if f != nil || !strings.Contains(fmt.Sprint(v), "自动重连") {
				t.Fatalf("missing recovery status for %s", name)
			}
		}
		offline("devices")
		offline("capture_status")
		offline("act_and_observe")
		if commands.Load() != 0 {
			t.Fatal("offline action queued or sent")
		}
		online.Store(true)
		time.Sleep(10 * time.Second)
		expect("ready")
		offline("act_and_observe")
		time.Sleep(24 * time.Hour)
		expect("reconnecting")
		online.Store(true)
		time.Sleep(10 * time.Second)
		expect("ready")
		if c.active() != p || commands.Load() != 1 {
			t.Fatal("peer replaced or action replayed")
		}
		online.Store(false)
		time.Sleep(time.Minute)
		expect("reconnecting")
		c.disconnect(nil, "idle")
		expect("idle")
		count := probes.Load()
		online.Store(true)
		time.Sleep(2 * time.Hour)
		expect("idle")
		if probes.Load() != count || p.ctx.Err() == nil {
			t.Fatal("continued retrying after explicit stop")
		}
	})
}
