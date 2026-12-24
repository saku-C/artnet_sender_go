package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/saku-C/artnet_sender_go/internal/artnet"
)

const (
	DefaultFaderName = "Fader"
	DefaultPageName  = "Page 1"

	SendModeUnicast   = "unicast"
	SendModeBroadcast = "broadcast"
)

// FaderSpec is the normalized representation of a fader from/for JSON files.
type FaderSpec struct {
	Name     string `json:"name"`
	Universe int    `json:"universe"`
	Channel  int    `json:"channel"`
	Value    int    `json:"value"`
}

// PageSpec is the normalized representation of a page from/for JSON files.
type PageSpec struct {
	Name   string      `json:"name"`
	Faders []FaderSpec `json:"faders"`
}

// FileState represents the JSON import/export schema compatible with ssuzzukki/artnet_sender.
type FileState struct {
	TargetIP string     `json:"target_ip"`
	Pages    []PageSpec `json:"pages"`
}

// NextFaderAddress returns the next DMX (universe, channel) after the given address.
// Channel 512 rolls over to the next universe's channel 1; (32767, 512) clamps to itself.
func NextFaderAddress(universe, channel int) (int, int) {
	if channel < artnet.MaxChannel {
		return universe, channel + 1
	}
	if universe < artnet.MaxUniverse {
		return universe + 1, artnet.MinChannel
	}
	return artnet.MaxUniverse, artnet.MaxChannel
}

// ParseStateJSON strictly validates and normalizes imported JSON bytes into a FileState.
// It matches ssuzzukki/artnet_sender's exact validation rules, including:
//   - Unknown keys are rejected at root, page, and fader levels.
//   - Numeric fields (universe, channel, value) must be strict JSON integers (no floats/booleans/strings).
//   - Supports both multi-page ("pages") and legacy single-page ("faders") formats (mutually exclusive).
func ParseStateJSON(raw []byte) (*FileState, error) {
	// Strip optional UTF-8 BOM.
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var rootAny any
	if err := dec.Decode(&rootAny); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("invalid JSON: unexpected trailing content")
	}

	root, ok := rootAny.(map[string]any)
	if !ok {
		return nil, errors.New("JSON root must be an object.")
	}

	if err := checkAllowedKeys(root, "root", "target_ip", "pages", "faders"); err != nil {
		return nil, err
	}

	targetIP := artnet.DefaultTargetIP
	if rawIP, exists := root["target_ip"]; exists {
		ipStr, ok := rawIP.(string)
		if !ok {
			return nil, errors.New("target_ip must be a string.")
		}
		validated, err := artnet.ValidateIPv4(ipStr)
		if err != nil {
			return nil, err
		}
		targetIP = validated
	}

	_, hasPages := root["pages"]
	_, hasFaders := root["faders"]
	if hasPages && hasFaders {
		return nil, errors.New("Specify either 'pages' or 'faders', not both.")
	}
	if !hasPages && !hasFaders {
		return nil, errors.New("'pages' (or 'faders') is required.")
	}

	if hasFaders {
		faders, err := parseFaderList(root["faders"], "faders")
		if err != nil {
			return nil, err
		}
		return &FileState{
			TargetIP: targetIP,
			Pages: []PageSpec{
				{Name: DefaultPageName, Faders: faders},
			},
		}, nil
	}

	rawPages, ok := root["pages"].([]any)
	if !ok {
		return nil, errors.New("'pages' must be a list.")
	}
	if len(rawPages) == 0 {
		return nil, errors.New("'pages' must contain at least one page.")
	}

	pages := make([]PageSpec, 0, len(rawPages))
	for i, pageAny := range rawPages {
		pageObj, ok := pageAny.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("pages[%d] must be an object.", i)
		}
		if err := checkAllowedKeys(pageObj, fmt.Sprintf("pages[%d]", i), "name", "faders"); err != nil {
			return nil, err
		}

		defaultName := fmt.Sprintf("Page %d", i+1)
		pageName := defaultName
		if rawName, exists := pageObj["name"]; exists {
			nameStr, ok := rawName.(string)
			if !ok {
				return nil, fmt.Errorf("pages[%d].name must be a string.", i)
			}
			if trimmed := strings.TrimSpace(nameStr); trimmed != "" {
				pageName = trimmed
			}
		}

		rawFaders, exists := pageObj["faders"]
		if !exists {
			return nil, fmt.Errorf("pages[%d]: 'faders' is required.", i)
		}
		faders, err := parseFaderList(rawFaders, fmt.Sprintf("pages[%d].faders", i))
		if err != nil {
			return nil, err
		}

		pages = append(pages, PageSpec{
			Name:   pageName,
			Faders: faders,
		})
	}

	return &FileState{
		TargetIP: targetIP,
		Pages:    pages,
	}, nil
}

