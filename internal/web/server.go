package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/saku-C/artnet_sender_go/internal/artnet"
	"github.com/saku-C/artnet_sender_go/internal/state"
	"github.com/saku-C/artnet_sender_go/internal/updater"
	"github.com/saku-C/artnet_sender_go/internal/version"
)

//go:embed static/*
var staticFS embed.FS

// IPSuggestion represents an autocomplete suggestion for the Target IP input.
type IPSuggestion struct {
	IP    string `json:"ip"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // "node", "broadcast", "localhost"
}

// Server serves the embedded Web UI, JSON API, and SSE live sync stream.
type Server struct {
	manager      *state.Manager
	mux          *http.ServeMux
	listenPort   int
	listenAddr   string
	onShutdown   func()
	updateMu     sync.Mutex
	updating     bool
	allowSelfUpd bool

	nodesMu         sync.Mutex
	discoveredNodes []artnet.PollNode

	autoExit      bool
	exitGrace     time.Duration
	shutdownCtx   context.Context
	clientMu      sync.Mutex
	activeClients int
	hadClient     bool
	exitTimer     *time.Timer
}

// Options configures a Server instance.
type Options struct {
	ListenAddr   string
	ListenPort   int
	OnShutdown   func()
	ShutdownCtx  context.Context
	AllowSelfUpd bool
	AutoExit     bool
	ExitGrace    time.Duration
}

// NewServer constructs an HTTP handler for the Art-Net sender UI and API.
func NewServer(manager *state.Manager, opts Options) (*Server, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}

	grace := opts.ExitGrace
	if grace <= 0 {
		grace = 5 * time.Second
	}

	shutdownCtx := opts.ShutdownCtx
	if shutdownCtx == nil {
		shutdownCtx = context.Background()
	}

	s := &Server{
		manager:      manager,
		mux:          http.NewServeMux(),
		listenAddr:   opts.ListenAddr,
		listenPort:   opts.ListenPort,
		onShutdown:   opts.OnShutdown,
		shutdownCtx:  shutdownCtx,
		allowSelfUpd: opts.AllowSelfUpd,
		autoExit:     opts.AutoExit,
		exitGrace:    grace,
	}

	s.mux.HandleFunc("GET /api/info", s.handleInfo)
	s.mux.HandleFunc("GET /api/state", s.handleGetState)
	s.mux.HandleFunc("GET /api/dmx", s.handleGetDMX)
	s.mux.HandleFunc("GET /api/serial-ports", s.handleSerialPorts)
	s.mux.HandleFunc("PUT /api/settings", s.handleUpdateSettings)
	s.mux.HandleFunc("GET /api/ip-suggestions", s.handleIPSuggestions)
	s.mux.HandleFunc("PUT /api/target-ip", s.handleSetTargetIP)
	s.mux.HandleFunc("POST /api/poll", s.handlePoll)
	s.mux.HandleFunc("POST /api/pages", s.handleAddPage)
	s.mux.HandleFunc("PUT /api/pages/{pageID}", s.handleRenamePage)
	s.mux.HandleFunc("PUT /api/pages/{pageID}/target-ip", s.handleSetPageTargetIP)
	s.mux.HandleFunc("DELETE /api/pages/{pageID}", s.handleDeletePage)
	s.mux.HandleFunc("POST /api/pages/{pageID}/faders", s.handleAddFader)
	s.mux.HandleFunc("PATCH /api/pages/{pageID}/faders/{faderID}", s.handleUpdateFader)
	s.mux.HandleFunc("DELETE /api/pages/{pageID}/faders/{faderID}", s.handleDeleteFader)
	s.mux.HandleFunc("POST /api/import", s.handleImport)
	s.mux.HandleFunc("GET /api/export", s.handleExport)
	s.mux.HandleFunc("GET /api/events", s.handleEvents)
	s.mux.HandleFunc("POST /api/update/check", s.handleUpdateCheck)
	s.mux.HandleFunc("POST /api/update/apply", s.handleUpdateApply)

	fileServer := http.FileServer(http.FS(sub))
	s.mux.Handle("/", fileServer)

	return s, nil
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	port := s.listenPort
	if port == 0 && r.Host != "" {
		if _, p, err := net.SplitHostPort(r.Host); err == nil {
			fmt.Sscanf(p, "%d", &port)
		}
	}
	lanURLs := DiscoverLANURLs(port)
	writeJSON(w, http.StatusOK, map[string]any{
		"version":               version.Version,
		"artnet_port":           artnet.Port,
		"listen_addr":           s.listenAddr,
		"listen_port":           port,
		"lan_urls":              lanURLs,
		"self_update_supported": s.allowSelfUpd && runtime.GOOS == "windows",
		"repo_url":              "https://github.com/" + updater.GitHubRepo,
	})
}

func (s *Server) handleGetState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.Snapshot())
}

func (s *Server) handleGetDMX(w http.ResponseWriter, r *http.Request) {
	universe := 0
	if rawU := strings.TrimSpace(r.URL.Query().Get("universe")); rawU != "" {
		u, err := strconv.Atoi(rawU)
		if err != nil || u < 0 || u > artnet.MaxUniverse {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Universe must be between 0 and %d.", artnet.MaxUniverse))
			return
		}
		universe = u
	}
	targetIP := strings.TrimSpace(r.URL.Query().Get("target_ip"))
	if targetIP != "" {
		validated, err := artnet.ValidateIPv4(targetIP)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		targetIP = validated
	}
	writeJSON(w, http.StatusOK, s.manager.SnapshotDMX(targetIP, universe))
}

func (s *Server) handleSerialPorts(w http.ResponseWriter, _ *http.Request) {
	ports := artnet.ListSerialPorts()
	if ports == nil {
		ports = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ports": ports})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var patch state.SettingsPatch
	if err := decodeJSONBody(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.manager.UpdateSettings(patch)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSetPageTargetIP(w http.ResponseWriter, r *http.Request) {
	pageID := r.PathValue("pageID")
	var body struct {
		TargetIP string `json:"target_ip"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.manager.SetPageTargetIP(pageID, body.TargetIP)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) buildIPSuggestions() []IPSuggestion {
	s.nodesMu.Lock()
	nodes := append([]artnet.PollNode(nil), s.discoveredNodes...)
	s.nodesMu.Unlock()

	var out []IPSuggestion
	seen := make(map[string]struct{})
	add := func(ip, label, kind string) {
		if _, ok := seen[ip]; ok {
			return
		}
		seen[ip] = struct{}{}
		out = append(out, IPSuggestion{IP: ip, Label: label, Kind: kind})
	}

	// 1. Discovered Art-Net nodes from ArtPoll
	for _, n := range nodes {
		name := n.ShortName
		if name == "" {
			name = n.LongName
		}
		if name == "" {
			name = "Art-Net Node"
		}
		label := "ArtPoll · " + name
		if len(n.OutputUniverses) > 0 {
			uStrs := make([]string, len(n.OutputUniverses))
			for i, u := range n.OutputUniverses {
				uStrs[i] = fmt.Sprintf("%d", u)
			}
			label += " (U:" + strings.Join(uStrs, ",") + ")"
		}
		add(n.IP, label, "node")
	}

	// 2. Subnet-directed broadcasts for each active network interface (supports multi-NIC)
	for _, bi := range artnet.BroadcastInterfaces() {
		label := "Broadcast"
		if bi.Interface != "" {
			label = fmt.Sprintf("Broadcast · %s", bi.Interface)
		}
		add(bi.IP, label, "broadcast")
	}

	// 3. Global limited broadcast
	add(artnet.DefaultBroadcastIP, "Broadcast · All", "broadcast")

	// 4. Localhost
	add(artnet.DefaultTargetIP, "Localhost", "localhost")

	return out
}

