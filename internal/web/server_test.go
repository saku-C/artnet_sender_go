package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/saku-C/artnet_sender_go/internal/artnet"
	"github.com/saku-C/artnet_sender_go/internal/state"
)

func newTestServer(t *testing.T) (*Server, *artnet.Sender, *httptest.Server) {
	t.Helper()
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	mgr := state.NewManager(sender)
	srv, err := NewServer(mgr, Options{ListenAddr: "127.0.0.1:0", ListenPort: 8080})
	if err != nil {
		sender.Stop()
		t.Fatalf("NewServer failed: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		sender.Stop()
	})
	return srv, sender, ts
}

func TestStaticAndInfoEndpoints(t *testing.T) {
	_, _, ts := newTestServer(t)

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got %d", resp.StatusCode)
	}

	resp2, err := http.Get(ts.URL + "/api/info")
	if err != nil {
		t.Fatalf("GET /api/info failed: %v", err)
	}
	defer resp2.Body.Close()
	var info map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&info); err != nil {
		t.Fatalf("decode /api/info failed: %v", err)
	}
	if info["version"] == "" {
		t.Fatalf("expected non-empty version in /api/info: %+v", info)
	}
}

func TestFullCRUDImportExportFlow(t *testing.T) {
	_, sender, ts := newTestServer(t)

	// Initial state
	resp, err := http.Get(ts.URL + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state failed: %v", err)
	}
	var snap state.Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode state failed: %v", err)
	}
	resp.Body.Close()
	if len(snap.Pages) != 1 || snap.TargetIP != "127.0.0.1" {
		t.Fatalf("unexpected initial state: %+v", snap)
	}
	p1 := snap.Pages[0].ID

	// Update target IP
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/target-ip", strings.NewReader(`{"target_ip":"192.168.1.99"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/target-ip failed: %v", err)
	}
	resp.Body.Close()

	// Reject invalid IP
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/target-ip", strings.NewReader(`{"target_ip":"bad"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad IP, got %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()

	// Add fader & patch value
	resp, err = http.Post(ts.URL+"/api/pages/"+p1+"/faders", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST fader failed: %v", err)
	}
	var addFaderRes struct {
		Fader state.Fader `json:"fader"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&addFaderRes)
	resp.Body.Close()

	req, _ = http.NewRequest(
		http.MethodPatch,
		ts.URL+"/api/pages/"+p1+"/faders/"+addFaderRes.Fader.ID,
		strings.NewReader(`{"name":"Spot L","value":210}`),
	)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH fader failed: %v", err)
	}
	resp.Body.Close()
	if sender.SnapshotUniverses()[0][0] != 210 {
		t.Fatalf("expected DMX ch1=210, got %d", sender.SnapshotUniverses()[0][0])
	}

	// Export JSON and re-import it
	resp, err = http.Get(ts.URL + "/api/export")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/export failed: %v", err)
	}
	var exported bytes.Buffer
	_, _ = exported.ReadFrom(resp.Body)
	resp.Body.Close()
	if !strings.Contains(exported.String(), `"Spot L"`) {
		t.Fatalf("exported JSON missing fader name: %s", exported.String())
	}

	resp, err = http.Post(ts.URL+"/api/import", "application/json", bytes.NewReader(exported.Bytes()))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/import failed: %v", err)
	}
	resp.Body.Close()
}