func parseFaderList(raw any, prefix string) ([]FaderSpec, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("'%s' must be a list.", prefix)
	}

	faders := make([]FaderSpec, 0, len(list))
	for i, itemAny := range list {
		item, ok := itemAny.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s[%d] must be an object.", prefix, i)
		}
		if err := checkAllowedKeys(item, fmt.Sprintf("%s[%d]", prefix, i), "name", "universe", "channel", "value"); err != nil {
			return nil, err
		}

		rawChannel, exists := item["channel"]
		if !exists {
			return nil, fmt.Errorf("%s[%d]: 'channel' is required.", prefix, i)
		}

		name := DefaultFaderName
		if rawName, exists := item["name"]; exists {
			nameStr, ok := rawName.(string)
			if !ok {
				return nil, fmt.Errorf("%s[%d].name must be a string.", prefix, i)
			}
			if trimmed := strings.TrimSpace(nameStr); trimmed != "" {
				name = trimmed
			}
		}

		universe := 0
		if rawUni, exists := item["universe"]; exists {
			v, err := validateIntRange(rawUni, fmt.Sprintf("%s[%d].universe", prefix, i), 0, artnet.MaxUniverse)
			if err != nil {
				return nil, err
			}
			universe = v
		}

		channel, err := validateIntRange(rawChannel, fmt.Sprintf("%s[%d].channel", prefix, i), artnet.MinChannel, artnet.MaxChannel)
		if err != nil {
			return nil, err
		}

		value := 0
		if rawVal, exists := item["value"]; exists {
			v, err := validateIntRange(rawVal, fmt.Sprintf("%s[%d].value", prefix, i), 0, artnet.MaxDMXValue)
			if err != nil {
				return nil, err
			}
			value = v
		}

		faders = append(faders, FaderSpec{
			Name:     name,
			Universe: universe,
			Channel:  channel,
			Value:    value,
		})
	}
	return faders, nil
}

func checkAllowedKeys(obj map[string]any, scope string, allowed ...string) error {
	allowSet := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		allowSet[k] = struct{}{}
	}
	var unknown []string
	for k := range obj {
		if _, ok := allowSet[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		if scope == "root" {
			return fmt.Errorf("Unknown key(s) in root: %s", strings.Join(unknown, ", "))
		}
		return fmt.Errorf("%s has unknown key(s): %s", scope, strings.Join(unknown, ", "))
	}
	return nil
}

func validateIntRange(raw any, name string, minVal, maxVal int) (int, error) {
	num, ok := raw.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s must be an integer.", name)
	}
	s := num.String()
	if strings.ContainsAny(s, ".eE") {
		return 0, fmt.Errorf("%s must be an integer.", name)
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer.", name)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("%s must be between %d and %d.", name, minVal, maxVal)
	}
	return v, nil
}

