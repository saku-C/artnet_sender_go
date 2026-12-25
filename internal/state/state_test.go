package state

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saku-C/artnet_sender_go/internal/artnet"
)

func TestParseStateJSONPagesAndLegacyFaders(t *testing.T) {
	raw := []byte(`{
		"target_ip": " 192.168.1.50 ",
		"pages": [
			{ "faders": [{ "channel": 1 }] },
			{
				"name": "  Spot  ",
				"faders": [{ "name": "  Spot 1 ", "universe": 1, "channel": 2, "value": 255 }]
			}
		]
	}`)

	fs, err := ParseStateJSON(raw)
	if err != nil {
		t.Fatalf("ParseStateJSON failed: %v", err)
	}
	if fs.TargetIP != "192.168.1.50" {
		t.Fatalf("unexpected target_ip: %q", fs.TargetIP)
	}
	if len(fs.Pages) != 2 {
		t.Fatalf("expected 2 pages, got %d", len(fs.Pages))
	}
	if fs.Pages[0].Name != "Page 1" || fs.Pages[0].Faders[0] != (FaderSpec{Name: "Fader", Universe: 0, Channel: 1, Value: 0}) {
		t.Fatalf("unexpected page 0: %+v", fs.Pages[0])
	}
	if fs.Pages[1].Name != "Spot" || fs.Pages[1].Faders[0] != (FaderSpec{Name: "Spot 1", Universe: 1, Channel: 2, Value: 255}) {
		t.Fatalf("unexpected page 1: %+v", fs.Pages[1])
	}

	legacy, err := ParseStateJSON([]byte(`{"faders":[{"channel":3,"value":120}]}`))
	if err != nil {
		t.Fatalf("legacy ParseStateJSON failed: %v", err)
	}
	if legacy.TargetIP != "127.0.0.1" || len(legacy.Pages) != 1 || legacy.Pages[0].Name != "Page 1" {
		t.Fatalf("unexpected legacy state: %+v", legacy)
	}
	if legacy.Pages[0].Faders[0] != (FaderSpec{Name: "Fader", Universe: 0, Channel: 3, Value: 120}) {
		t.Fatalf("unexpected legacy fader: %+v", legacy.Pages[0].Faders[0])
	}
}

func TestParseStateJSONInvalidCases(t *testing.T) {
	badCases := []string{
		`[]`,
		`{}`,
		`{"pages":[]}`,
		`{"pages":[{"faders":[]}],"faders":[]}`,
		`{"target_ip":"bad-ip","faders":[]}`,
		`{"faders":[{"channel":true}]}`,
		`{"faders":[{"channel":1.5}]}`,
		`{"faders":[{"channel":1.0}]}`,
		`{"faders":[{"channel":"1"}]}`,
		`{"faders":[{"channel":513}]}`,
		`{"faders":[{"channel":0}]}`,
		`{"faders":[{"name":123,"channel":1}]}`,
		`{"faders":[{"channel":1,"extra":1}]}`,
		`{"pages":[{"name":1,"faders":[]}]}`,
		`{"pages":[{"faders":[],"extra":1}]}`,
		`{"pages":[{"faders":[]}]} trailing`,
	}

	for _, tc := range badCases {
		if _, err := ParseStateJSON([]byte(tc)); err == nil {
			t.Errorf("expected error for invalid JSON case: %s", tc)
		}
	}
}

