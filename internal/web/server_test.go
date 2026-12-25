package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func openSSE(t *testing.T, url string) (cancel func()) {
	t.Helper()
	ctx, cancelCtx := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/events", nil)
	if err != nil {
		cancelCtx()
		t.Fatalf("NewRequest failed: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancelCtx()
		t.Fatalf("GET /api/events failed: %v", err)
	}
	// Read the initial state event line so the server has definitely registered the client.
	br := bufio.NewReader(resp.Body)
	if _, err := br.ReadString('\n'); err != nil {
		resp.Body.Close()
		cancelCtx()
		t.Fatalf("failed reading initial SSE event: %v", err)
	}
	return func() {
		cancelCtx()
		resp.Body.Close()
	}
}

func TestAutoExitWhenAllTabsClose(t *testing.T) {
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	defer sender.Stop()

	shutdownCh := make(chan struct{}, 1)
	mgr := state.NewManager(sender)
	srv, err := NewServer(mgr, Options{
		ListenAddr: "127.0.0.1:0",
		ListenPort: 8080,
		AutoExit:   true,
		ExitGrace:  120 * time.Millisecond,
		OnShutdown: func() {
			select {
			case shutdownCh <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Two tabs open (e.g. PC + smartphone)
	closeTab1 := openSSE(t, ts.URL)
	closeTab2 := openSSE(t, ts.URL)

	// Closing tab 1 must NOT trigger shutdown while tab 2 is open
	closeTab1()
	select {
	case <-shutdownCh:
		t.Fatal("shutdown fired while second tab was still open")
	case <-time.After(220 * time.Millisecond):
	}

	// Closing tab 2, then reconnecting within grace (F5 reload) must cancel shutdown
	closeTab2()
	time.Sleep(40 * time.Millisecond)
	closeReloaded := openSSE(t, ts.URL)
	select {
	case <-shutdownCh:
		t.Fatal("shutdown fired despite reload reconnection within grace period")
	case <-time.After(220 * time.Millisecond):
	}

	// Closing the last remaining tab triggers shutdown after grace period
	closeReloaded()
	select {
	case <-shutdownCh:
	case <-time.After(600 * time.Millisecond):
		t.Fatal("expected auto-exit shutdown after all tabs closed")
	}
}

func TestIPSuggestionsAndPollEndpoints(t *testing.T) {
	_, _, ts := newTestServer(t)

	// GET /api/ip-suggestions should include global broadcast (255.255.255.255) and localhost (127.0.0.1)
	resp, err := http.Get(ts.URL + "/api/ip-suggestions")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/ip-suggestions failed: %v", err)
	}
	var sugRes struct {
		Suggestions []IPSuggestion `json:"suggestions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sugRes); err != nil {
		t.Fatalf("decode /api/ip-suggestions failed: %v", err)
	}
	resp.Body.Close()

	hasGlobalBcast := false
	hasLocalhost := false
	for _, s := range sugRes.Suggestions {
		if s.IP == artnet.DefaultBroadcastIP && s.Kind == "broadcast" {
			hasGlobalBcast = true
		}
		if s.IP == artnet.DefaultTargetIP && s.Kind == "localhost" {
			hasLocalhost = true
		}
	}
	if !hasGlobalBcast || !hasLocalhost {
		t.Fatalf("expected broadcast & localhost suggestions, got: %+v", sugRes.Suggestions)
	}

	// POST /api/poll with no Art-Net nodes running must return ok=false (not falsely OK via localhost ping)
	resp, err = http.Post(ts.URL+"/api/poll", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/poll failed: %v", err)
	}
	var pollRes struct {
		OK          bool              `json:"ok"`
		Nodes       []artnet.PollNode `json:"nodes"`
		Suggestions []IPSuggestion    `json:"suggestions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&pollRes); err != nil {
		t.Fatalf("decode /api/poll failed: %v", err)
	}
	resp.Body.Close()
	if pollRes.OK || len(pollRes.Suggestions) == 0 {
		t.Fatalf("expected ok=false when no Art-Net node replies, got: %+v", pollRes)
	}
}

func TestVisualizerDMXAndAdvancedSettingsEndpoints(t *testing.T) {
	_, _, ts := newTestServer(t)

	// GET /api/serial-ports returns JSON array
	resp, err := http.Get(ts.URL + "/api/serial-ports")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/serial-ports failed: %v", err)
	}
	resp.Body.Close()

	// PUT /api/target-ip accepts IP:Port
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/target-ip", strings.NewReader(`{"target_ip":"127.0.0.1:6455"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/target-ip with port failed: %v", err)
	}
	var snap state.Snapshot
	_ = json.NewDecoder(resp.Body).Decode(&snap)
	resp.Body.Close()
	if snap.TargetIP != "127.0.0.1" || snap.Port != 6455 {
		t.Fatalf("expected 127.0.0.1:6455, got: %+v", snap)
	}

	// PUT /api/settings enables per-page IP
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/settings", strings.NewReader(`{"per_page_ip":true}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings failed: %v", err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&snap)
	resp.Body.Close()
	if !snap.Settings.PerPageIP {
		t.Fatalf("expected per_page_ip=true: %+v", snap)
	}

	// PUT /api/pages/{id}/target-ip sets page IP:Port
	p1 := snap.Pages[0].ID
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/pages/"+p1+"/target-ip", strings.NewReader(`{"target_ip":"192.168.1.77:6456"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT page target-ip failed: %v", err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&snap)
	resp.Body.Close()
	if snap.Pages[0].TargetIP != "192.168.1.77" || snap.Pages[0].TargetPort != 6456 {
		t.Fatalf("expected page target 192.168.1.77:6456, got: %+v", snap.Pages[0])
	}

	// Add fader and set ch1=240, then verify GET /api/dmx returns 512 channels with ch1=240
	resp, err = http.Post(ts.URL+"/api/pages/"+p1+"/faders", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST fader failed: %v", err)
	}
	var addRes struct {
		Fader state.Fader `json:"fader"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&addRes)
	resp.Body.Close()

	req, _ = http.NewRequest(http.MethodPatch, ts.URL+"/api/pages/"+p1+"/faders/"+addRes.Fader.ID, strings.NewReader(`{"value":240}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH fader failed: %v", err)
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/dmx?universe=0&target_ip=192.168.1.77")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/dmx failed: %v", err)
	}
	var dmxSnap state.DMXMonitorSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&dmxSnap); err != nil {
		t.Fatalf("decode /api/dmx failed: %v", err)
	}
	resp.Body.Close()
	if len(dmxSnap.Values) != 512 || dmxSnap.Values[0] != 240 {
		t.Fatalf("unexpected DMX snapshot: len=%d ch1=%d", len(dmxSnap.Values), dmxSnap.Values[0])
	}
}