func (s *Server) handleIPSuggestions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"suggestions": s.buildIPSuggestions(),
	})
}

func (s *Server) handleSetTargetIP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TargetIP string `json:"target_ip"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.manager.SetTargetIP(body.TargetIP)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	snap := s.manager.Snapshot()
	targetIP := snap.TargetIP
	targetPort := snap.Port
	if r.Body != nil {
		var body struct {
			TargetIP string `json:"target_ip"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err == nil && strings.TrimSpace(body.TargetIP) != "" {
			if validIP, validPort, explicitPort, verr := artnet.ParseTargetAddr(body.TargetIP); verr == nil {
				targetIP = validIP
				if explicitPort {
					targetPort = validPort
				}
			}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	res, err := artnet.Poll(ctx, targetIP, targetPort, 1200*time.Millisecond)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Cache discovered Art-Net nodes so Target IP autocomplete immediately lists them.
	if len(res.Nodes) > 0 {
		s.nodesMu.Lock()
		merged := make(map[string]artnet.PollNode, len(s.discoveredNodes)+len(res.Nodes))
		for _, existing := range s.discoveredNodes {
			merged[existing.IP] = existing
		}
		for _, found := range res.Nodes {
			merged[found.IP] = found
		}
		next := make([]artnet.PollNode, 0, len(merged))
		for _, n := range merged {
			next = append(next, n)
		}
		sort.Slice(next, func(i, j int) bool { return next[i].IP < next[j].IP })
		s.discoveredNodes = next
		s.nodesMu.Unlock()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           res.OK,
		"is_broadcast": res.IsBroadcast,
		"target_ip":    res.TargetIP,
		"nodes":        res.Nodes,
		"suggestions":  s.buildIPSuggestions(),
	})
}