func TestSaveAndLoadStateFileUTF8(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	orig := &FileState{
		TargetIP: "192.168.10.20",
		Pages: []PageSpec{
			{
				Name: "上手",
				Faders: []FaderSpec{
					{Name: "下手スポット", Universe: 1, Channel: 12, Value: 200},
				},
			},
		},
	}

	if err := SaveStateFile(path, orig); err != nil {
		t.Fatalf("SaveStateFile failed: %v", err)
	}
	raw, err := MarshalStateJSON(orig)
	if err != nil {
		t.Fatalf("MarshalStateJSON failed: %v", err)
	}
	if !strings.Contains(string(raw), "下手スポット") {
		t.Fatalf("expected unescaped UTF-8 Japanese string in JSON output: %s", string(raw))
	}

	loaded, err := LoadStateFile(path)
	if err != nil {
		t.Fatalf("LoadStateFile failed: %v", err)
	}
	if loaded.TargetIP != orig.TargetIP || len(loaded.Pages) != 1 || loaded.Pages[0].Name != "上手" {
		t.Fatalf("mismatch after load: %+v", loaded)
	}
	if loaded.Pages[0].Faders[0] != orig.Pages[0].Faders[0] {
		t.Fatalf("fader mismatch: got %+v want %+v", loaded.Pages[0].Faders[0], orig.Pages[0].Faders[0])
	}
}

func TestManagerAutoIncrementAddressChangeAndDeleteSemantics(t *testing.T) {
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	defer sender.Stop()

	mgr := NewManager(sender)
	snap := mgr.Snapshot()
	p1 := snap.Pages[0].ID

	// Add first fader -> (0, 1), second -> (0, 2)
	f1, _, err := mgr.AddFader(p1)
	if err != nil {
		t.Fatalf("AddFader 1 failed: %v", err)
	}
	if f1.Universe != 0 || f1.Channel != 1 {
		t.Fatalf("expected (0, 1), got (%d, %d)", f1.Universe, f1.Channel)
	}

	// Move f1 to (0, 512) and set value 150
	ch512 := 512
	v150 := 150
	if _, err := mgr.UpdateFader(p1, f1.ID, FaderPatch{Channel: &ch512, Value: &v150}); err != nil {
		t.Fatalf("UpdateFader failed: %v", err)
	}

	// Next fader should roll over to (1, 1)
	f2, _, err := mgr.AddFader(p1)
	if err != nil {
		t.Fatalf("AddFader 2 failed: %v", err)
	}
	if f2.Universe != 1 || f2.Channel != 1 {
		t.Fatalf("expected rollover (1, 1), got (%d, %d)", f2.Universe, f2.Channel)
	}

	// Add second page (empty); adding a fader on it should continue from previous page's last fader -> (1, 2)
	p2, _ := mgr.AddPage()
	f3, _, err := mgr.AddFader(p2.ID)
	if err != nil {
		t.Fatalf("AddFader on page 2 failed: %v", err)
	}
	if f3.Universe != 1 || f3.Channel != 2 {
		t.Fatalf("expected cross-page continuation (1, 2), got (%d, %d)", f3.Universe, f3.Channel)
	}

	// Change f1 channel from 512 to 10 -> old channel 512 must be zeroed and channel 10 gets 150
	ch10 := 10
	if _, err := mgr.UpdateFader(p1, f1.ID, FaderPatch{Channel: &ch10}); err != nil {
		t.Fatalf("UpdateFader address move failed: %v", err)
	}
	universes := sender.SnapshotUniverses()
	if universes[0][511] != 0 || universes[0][9] != 150 {
		t.Fatalf("expected old ch512=0 and new ch10=150, got ch512=%d ch10=%d", universes[0][511], universes[0][9])
	}

	// Deleting f1 must keep transmitting ch10=150
	if _, err := mgr.DeleteFader(p1, f1.ID); err != nil {
		t.Fatalf("DeleteFader failed: %v", err)
	}
	if sender.SnapshotUniverses()[0][9] != 150 {
		t.Fatal("deleting fader should preserve active DMX value")
	}

	// Cannot delete last page
	if _, err := mgr.DeletePage(p2.ID); err != nil {
		t.Fatalf("DeletePage p2 failed: %v", err)
	}
	if _, err := mgr.DeletePage(p1); err == nil {
		t.Fatal("expected error deleting last remaining page")
	}
}

