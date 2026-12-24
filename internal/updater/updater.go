package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	GitHubRepo       = "saku-C/artnet_sender_go"
	LatestReleaseAPI = "https://api.github.com/repos/" + GitHubRepo + "/releases/latest"
)

var versionPattern = regexp.MustCompile(`^[vV]?(\d+(?:\.\d+)*)$`)

// ReleaseInfo describes a GitHub Release asset for the current platform.
type ReleaseInfo struct {
	Version     string `json:"version"`
	TagName     string `json:"tag_name"`
	DownloadURL string `json:"download_url"`
	AssetName   string `json:"asset_name"`
	AssetSize   int64  `json:"asset_size"`
	HTMLURL     string `json:"html_url"`
	Notes       string `json:"notes"`
}

// ParseVersion parses a numeric version string like "v0.2.1" or "0.1.0".
func ParseVersion(v string) ([]int, error) {
	m := versionPattern.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return nil, fmt.Errorf("Invalid version format: %q", v)
	}
	parts := strings.Split(m[1], ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("Invalid version format: %q", v)
		}
		out[i] = n
	}
	return out, nil
}

// IsNewerVersion returns true when latest is strictly greater than current.
func IsNewerVersion(latest, current string) (bool, error) {
	lParts, err := ParseVersion(latest)
	if err != nil {
		return false, err
	}
	cParts, err := ParseVersion(current)
	if err != nil {
		return false, err
	}
	maxLen := len(lParts)
	if len(cParts) > maxLen {
		maxLen = len(cParts)
	}
	for i := 0; i < maxLen; i++ {
		var lv, cv int
		if i < len(lParts) {
			lv = lParts[i]
		}
		if i < len(cParts) {
			cv = cParts[i]
		}
		if lv != cv {
			return lv > cv, nil
		}
	}
	return false, nil
}