// MarshalStateJSON encodes a FileState into UTF-8 JSON with 2-space indentation and a trailing newline.
func MarshalStateJSON(fs *FileState) ([]byte, error) {
	validatedIP, err := artnet.ValidateIPv4(fs.TargetIP)
	if err != nil {
		return nil, err
	}
	pages := make([]PageSpec, len(fs.Pages))
	for i, p := range fs.Pages {
		faders := make([]FaderSpec, len(p.Faders))
		copy(faders, p.Faders)
		pages[i] = PageSpec{
			Name:   p.Name,
			Faders: faders,
		}
	}
	out := FileState{
		TargetIP: validatedIP,
		Pages:    pages,
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// LoadStateFile reads and validates a JSON state file from disk.
func LoadStateFile(path string) (*FileState, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseStateJSON(raw)
}

// SaveStateFile writes a FileState to disk as UTF-8 JSON.
func SaveStateFile(path string, fs *FileState) error {
	data, err := MarshalStateJSON(fs)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// =========================
// Live Application State Manager
// =========================

// Fader represents a live UI fader bound to a DMX universe and channel.
type Fader struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Universe      int    `json:"universe"`
	Channel       int    `json:"channel"`
	Value         int    `json:"value"`
	lastSentValue int
}

// Page represents a live tab of faders.
type Page struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Faders []Fader `json:"faders"`
}

// Snapshot is the full UI state served over HTTP and SSE.
type Snapshot struct {
	TargetIP  string `json:"target_ip"`
	SendMode  string `json:"send_mode"`
	Port      int    `json:"port"`
	LastError string `json:"last_error,omitempty"`
	Pages     []Page `json:"pages"`
}

// FaderPatch specifies fields to update on a fader.
type FaderPatch struct {
	Name     *string `json:"name,omitempty"`
	Universe *int    `json:"universe,omitempty"`
	Channel  *int    `json:"channel,omitempty"`
	Value    *int    `json:"value,omitempty"`
	ClientID string  `json:"client_id,omitempty"`
}

// Event is pushed over SSE to keep PC and mobile clients in sync.
type Event struct {
	Type     string    `json:"type"` // "state" or "fader_value"
	ClientID string    `json:"client_id,omitempty"`
	PageID   string    `json:"page_id,omitempty"`
	FaderID  string    `json:"fader_id,omitempty"`
	Value    int       `json:"value,omitempty"`
	Snapshot *Snapshot `json:"snapshot,omitempty"`
}

// Manager coordinates pages, faders, Art-Net output, and real-time client notifications.
type Manager struct {
	mu            sync.Mutex
	sender        *artnet.Sender
	pages         []*Page
	sendMode      string
	lastUnicastIP string
	nextPID       int
	nextFID       int

	subMu  sync.Mutex
	nextID int
	subs   map[int]chan Event
}

// NewManager creates a Manager with a single default "Page 1".
func NewManager(sender *artnet.Sender) *Manager {
	m := &Manager{
		sender:        sender,
		sendMode:      SendModeUnicast,
		lastUnicastIP: artnet.DefaultTargetIP,
		subs:          make(map[int]chan Event),
	}
	m.pages = []*Page{
		{
			ID:     m.allocPageID(),
			Name:   DefaultPageName,
			Faders: []Fader{},
		},
	}
	return m
}

func (m *Manager) allocPageID() string {
	m.nextPID++
	return fmt.Sprintf("p%d", m.nextPID)
}

func (m *Manager) allocFaderID() string {
	m.nextFID++
	return fmt.Sprintf("f%d", m.nextFID)
}

// Subscribe registers a listener channel for real-time state updates.
func (m *Manager) Subscribe() (int, <-chan Event) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	m.nextID++
	id := m.nextID
	ch := make(chan Event, 32)
	m.subs[id] = ch
	return id, ch
}

// Unsubscribe removes a listener and closes its channel.
func (m *Manager) Unsubscribe(id int) {
	m.subMu.Lock()
	ch, ok := m.subs[id]
	if ok {
		delete(m.subs, id)
		close(ch)
	}
	m.subMu.Unlock()
}