func TestManagerImportPreservesStateOnError(t *testing.T) {
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	defer sender.Stop()

	mgr := NewManager(sender)
	p1 := mgr.Snapshot().Pages[0].ID
	f1, _, _ := mgr.AddFader(p1)
	v55 := 55
	_, _ = mgr.UpdateFader(p1, f1.ID, FaderPatch{Value: &v55})

	if _, err := mgr.ImportJSON([]byte(`{broken`)); err == nil {
		t.Fatal("expected error importing broken JSON")
	}
	if sender.SnapshotUniverses()[0][0] != 55 {
		t.Fatal("failed import must preserve previous DMX output")
	}

	good := []byte(`{
		"target_ip": "127.0.0.1",
		"pages": [
			{"name": "Front", "faders": [{"name": "Dim", "universe": 0, "channel": 2, "value": 200}]}
		]
	}`)
	snap, err := mgr.ImportJSON(good)
	if err != nil {
		t.Fatalf("ImportJSON failed: %v", err)
	}
	if len(snap.Pages) != 1 || snap.Pages[0].Name != "Front" {
		t.Fatalf("unexpected imported snapshot: %+v", snap)
	}
	u := sender.SnapshotUniverses()
	if u[0][0] != 0 || u[0][1] != 200 {
		t.Fatalf("expected replaced DMX state ch1=0 ch2=200, got ch1=%d ch2=%d", u[0][0], u[0][1])
	}
}

