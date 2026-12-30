package main

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestWindowsProfile(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	s := localProfile()
	if err := s.acquire(); err != nil {
		t.Fatal("lock", err)
	}
	defer s.release()
	other := localProfile()
	defer other.release()
	if other.acquire() != errBusy {
		t.Fatal("concurrent connector used the same identity")
	}
	server := key.NewNode()
	ci := tailcat.ConnInfo{
		ServerPublic:      tailcat.NodePublic{NodePublic: server.Public()},
		ServerDiscoPublic: tailcat.DiscoPublicForNode(server),
		PresharedKey:      tailcat.NewPresharedKey(),
		Region:            []*tailcfg.DERPRegion{{Nodes: []*tailcfg.DERPNode{{HostName: "tc301a.ipn.dev"}}}},
	}
	p, err := connect(pairing{Mode: "tailcat", Address: string(ci.Addr())})
	if err != nil {
		t.Fatal("test invitation")
	}
	defer p.close()
	p.agent = true
	if s.save(p) != nil || s.save(p) != nil {
		t.Fatal("protected write or replacement failed")
	}
	ciphertext, err := os.ReadFile(s.path)
	raw, _ := p.tc.Key.MarshalText()
	if err != nil || len(ciphertext) == 0 || bytes.Contains(ciphertext, raw) || bytes.Contains(ciphertext, []byte(p.tc.Server)) {
		t.Fatal("missing or unprotected state")
	}
	s.release()
	if other.acquire() != nil {
		t.Fatal("lock not released")
	}
	state, err := other.load()
	if err != nil || !state.Agent || state.Key.Public() != p.tc.PublicKey() || state.Address != string(p.tc.Server) {
		t.Fatal("identity did not round-trip")
	}
	q, err := connectWithKey(pairing{Mode: "tailcat", Address: state.Address, Relay: state.Relay}, state.Key)
	if err != nil || q.tc.PublicKey() != p.tc.PublicKey() {
		t.Fatal("restored a different identity")
	}
	q.close()
	if other.forget(p) != nil || other.save(p) != errRemoved {
		t.Fatal("old invitation accepted after removal")
	}
	if _, err := os.Stat(other.path); !os.IsNotExist(err) {
		t.Fatal("pairing was not deleted")
	}
	other.release()
	removed := &connector{store: s, phase: "idle"}
	removed.resumeOnStart(context.Background())
	if removed.status().Phase != "removed" || s.lock != nil || removed.current != nil {
		t.Fatal("retried a removed connection on restart")
	}
	if other.acquire() != nil {
		t.Fatal("profile still busy")
	}
	ci.PresharedKey = tailcat.NewPresharedKey()
	next, err := connect(pairing{Mode: "tailcat", Address: string(ci.Addr())})
	if err != nil {
		t.Fatal("replacement invitation")
	}
	defer next.close()
	if other.save(next) != nil {
		t.Fatal("fresh explicit invitation rejected")
	}
	if a, e := other.load(); e != nil || a.Address != string(next.tc.Server) {
		t.Fatal("fresh invitation not saved")
	}
	if os.WriteFile(s.path, []byte("invalid local record"), 0600) != nil {
		t.Fatal("test setup")
	}
	other.release()
	c := &connector{store: s, phase: "idle"}
	c.resumeOnStart(context.Background())
	if c.current != nil || c.status().Phase != "idle" || s.lock != nil {
		t.Fatal("invalid profile dialed or retained lock")
	}
}