func (s *Server) handleAddPage(w http.ResponseWriter, _ *http.Request) {
	page, snap := s.manager.AddPage()
	writeJSON(w, http.StatusCreated, map[string]any{
		"page":     page,
		"snapshot": snap,
	})
}

func (s *Server) handleRenamePage(w http.ResponseWriter, r *http.Request) {
	pageID := r.PathValue("pageID")
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.manager.RenamePage(pageID, body.Name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleDeletePage(w http.ResponseWriter, r *http.Request) {
	pageID := r.PathValue("pageID")
	snap, err := s.manager.DeletePage(pageID)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleAddFader(w http.ResponseWriter, r *http.Request) {
	pageID := r.PathValue("pageID")
	fader, snap, err := s.manager.AddFader(pageID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"fader":    fader,
		"snapshot": snap,
	})
}

func (s *Server) handleUpdateFader(w http.ResponseWriter, r *http.Request) {
	pageID := r.PathValue("pageID")
	faderID := r.PathValue("faderID")
	var patch state.FaderPatch
	if err := decodeJSONBody(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fader, err := s.manager.UpdateFader(pageID, faderID, patch)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"fader": fader})
}

func (s *Server) handleDeleteFader(w http.ResponseWriter, r *http.Request) {
	pageID := r.PathValue("pageID")
	faderID := r.PathValue("faderID")
	snap, err := s.manager.DeleteFader(pageID, faderID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Failed to read request body: %v", err))
		return
	}
	snap, err := s.manager.ImportJSON(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleExport(w http.ResponseWriter, _ *http.Request) {
	data, err := s.manager.ExportJSON()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="artnet_sender_state.json"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) onClientConnect() {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	s.activeClients++
	s.hadClient = true
	if s.exitTimer != nil {
		s.exitTimer.Stop()
		s.exitTimer = nil
	}
}

func (s *Server) onClientDisconnect() {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if s.activeClients > 0 {
		s.activeClients--
	}
	if s.activeClients == 0 && s.autoExit && s.hadClient && s.onShutdown != nil {
		if s.exitTimer != nil {
			s.exitTimer.Stop()
		}
		shutdown := s.onShutdown
		s.exitTimer = time.AfterFunc(s.exitGrace, func() {
			s.clientMu.Lock()
			stillEmpty := s.activeClients == 0
			s.exitTimer = nil
			s.clientMu.Unlock()
			if stillEmpty {
				shutdown()
			}
		})
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming unsupported")
		return
	}

	s.onClientConnect()
	defer s.onClientDisconnect()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	subID, ch := s.manager.Subscribe()
	defer s.manager.Unsubscribe(subID)

	sendEvent := func(ev state.Event) bool {
		payload, err := json.Marshal(ev)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Send initial full snapshot immediately.
	initial := s.manager.Snapshot()
	lastErrSeen := initial.LastError
	if !sendEvent(state.Event{Type: "state", Snapshot: &initial}) {
		return
	}

	statusTicker := time.NewTicker(1 * time.Second)
	defer statusTicker.Stop()
	pingTicker := time.NewTicker(20 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCtx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Snapshot != nil {
				lastErrSeen = ev.Snapshot.LastError
			}
			if !sendEvent(ev) {
				return
			}
		case <-statusTicker.C:
			snap := s.manager.Snapshot()
			if snap.LastError != lastErrSeen {
				lastErrSeen = snap.LastError
				if !sendEvent(state.Event{Type: "state", Snapshot: &snap}) {
					return
				}
			}
		case <-pingTicker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	release, err := updater.FetchLatestRelease(ctx, version.Version)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	newer, err := updater.IsNewerVersion(release.Version, version.Version)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current_version":       version.Version,
		"update_available":      newer,
		"self_update_supported": s.allowSelfUpd && runtime.GOOS == "windows",
		"release":               release,
	})
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if !s.allowSelfUpd || runtime.GOOS != "windows" {
		writeError(w, http.StatusBadRequest, "Automatic self-update is only available in built Windows executables.")
		return
	}

	s.updateMu.Lock()
	if s.updating {
		s.updateMu.Unlock()
		writeError(w, http.StatusConflict, "An update is already in progress.")
		return
	}
	s.updating = true
	s.updateMu.Unlock()
	defer func() {
		s.updateMu.Lock()
		s.updating = false
		s.updateMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()

	release, err := updater.FetchLatestRelease(ctx, version.Version)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	newer, err := updater.IsNewerVersion(release.Version, version.Version)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !newer {
		writeJSON(w, http.StatusOK, map[string]any{"status": "up_to_date", "version": version.Version})
		return
	}

	exePath, err := os.Executable()
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to resolve executable path: %v", err))
		return
	}
	newExePath := exePath + ".update"
	if err := updater.DownloadExecutable(ctx, nil, release.DownloadURL, newExePath, release.AssetSize, true, nil); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	if _, err := updater.LaunchWindowsUpdater(exePath, newExePath, os.Getpid()); err != nil {
		_ = os.Remove(newExePath)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "restarting",
		"version": release.Version,
	})

	if s.onShutdown != nil {
		go func() {
			time.Sleep(400 * time.Millisecond)
			s.onShutdown()
		}()
	}
}

// DiscoverLANURLs finds non-loopback IPv4 interface addresses so smartphones on the same LAN can connect.
func DiscoverLANURLs(port int) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var urls []string
	seen := make(map[string]struct{})
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			s := ip4.String()
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			if port > 0 {
				urls = append(urls, fmt.Sprintf("http://%s:%d", s, port))
			} else {
				urls = append(urls, fmt.Sprintf("http://%s", s))
			}
		}
	}
	sort.Slice(urls, func(i, j int) bool {
		// Prefer common private LAN ranges (192.168.*, 10.*, 172.16-31.*).
		return lanPriority(urls[i]) < lanPriority(urls[j])
	})
	return urls
}

func lanPriority(u string) int {
	switch {
	case strings.HasPrefix(u, "http://192.168."):
		return 0
	case strings.HasPrefix(u, "http://10."):
		return 1
	case strings.HasPrefix(u, "http://172."):
		return 2
	default:
		return 3
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("Invalid JSON payload: %v", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