func (m *Manager) broadcast(ev Event) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	for _, ch := range m.subs {
		select {
		case ch <- ev:
		default:
			// Drop one stale message to keep slow mobile clients fresh without blocking.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

func (m *Manager) snapshotLocked() Snapshot {
	targetIP, lastErr := m.sender.Status()
	pages := make([]Page, len(m.pages))
	for i, p := range m.pages {
		faders := make([]Fader, len(p.Faders))
		copy(faders, p.Faders)
		pages[i] = Page{
			ID:     p.ID,
			Name:   p.Name,
			Faders: faders,
		}
	}
	return Snapshot{
		TargetIP:  targetIP,
		SendMode:  m.sendMode,
		Port:      artnet.Port,
		LastError: lastErr,
		Pages:     pages,
	}
}

// Snapshot returns a thread-safe copy of the full application state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

// SetTargetIP validates and updates the Art-Net destination IP.
func (m *Manager) SetTargetIP(ip string) (Snapshot, error) {
	applied, err := m.sender.SetIP(ip)
	if err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	if artnet.IsBroadcastAddress(applied) {
		m.sendMode = SendModeBroadcast
	} else {
		m.sendMode = SendModeUnicast
		m.lastUnicastIP = applied
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return snap, nil
}

// SetSendMode switches between "unicast" and "broadcast" delivery.
// Switching to broadcast defaults the target IP to 255.255.255.255 (while keeping the IP field editable for subnet broadcast).
// Switching back to unicast restores the previously used unicast IP.
func (m *Manager) SetSendMode(mode string) (Snapshot, error) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized != SendModeUnicast && normalized != SendModeBroadcast {
		return Snapshot{}, fmt.Errorf("Invalid send mode: %q (must be 'unicast' or 'broadcast')", mode)
	}

	m.mu.Lock()
	curIP, _ := m.sender.Status()
	if normalized == SendModeBroadcast {
		if !artnet.IsBroadcastAddress(curIP) {
			m.lastUnicastIP = curIP
			if _, err := m.sender.SetIP(artnet.DefaultBroadcastIP); err != nil {
				m.mu.Unlock()
				return Snapshot{}, err
			}
		}
		m.sendMode = SendModeBroadcast
	} else {
		m.sendMode = SendModeUnicast
		if artnet.IsBroadcastAddress(curIP) {
			restore := m.lastUnicastIP
			if restore == "" || artnet.IsBroadcastAddress(restore) {
				restore = artnet.DefaultTargetIP
			}
			if _, err := m.sender.SetIP(restore); err != nil {
				m.mu.Unlock()
				return Snapshot{}, err
			}
		}
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return snap, nil
}

// AddPage appends a new uniquely named page (Page 2, Page 3, ...).
func (m *Manager) AddPage() (Page, Snapshot) {
	m.mu.Lock()
	name := m.nextPageNameLocked()
	p := &Page{
		ID:     m.allocPageID(),
		Name:   name,
		Faders: []Fader{},
	}
	m.pages = append(m.pages, p)
	created := Page{ID: p.ID, Name: p.Name, Faders: []Fader{}}
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return created, snap
}

func (m *Manager) nextPageNameLocked() string {
	existing := make(map[string]struct{}, len(m.pages))
	for _, p := range m.pages {
		existing[p.Name] = struct{}{}
	}
	n := len(m.pages) + 1
	for {
		candidate := fmt.Sprintf("Page %d", n)
		if _, exists := existing[candidate]; !exists {
			return candidate
		}
		n++
	}
}

// RenamePage updates a page's name. If the trimmed name is empty, the existing name is kept.
func (m *Manager) RenamePage(pageID, name string) (Snapshot, error) {
	m.mu.Lock()
	page := m.findPageLocked(pageID)
	if page == nil {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("page not found: %s", pageID)
	}
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		page.Name = trimmed
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return snap, nil
}

// DeletePage removes a page unless it is the last remaining page.
// Active DMX channel values remain unchanged, matching ssuzzukki/artnet_sender.
func (m *Manager) DeletePage(pageID string) (Snapshot, error) {
	m.mu.Lock()
	if len(m.pages) <= 1 {
		m.mu.Unlock()
		return Snapshot{}, errors.New("Cannot delete the last remaining page.")
	}
	idx := -1
	for i, p := range m.pages {
		if p.ID == pageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("page not found: %s", pageID)
	}
	m.pages = append(m.pages[:idx], m.pages[idx+1:]...)
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return snap, nil
}

// AddFader adds a new fader to the specified page with auto-incremented Universe/Channel.
func (m *Manager) AddFader(pageID string) (Fader, Snapshot, error) {
	m.mu.Lock()
	page := m.findPageLocked(pageID)
	if page == nil {
		m.mu.Unlock()
		return Fader{}, Snapshot{}, fmt.Errorf("page not found: %s", pageID)
	}

	u, ch := m.nextFaderAddressLocked(page)
	f := Fader{
		ID:            m.allocFaderID(),
		Name:          DefaultFaderName,
		Universe:      u,
		Channel:       ch,
		Value:         0,
		lastSentValue: 0,
	}
	page.Faders = append(page.Faders, f)
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return f, snap, nil
}

func (m *Manager) nextFaderAddressLocked(targetPage *Page) (int, int) {
	var last *Fader
	if len(targetPage.Faders) > 0 {
		last = &targetPage.Faders[len(targetPage.Faders)-1]
	} else {
		for i := len(m.pages) - 1; i >= 0; i-- {
			if len(m.pages[i].Faders) > 0 {
				p := m.pages[i]
				last = &p.Faders[len(p.Faders)-1]
				break
			}
		}
	}
	if last == nil {
		return 0, artnet.MinChannel
	}
	return NextFaderAddress(last.Universe, last.Channel)
}

// UpdateFader updates a fader's name, address (universe/channel), and/or value.
// When Universe or Channel changes, the previous channel is zeroed if lastSentValue > 0,
// and the current value is transmitted to the new channel if > 0.
func (m *Manager) UpdateFader(pageID, faderID string, patch FaderPatch) (Fader, error) {
	m.mu.Lock()
	page := m.findPageLocked(pageID)
	if page == nil {
		m.mu.Unlock()
		return Fader{}, fmt.Errorf("page not found: %s", pageID)
	}
	idx := -1
	for i := range page.Faders {
		if page.Faders[i].ID == faderID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return Fader{}, fmt.Errorf("fader not found: %s", faderID)
	}

	f := &page.Faders[idx]
	structural := false

	// Validate address before mutating anything.
	newU := f.Universe
	newCh := f.Channel
	if patch.Universe != nil {
		if *patch.Universe < 0 || *patch.Universe > artnet.MaxUniverse {
			m.mu.Unlock()
			return Fader{}, fmt.Errorf("Universe must be between 0 and %d.", artnet.MaxUniverse)
		}
		newU = *patch.Universe
	}
	if patch.Channel != nil {
		if *patch.Channel < artnet.MinChannel || *patch.Channel > artnet.MaxChannel {
			m.mu.Unlock()
			return Fader{}, fmt.Errorf("Channel must be between %d and %d.", artnet.MinChannel, artnet.MaxChannel)
		}
		newCh = *patch.Channel
	}

	if patch.Name != nil {
		normalized := strings.TrimSpace(*patch.Name)
		if normalized == "" {
			normalized = DefaultFaderName
		}
		if f.Name != normalized {
			f.Name = normalized
			structural = true
		}
	}

	addressChanged := newU != f.Universe || newCh != f.Channel
	if addressChanged {
		if f.lastSentValue > 0 {
			m.sender.SetValue(f.Universe, f.Channel, 0)
		}
		f.Universe = newU
		f.Channel = newCh
		f.lastSentValue = 0
		structural = true
		if patch.Value == nil && f.Value > 0 {
			m.sender.SetValue(f.Universe, f.Channel, f.Value)
			f.lastSentValue = f.Value
		}
	}

	valueChanged := false
	if patch.Value != nil {
		clamped := *patch.Value
		if clamped < 0 {
			clamped = 0
		}
		if clamped > artnet.MaxDMXValue {
			clamped = artnet.MaxDMXValue
		}
		if clamped != f.Value || addressChanged {
			f.Value = clamped
			m.sender.SetValue(f.Universe, f.Channel, clamped)
			f.lastSentValue = clamped
			valueChanged = true
		}
	}

	updated := *f
	var snap Snapshot
	if structural {
		snap = m.snapshotLocked()
	}
	m.mu.Unlock()

	if structural {
		m.broadcast(Event{Type: "state", ClientID: patch.ClientID, Snapshot: &snap})
	} else if valueChanged {
		m.broadcast(Event{
			Type:     "fader_value",
			ClientID: patch.ClientID,
			PageID:   pageID,
			FaderID:  faderID,
			Value:    updated.Value,
		})
	}
	return updated, nil
}

// DeleteFader removes a fader from its page.
// Active DMX channel values remain unchanged, matching ssuzzukki/artnet_sender.
func (m *Manager) DeleteFader(pageID, faderID string) (Snapshot, error) {
	m.mu.Lock()
	page := m.findPageLocked(pageID)
	if page == nil {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("page not found: %s", pageID)
	}
	idx := -1
	for i := range page.Faders {
		if page.Faders[i].ID == faderID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("fader not found: %s", faderID)
	}
	page.Faders = append(page.Faders[:idx], page.Faders[idx+1:]...)
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return snap, nil
}

// ImportJSON validates raw JSON and atomically replaces the entire state and Art-Net output.
// If validation fails, the existing state is preserved untouched.
func (m *Manager) ImportJSON(raw []byte) (Snapshot, error) {
	parsed, err := ParseStateJSON(raw)
	if err != nil {
		return Snapshot{}, err
	}

	var entries []artnet.ChannelValue
	for _, p := range parsed.Pages {
		for _, f := range p.Faders {
			entries = append(entries, artnet.ChannelValue{
				Universe: f.Universe,
				Channel:  f.Channel,
				Value:    f.Value,
			})
		}
	}

	if _, err := m.sender.LoadState(parsed.TargetIP, entries); err != nil {
		return Snapshot{}, err
	}

	m.mu.Lock()
	newPages := make([]*Page, 0, len(parsed.Pages))
	for _, p := range parsed.Pages {
		faders := make([]Fader, 0, len(p.Faders))
		for _, f := range p.Faders {
			faders = append(faders, Fader{
				ID:            m.allocFaderID(),
				Name:          f.Name,
				Universe:      f.Universe,
				Channel:       f.Channel,
				Value:         f.Value,
				lastSentValue: f.Value,
			})
		}
		newPages = append(newPages, &Page{
			ID:     m.allocPageID(),
			Name:   p.Name,
			Faders: faders,
		})
	}
	m.pages = newPages
	if artnet.IsBroadcastAddress(parsed.TargetIP) {
		m.sendMode = SendModeBroadcast
	} else {
		m.sendMode = SendModeUnicast
		m.lastUnicastIP = parsed.TargetIP
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()

	m.broadcast(Event{Type: "state", Snapshot: &snap})
	return snap, nil
}

// ExportJSON serializes the current state to UTF-8 JSON compatible with ssuzzukki/artnet_sender.
func (m *Manager) ExportJSON() ([]byte, error) {
	m.mu.Lock()
	targetIP, _ := m.sender.Status()
	pages := make([]PageSpec, len(m.pages))
	for i, p := range m.pages {
		faders := make([]FaderSpec, len(p.Faders))
		for j, f := range p.Faders {
			faders[j] = FaderSpec{
				Name:     f.Name,
				Universe: f.Universe,
				Channel:  f.Channel,
				Value:    f.Value,
			}
		}
		pages[i] = PageSpec{
			Name:   p.Name,
			Faders: faders,
		}
	}
	m.mu.Unlock()

	return MarshalStateJSON(&FileState{
		TargetIP: targetIP,
		Pages:    pages,
	})
}

func (m *Manager) findPageLocked(pageID string) *Page {
	for _, p := range m.pages {
		if p.ID == pageID {
			return p
		}
	}
	return nil
}