// ExpectedAssetName returns the preferred release binary filename for the given OS/arch.
func ExpectedAssetName(goos, goarch string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("artnet_sender_go_%s_%s%s", goos, goarch, ext)
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Body    string        `json:"body"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// ParseReleasePayload parses a GitHub Releases API JSON response and selects the best matching asset.
func ParseReleasePayload(raw []byte, goos, goarch string) (*ReleaseInfo, error) {
	var payload githubRelease
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("Failed to parse GitHub release response: %w", err)
	}
	tagName := strings.TrimSpace(payload.TagName)
	if tagName == "" {
		return nil, errors.New("Latest release does not contain a tag_name.")
	}
	if _, err := ParseVersion(tagName); err != nil {
		return nil, err
	}
	normalizedVersion := strings.TrimLeft(tagName, "vV")

	preferred := ExpectedAssetName(goos, goarch)
	var selected *githubAsset
	for i := range payload.Assets {
		if payload.Assets[i].Name == preferred {
			selected = &payload.Assets[i]
			break
		}
	}
	if selected == nil && goos == "windows" {
		for i := range payload.Assets {
			if strings.HasSuffix(strings.ToLower(payload.Assets[i].Name), ".exe") {
				selected = &payload.Assets[i]
				break
			}
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("No %q asset found in release %s.", preferred, tagName)
	}

	dlURL := strings.TrimSpace(selected.BrowserDownloadURL)
	if !strings.HasPrefix(dlURL, "https://") {
		return nil, errors.New("Release asset download URL must use HTTPS.")
	}

	htmlURL := strings.TrimSpace(payload.HTMLURL)
	if htmlURL == "" {
		htmlURL = "https://github.com/" + GitHubRepo + "/releases"
	}

	return &ReleaseInfo{
		Version:     normalizedVersion,
		TagName:     tagName,
		DownloadURL: dlURL,
		AssetName:   selected.Name,
		AssetSize:   selected.Size,
		HTMLURL:     htmlURL,
		Notes:       strings.TrimSpace(payload.Body),
	}, nil
}

// FetchLatestRelease queries GitHub Releases for the latest release matching the current platform.
func FetchLatestRelease(ctx context.Context, currentVersion string) (*ReleaseInfo, error) {
	return fetchLatestReleaseFromURL(ctx, LatestReleaseAPI, currentVersion, runtime.GOOS, runtime.GOARCH, http.DefaultClient)
}

func fetchLatestReleaseFromURL(ctx context.Context, apiURL, currentVersion, goos, goarch string, client *http.Client) (*ReleaseInfo, error) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("Failed to build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", fmt.Sprintf("artnet-sender-go/%s", currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Failed to contact GitHub: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("No published release was found on GitHub yet.")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub API returned HTTP %d.", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("Failed to read GitHub response: %w", err)
	}
	return ParseReleasePayload(body, goos, goarch)
}

// DownloadExecutable downloads a release binary over HTTPS, verifies size and magic bytes, and moves it atomically.
func DownloadExecutable(
	ctx context.Context,
	client *http.Client,
	url, destPath string,
	expectedSize int64,
	verifyWindowsMZ bool,
	onProgress func(downloaded, total int64),
) error {
	if !strings.HasPrefix(url, "https://") {
		return errors.New("Download URL must use HTTPS.")
	}
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("Failed to create download request: %w", err)
	}
	req.Header.Set("User-Agent", "artnet-sender-go-updater")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Failed to download update: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Download failed with HTTP %d.", resp.StatusCode)
	}

	partPath := destPath + ".part"
	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("Failed to create temp file: %w", err)
	}

	cleanup := func() {
		_ = out.Close()
		_ = os.Remove(partPath)
	}

	total := expectedSize
	if total <= 0 && resp.ContentLength > 0 {
		total = resp.ContentLength
	}

	buf := make([]byte, 64*1024)
	var written int64
	var header [2]byte
	var headerLen int

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if headerLen < 2 {
				need := 2 - headerLen
				if n < need {
					need = n
				}
				copy(header[headerLen:], buf[:need])
				headerLen += need
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				cleanup()
				return fmt.Errorf("Failed to write update file: %w", wErr)
			}
			written += int64(n)
			if onProgress != nil {
				onProgress(written, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			cleanup()
			return fmt.Errorf("Failed to download update: %w", readErr)
		}
	}

	if err := out.Close(); err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("Failed to close update file: %w", err)
	}

	if written == 0 {
		_ = os.Remove(partPath)
		return errors.New("Downloaded update file is empty.")
	}
	if expectedSize > 0 && written != expectedSize {
		_ = os.Remove(partPath)
		return fmt.Errorf("Downloaded size mismatch (expected %d bytes, got %d bytes).", expectedSize, written)
	}
	if verifyWindowsMZ && (headerLen < 2 || header[0] != 'M' || header[1] != 'Z') {
		_ = os.Remove(partPath)
		return errors.New("Downloaded file is not a valid Windows executable.")
	}

	if err := os.Rename(partPath, destPath); err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("Failed to finalize update file: %w", err)
	}
	return nil
}

// CreateWindowsUpdaterScript writes a UTF-8 BOM PowerShell script that swaps the binary after process exit.
func CreateWindowsUpdaterScript(scriptDir string, pid int) (string, error) {
	if scriptDir == "" {
		scriptDir = os.TempDir()
	}
	if pid == 0 {
		pid = os.Getpid()
	}
	scriptPath := filepath.Join(scriptDir, fmt.Sprintf("artnet_sender_go_update_%d.ps1", pid))
	content := "param(\n" +
		"    [string]$Target,\n" +
		"    [string]$Source,\n" +
		"    [int]$ParentPid\n" +
		")\n" +
		"Wait-Process -Id $ParentPid -Timeout 15 -ErrorAction SilentlyContinue\n" +
		"for ($i = 0; $i -lt 30; $i++) {\n" +
		"    try {\n" +
		"        Move-Item -LiteralPath $Source -Destination $Target -Force -ErrorAction Stop\n" +
		"        Start-Process -FilePath $Target\n" +
		"        Remove-Item -LiteralPath $MyInvocation.MyCommand.Path -Force -ErrorAction SilentlyContinue\n" +
		"        exit 0\n" +
		"    } catch {\n" +
		"        Start-Sleep -Milliseconds 300\n" +
		"    }\n" +
		"}\n" +
		"exit 1\n"

	bom := []byte{0xEF, 0xBB, 0xBF}
	data := append(bom, []byte(content)...)
	if err := os.WriteFile(scriptPath, data, 0o600); err != nil {
		return "", fmt.Errorf("Failed to write updater script: %w", err)
	}
	return scriptPath, nil
}

// LaunchWindowsUpdater starts the PowerShell replacement script in a detached background process.
func LaunchWindowsUpdater(currentExe, newExe string, parentPID int) (string, error) {
	if runtime.GOOS != "windows" {
		return "", errors.New("Automatic self-update is only supported on Windows.")
	}
	if parentPID == 0 {
		parentPID = os.Getpid()
	}
	scriptPath, err := CreateWindowsUpdaterScript("", parentPID)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(
		"powershell.exe",
		"-NoProfile",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", scriptPath,
		"-Target", currentExe,
		"-Source", newExe,
		"-ParentPid", strconv.Itoa(parentPID),
	)
	hideConsoleWindow(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(scriptPath)
		return "", fmt.Errorf("Failed to launch updater process: %w", err)
	}
	return scriptPath, nil
}