func TestExportJSONStrictUpstreamSchemaCompatibility(t *testing.T) {
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	defer sender.Stop()

	mgr := NewManager(sender)

	// Case 1: Initial empty page must export "faders": [] (never null) and contain no extra keys.
	rawEmpty, err := mgr.ExportJSON()
	if err != nil {
		t.Fatalf("ExportJSON (empty) failed: %v", err)
	}
	if !strings.Contains(string(rawEmpty), `"faders": []`) {
		t.Fatalf("expected empty faders array [], got:\n%s", string(rawEmpty))
	}
	if _, err := ParseStateJSON(rawEmpty); err != nil {
		t.Fatalf("exported empty state failed strict upstream parser: %v", err)
	}

	// Case 2: Multi-page populated state must contain ONLY upstream keys (no internal IDs/port/last_error).
	p1 := mgr.Snapshot().Pages[0].ID
	f1, _, _ := mgr.AddFader(p1)
	name := "Spot 1"
	val := 180
	_, _ = mgr.UpdateFader(p1, f1.ID, FaderPatch{Name: &name, Value: &val})
	p2, _ := mgr.AddPage()
	_, _ = mgr.RenamePage(p2.ID, "SFX")

	rawFull, err := mgr.ExportJSON()
	if err != nil {
		t.Fatalf("ExportJSON (full) failed: %v", err)
	}
	if _, err := ParseStateJSON(rawFull); err != nil {
		t.Fatalf("exported full state failed strict upstream parser: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(rawFull, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("expected only target_ip and pages at root, got keys: %v", decoded)
	}
	pages := decoded["pages"].([]any)
	p0 := pages[0].(map[string]any)
	if len(p0) != 2 {
		t.Fatalf("expected only name and faders in page, got: %v", p0)
	}
	fader0 := p0["faders"].([]any)[0].(map[string]any)
	if len(fader0) != 4 {
		t.Fatalf("expected only name/universe/channel/value in fader, got: %v", fader0)
	}
}

func TestBroadcastTargetIPExportCompatibility(t *testing.T) {
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	defer sender.Stop()

	mgr := NewManager(sender)

	snap, err := mgr.SetTargetIP(artnet.DefaultBroadcastIP)
	if err != nil || snap.TargetIP != artnet.DefaultBroadcastIP {
		t.Fatalf("unexpected broadcast state: %+v %v", snap, err)
	}

	raw, err := mgr.ExportJSON()
	if err != nil {
		t.Fatalf("ExportJSON in broadcast failed: %v", err)
	}
	parsed, err := ParseStateJSON(raw)
	if err != nil || parsed.TargetIP != artnet.DefaultBroadcastIP {
		t.Fatalf("exported broadcast JSON failed upstream parse: %+v %v", parsed, err)
	}
}

func TestPerPageIPAndSettingsAndDMXSnapshot(t *testing.T) {
	sender, err := artnet.NewSender()
	if err != nil {
		t.Fatalf("NewSender failed: %v", err)
	}
	defer sender.Stop()

	mgr := NewManager(sender)

	// Update Art-Net port and enable PerPageIP
	port6455 := 6455
	perPage := true
	snap, err := mgr.UpdateSettings(SettingsPatch{
		ArtNetPort: &port6455,
		PerPageIP:  &perPage,
	})
	if err != nil {
		t.Fatalf("UpdateSettings failed: %v", err)
	}
	if snap.Port != 6455 || !snap.Settings.PerPageIP {
		t.Fatalf("unexpected settings snapshot: %+v", snap.Settings)
	}

	p1 := snap.Pages[0].ID
	p2, _ := mgr.AddPage()

	if _, err := mgr.SetPageTargetIP(p1, "192.168.1.10"); err != nil {
		t.Fatalf("SetPageTargetIP p1 failed: %v", err)
	}
	if _, err := mgr.SetPageTargetIP(p2.ID, "192.168.1.20"); err != nil {
		t.Fatalf("SetPageTargetIP p2 failed: %v", err)
	}

	f1, _, _ := mgr.AddFader(p1)
	v123 := 123
	_, _ = mgr.UpdateFader(p1, f1.ID, FaderPatch{Value: &v123})

	f2, _, _ := mgr.AddFader(p2.ID)
	v200 := 200
	_, _ = mgr.UpdateFader(p2.ID, f2.ID, FaderPatch{Value: &v200})

	// DMX snapshot per target IP must isolate page 1 and page 2 values
	dmx1 := mgr.SnapshotDMX("192.168.1.10", 0)
	dmx2 := mgr.SnapshotDMX("192.168.1.20", 0)
	if dmx1.Values[0] != 123 || dmx1.Values[1] != 0 {
		t.Fatalf("unexpected DMX for page 1 target: ch1=%d ch2=%d", dmx1.Values[0], dmx1.Values[1])
	}
	if dmx2.Values[0] != 0 || dmx2.Values[1] != 200 {
		t.Fatalf("unexpected DMX for page 2 target: ch1=%d ch2=%d", dmx2.Values[0], dmx2.Values[1])
	}

	// Export & re-import preserves per-page IPs
	exported, err := mgr.ExportJSON()
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}
	reloaded, err := mgr.ImportJSON(exported)
	if err != nil {
		t.Fatalf("ImportJSON failed: %v", err)
	}
	if !reloaded.Settings.PerPageIP || reloaded.Pages[0].TargetIP != "192.168.1.10" || reloaded.Pages[1].TargetIP != "192.168.1.20" {
		t.Fatalf("per-page IPs not preserved on roundtrip: %+v", reloaded)
	}

	// Changing a fader's universe while value is 0 must immediately appear in ActiveUniverses
	f3, _, _ := mgr.AddFader(reloaded.Pages[0].ID)
	u2 := 2
	if _, err := mgr.UpdateFader(reloaded.Pages[0].ID, f3.ID, FaderPatch{Universe: &u2}); err != nil {
		t.Fatalf("UpdateFader universe=2 failed: %v", err)
	}
	dmxAfter := mgr.SnapshotDMX("", 0)
	hasU2 := false
	for _, u := range dmxAfter.ActiveUniverses {
		if u == 2 {
			hasU2 = true
		}
	}
	if !hasU2 {
		t.Fatalf("expected ActiveUniverses to include 2 immediately after fader universe change, got %v", dmxAfter.ActiveUniverses)
	}
}
