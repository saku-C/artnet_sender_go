package updater

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionParsingAndComparison(t *testing.T) {
	parts, err := ParseVersion("v0.2.1")
	if err != nil || len(parts) != 3 || parts[0] != 0 || parts[1] != 2 || parts[2] != 1 {
		t.Fatalf("unexpected parsed version: %v %v", parts, err)
	}

	newer, err := IsNewerVersion("v0.2.0", "0.1.0")
	if err != nil || !newer {
		t.Fatalf("expected v0.2.0 > 0.1.0, got %v %v", newer, err)
	}
	newer, err = IsNewerVersion("v0.1", "0.1.0")
	if err != nil || newer {
		t.Fatalf("expected v0.1 == 0.1.0, got %v %v", newer, err)
	}
	newer, err = IsNewerVersion("0.1.0", "0.2.0")
	if err != nil || newer {
		t.Fatalf("expected 0.1.0 < 0.2.0, got %v %v", newer, err)
	}
	if _, err := ParseVersion("invalid"); err == nil {
		t.Fatal("expected error for invalid version")
	}
}

func TestParseReleasePayload(t *testing.T) {
	raw := []byte(`{
		"tag_name": "v0.2.0",
		"html_url": "https://github.com/saku-C/artnet_sender_go/releases/tag/v0.2.0",
		"body": "Bug fixes",
		"assets": [
			{
				"name": "artnet_sender_go_windows_amd64.exe",
				"size": 12345,
				"browser_download_url": "https://github.com/saku-C/artnet_sender_go/releases/download/v0.2.0/artnet_sender_go_windows_amd64.exe"
			}
		]
	}`)

	info, err := ParseReleasePayload(raw, "windows", "amd64")
	if err != nil {
		t.Fatalf("ParseReleasePayload failed: %v", err)
	}
	if info.Version != "0.2.0" || info.AssetSize != 12345 {
		t.Fatalf("unexpected release info: %+v", info)
	}

	// Reject non-HTTPS asset URL
	badHTTP := []byte(`{
		"tag_name": "v0.2.0",
		"assets": [
			{
				"name": "artnet_sender_go_windows_amd64.exe",
				"browser_download_url": "http://example.com/app.exe"
			}
		]
	}`)
	if _, err := ParseReleasePayload(badHTTP, "windows", "amd64"); err == nil {
		t.Fatal("expected error for non-HTTPS download URL")
	}

	// Reject missing asset
	if _, err := ParseReleasePayload([]byte(`{"tag_name":"v0.2.0","assets":[]}`), "windows", "amd64"); err == nil {
		t.Fatal("expected error when no matching asset exists")
	}
}

func TestDownloadExecutableValidatesMZAndSize(t *testing.T) {
	goodBody := []byte("MZdummy_exe")
	badBody := []byte("<html>error</html>")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good" {
			_, _ = w.Write(goodBody)
			return
		}
		_, _ = w.Write(badBody)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "app.exe")
	var lastProgress int64
	err := DownloadExecutable(context.Background(), srv.Client(), srv.URL+"/good", dest, int64(len(goodBody)), true, func(dl, _ int64) {
		lastProgress = dl
	})
	if err != nil {
		t.Fatalf("DownloadExecutable good failed: %v", err)
	}
	if lastProgress != int64(len(goodBody)) {
		t.Fatalf("expected progress=%d, got %d", len(goodBody), lastProgress)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, goodBody) {
		t.Fatalf("downloaded content mismatch: %q %v", got, err)
	}

	badDest := filepath.Join(dir, "bad.exe")
	if err := DownloadExecutable(context.Background(), srv.Client(), srv.URL+"/bad", badDest, 0, true, nil); err == nil {
		t.Fatal("expected error for non-MZ payload")
	}
	if _, err := os.Stat(badDest); !os.IsNotExist(err) {
		t.Fatal("bad download must not leave target file behind")
	}
	if _, err := os.Stat(badDest + ".part"); !os.IsNotExist(err) {
		t.Fatal("bad download must clean up .part file")
	}
}

func TestCreateWindowsUpdaterScriptUTF8BOM(t *testing.T) {
	dir := t.TempDir()
	scriptPath, err := CreateWindowsUpdaterScript(dir, 4242)
	if err != nil {
		t.Fatalf("CreateWindowsUpdaterScript failed: %v", err)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM at start of updater script")
	}
	text := string(raw[3:])
	if !strings.Contains(text, "Move-Item -LiteralPath $Source -Destination $Target") ||
		!strings.Contains(text, "Start-Process -FilePath $Target") {
		t.Fatalf("unexpected script content: %s", text)
	}
}
