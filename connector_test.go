package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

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
	c.disconnect(p, "lost")
	check(path, 410)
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
