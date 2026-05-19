package config

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ChannelMapping represents an optional friendly name mapping for a multicast stream.
type ChannelMapping struct {
	ID       string
	Name     string
	URL      string // "udp://239.1.1.1:5000" or "rtp://239.1.1.1:5000"
	Logo     string
	Category string
}

// Config holds the service configuration.
type Config struct {
	Enabled              bool
	HTTPListen           string
	MulticastInterface   string
	PlaylistJSON         string
	EPGDir               string
	SocketBufferSize     int
	MaxClients           int
	MaxClientsPerStream  int
	FFmpegWorkerURL      string
	FFmpegInputBaseURL   string
	FFmpegFallbackDirect bool
	RawFlushSize         int
	RawFlushIntervalMS   int
	RefreshEnabled       bool
	RefreshIntervalHours int
	ChannelsScript       string
	EPGScript            string
	RefreshOnStart       bool
	SniffEnabled         bool
	SniffInterface       string
	SniffOutputDir       string
	SniffSampleDir       string
	SniffMaxBodyBytes    int
	SniffRetentionHours  int
	Channels             []ChannelMapping
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		Enabled:              true,
		HTTPListen:           "0.0.0.0:8088",
		EPGDir:               "/etc/multicast-relay",
		SocketBufferSize:     4 * 1024 * 1024, // 4MB
		MaxClients:           32,
		MaxClientsPerStream:  8,
		FFmpegWorkerURL:      "",
		FFmpegInputBaseURL:   "",
		FFmpegFallbackDirect: true,
		RawFlushSize:         128 * 1024,
		RawFlushIntervalMS:   100,
		RefreshEnabled:       true,
		RefreshIntervalHours: 24,
		ChannelsScript:       "/usr/share/multicast-relay/getChannelsList.sh",
		EPGScript:            "/usr/share/multicast-relay/getPlaybillsByChannelId.sh",
		SniffOutputDir:       "/etc/multicast-relay/sniff",
		SniffSampleDir:       "/tmp/multicast-relay/sniff/samples",
		SniffMaxBodyBytes:    1024 * 1024,
		SniffRetentionHours:  24,
	}
}

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	if c.HTTPListen == "" {
		return fmt.Errorf("http_listen cannot be empty")
	}
	if _, _, err := net.SplitHostPort(c.HTTPListen); err != nil {
		return fmt.Errorf("invalid http_listen %q: %w", c.HTTPListen, err)
	}
	if c.SocketBufferSize < 65536 {
		return fmt.Errorf("socket_buffer_size too small (%d), minimum 65536", c.SocketBufferSize)
	}
	if c.MulticastInterface != "" {
		if _, err := net.InterfaceByName(c.MulticastInterface); err != nil {
			return fmt.Errorf("invalid multicast_interface %q: %w", c.MulticastInterface, err)
		}
	}
	if c.MaxClients < 0 {
		return fmt.Errorf("max_clients cannot be negative")
	}
	if c.MaxClientsPerStream < 0 {
		return fmt.Errorf("max_clients_per_stream cannot be negative")
	}
	if c.FFmpegWorkerURL != "" {
		workerURL, err := url.Parse(c.FFmpegWorkerURL)
		if err != nil || workerURL.Scheme == "" || workerURL.Host == "" {
			return fmt.Errorf("invalid ffmpeg_worker_url %q", c.FFmpegWorkerURL)
		}
		if workerURL.Scheme != "http" && workerURL.Scheme != "https" {
			return fmt.Errorf("ffmpeg_worker_url must use http or https")
		}
	}
	if c.FFmpegInputBaseURL != "" {
		inputURL, err := url.Parse(c.FFmpegInputBaseURL)
		if err != nil || inputURL.Scheme == "" || inputURL.Host == "" {
			return fmt.Errorf("invalid ffmpeg_input_base_url %q", c.FFmpegInputBaseURL)
		}
		if inputURL.Scheme != "http" && inputURL.Scheme != "https" {
			return fmt.Errorf("ffmpeg_input_base_url must use http or https")
		}
	}
	if c.RawFlushSize <= 0 {
		return fmt.Errorf("raw_flush_size must be positive")
	}
	if c.RawFlushIntervalMS < 0 {
		return fmt.Errorf("raw_flush_interval_ms cannot be negative")
	}
	if c.RefreshIntervalHours <= 0 {
		return fmt.Errorf("refresh_interval_hours must be positive")
	}
	if c.RefreshEnabled {
		if c.PlaylistJSON == "" {
			return fmt.Errorf("playlist_json cannot be empty when refresh is enabled")
		}
		if c.EPGDir == "" {
			return fmt.Errorf("epg_dir cannot be empty when refresh is enabled")
		}
		if c.ChannelsScript == "" {
			return fmt.Errorf("channels_script cannot be empty when refresh is enabled")
		}
		if c.EPGScript == "" {
			return fmt.Errorf("epg_script cannot be empty when refresh is enabled")
		}
	}
	if c.SniffEnabled {
		if c.SniffInterface == "" {
			return fmt.Errorf("sniff_interface cannot be empty when sniff is enabled")
		}
		if _, err := net.InterfaceByName(c.SniffInterface); err != nil {
			return fmt.Errorf("invalid sniff_interface %q: %w", c.SniffInterface, err)
		}
	}
	if c.SniffOutputDir == "" {
		return fmt.Errorf("sniff_output_dir cannot be empty")
	}
	if c.SniffSampleDir == "" {
		return fmt.Errorf("sniff_sample_dir cannot be empty")
	}
	if c.SniffMaxBodyBytes <= 0 {
		return fmt.Errorf("sniff_max_body_bytes must be positive")
	}
	if c.SniffRetentionHours <= 0 {
		return fmt.Errorf("sniff_retention_hours must be positive")
	}

	for i, ch := range c.Channels {
		if ch.Name == "" {
			return fmt.Errorf("channel[%d]: name is required", i)
		}
		if ch.URL == "" {
			return fmt.Errorf("channel[%d] %q: url is required", i, ch.Name)
		}
		_, _, _, err := parseStreamURL(ch.URL)
		if err != nil {
			return fmt.Errorf("channel[%d] %q: %w", i, ch.Name, err)
		}
	}

	return nil
}

type playlistJSON struct {
	CategoryList []struct {
		CategoryID   string `json:"categoryId"`
		CategoryName string `json:"categoryName"`
		OriginalID   string `json:"originalId"`
	} `json:"categoryList"`
	ChannelList []struct {
		ChannelID    string `json:"channelId"`
		ChannelName  string `json:"channelName"`
		PlayURL      string `json:"playUrl"`
		PlayURLBak   string `json:"playUrlBak"`
		LogoImg      string `json:"logoImg"`
		Callsign     string `json:"callsign"`
		CategoryID   string `json:"categoryId"`
		CategoryName string `json:"categoryName"`
		ClassName    string `json:"className"`
		GroupName    string `json:"groupName"`
	} `json:"channelList"`
}

// LoadPlaylistJSON reads channel mappings from an external playlist.json file.
func LoadPlaylistJSON(path string) ([]ChannelMapping, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read playlist_json: %w", err)
	}
	var playlist playlistJSON
	if err := json.Unmarshal(data, &playlist); err != nil {
		return nil, fmt.Errorf("parse playlist_json: %w", err)
	}

	categoryNames := make(map[string]string)
	for _, category := range playlist.CategoryList {
		name := strings.TrimSpace(category.CategoryName)
		if name == "" {
			continue
		}
		for _, id := range []string{category.CategoryID, category.OriginalID} {
			id = strings.TrimSpace(id)
			if id != "" {
				categoryNames[id] = name
			}
		}
	}

	channels := make([]ChannelMapping, 0, len(playlist.ChannelList))
	seen := make(map[string]bool)
	for _, item := range playlist.ChannelList {
		name := strings.TrimSpace(item.ChannelName)
		url := cleanStreamURL(firstNonEmpty(item.PlayURL, item.PlayURLBak))
		if name == "" || url == "" {
			continue
		}
		if _, _, _, err := parseStreamURL(url); err != nil {
			continue
		}
		key := name + "\x00" + url
		if seen[key] {
			continue
		}
		seen[key] = true
		category := firstNonEmpty(item.CategoryName, item.ClassName, item.GroupName)
		if category == "" {
			category = mapCategoryIDs(item.CategoryID, categoryNames)
		}
		channels = append(channels, ChannelMapping{
			ID:       strings.TrimSpace(item.ChannelID),
			Name:     name,
			URL:      url,
			Logo:     firstNonEmpty(item.LogoImg, item.Callsign),
			Category: category,
		})
	}
	return channels, nil
}

func mapCategoryIDs(value string, names map[string]string) string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == '|' || r == ',' || r == ';'
	})
	result := make([]string, 0, len(parts))
	seen := make(map[string]bool)
	for _, part := range parts {
		name := names[strings.TrimSpace(part)]
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		result = append(result, name)
	}
	return strings.Join(result, " / ")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

func cleanStreamURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	proto := strings.ToLower(u.Scheme)
	if proto != "udp" && proto != "rtp" {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	if host == "" {
		return ""
	}
	if port == "" {
		port = "5000"
	}
	return fmt.Sprintf("%s://%s:%s", proto, host, port)
}

// ParseStreamURL extracts protocol, host, and port from a stream URL.
// Accepts formats: "udp://239.1.1.1:5000" or "rtp://239.1.1.1:5000"
func ParseStreamURL(rawURL string) (proto string, host string, port string, err error) {
	return parseStreamURL(rawURL)
}

func parseStreamURL(rawURL string) (proto, host, port string, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid url: %w", err)
	}

	proto = strings.ToLower(u.Scheme)
	if proto != "udp" && proto != "rtp" {
		return "", "", "", fmt.Errorf("unsupported protocol %q, expected udp or rtp", proto)
	}

	host = u.Hostname()
	if host == "" {
		return "", "", "", fmt.Errorf("missing multicast address")
	}

	port = u.Port()
	if port == "" {
		port = "5000"
	}

	if net.ParseIP(host) == nil {
		return "", "", "", fmt.Errorf("invalid multicast address %q", host)
	}

	return proto, host, port, nil
}

type epgJSON struct {
	Datas []struct {
		ScheduleList []epgProgram `json:"scheduleList"`
	} `json:"datas"`
}

type epgProgram struct {
	ChannelID string `json:"channelId"`
	Name      string `json:"name"`
	Explain   string `json:"explain"`
	BeginTime string `json:"beginTime"`
	EndTime   string `json:"endTime"`
	FullTime  string `json:"fullTime"`
	Duration  string `json:"duration"`
}

type xmltv struct {
	XMLName    xml.Name         `xml:"tv"`
	Generator  string           `xml:"generator-info-name,attr,omitempty"`
	Channels   []xmltvChannel   `xml:"channel"`
	Programmes []xmltvProgramme `xml:"programme"`
}

type xmltvChannel struct {
	ID          string      `xml:"id,attr"`
	DisplayName []xmltvText `xml:"display-name"`
	Icon        *xmltvIcon  `xml:"icon,omitempty"`
}

type xmltvProgramme struct {
	Start   string      `xml:"start,attr"`
	Stop    string      `xml:"stop,attr"`
	Channel string      `xml:"channel,attr"`
	Title   []xmltvText `xml:"title"`
	Desc    *xmltvText  `xml:"desc,omitempty"`
}

type xmltvText struct {
	Lang  string `xml:"lang,attr,omitempty"`
	Value string `xml:",chardata"`
}

type xmltvIcon struct {
	Src string `xml:"src,attr"`
}

// BuildXMLTV generates XMLTV data by combining playlist_json channels and *_epg.json files.
func BuildXMLTV(playlistPath, epgDir string) ([]byte, error) {
	channels, err := LoadPlaylistJSON(playlistPath)
	if err != nil {
		return nil, err
	}
	if epgDir == "" {
		epgDir = filepath.Dir(playlistPath)
	}

	out := xmltv{Generator: "multicast-relay"}
	channelByID := make(map[string]ChannelMapping)
	for _, ch := range channels {
		if ch.ID == "" {
			continue
		}
		channelByID[ch.ID] = ch
		xch := xmltvChannel{
			ID:          ch.ID,
			DisplayName: []xmltvText{{Value: ch.Name}},
		}
		if ch.Logo != "" {
			xch.Icon = &xmltvIcon{Src: ch.Logo}
		}
		out.Channels = append(out.Channels, xch)
	}

	files, err := filepath.Glob(filepath.Join(epgDir, "*_epg.json"))
	if err != nil {
		return nil, fmt.Errorf("list epg files: %w", err)
	}
	for _, path := range files {
		channelID := strings.TrimSuffix(filepath.Base(path), "_epg.json")
		if _, ok := channelByID[channelID]; !ok {
			continue
		}
		programmes, err := loadEPGProgrammes(path, channelID)
		if err != nil {
			continue
		}
		out.Programmes = append(out.Programmes, programmes...)
	}

	data, err := xml.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal xmltv: %w", err)
	}
	return append([]byte(xml.Header), data...), nil
}

type GuideProgram struct {
	Title string `json:"title"`
	Start string `json:"start"`
	Stop  string `json:"stop"`
}

func LoadGuidePrograms(path, channelID string, dayStart, dayEnd time.Time) ([]GuideProgram, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var epg epgJSON
	if err := json.Unmarshal(data, &epg); err != nil {
		return nil, err
	}
	programs := make([]GuideProgram, 0)
	for _, day := range epg.Datas {
		for _, item := range day.ScheduleList {
			if item.ChannelID != "" && item.ChannelID != channelID {
				continue
			}
			title := strings.TrimSpace(item.Name)
			if title == "" {
				continue
			}
			start, stop, _, ok := programmeTimeRange(item)
			if !ok || !stop.After(dayStart) || !start.Before(dayEnd) {
				continue
			}
			programs = append(programs, GuideProgram{
				Title: title,
				Start: start.Format("15:04"),
				Stop:  stop.Format("15:04"),
			})
		}
	}
	return programs, nil
}

func loadEPGProgrammes(path, channelID string) ([]xmltvProgramme, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var epg epgJSON
	if err := json.Unmarshal(data, &epg); err != nil {
		return nil, err
	}
	var programmes []xmltvProgramme
	for _, day := range epg.Datas {
		for _, item := range day.ScheduleList {
			if item.ChannelID != "" && item.ChannelID != channelID {
				continue
			}
			start, stop, ok := programmeTimes(item)
			if !ok || strings.TrimSpace(item.Name) == "" {
				continue
			}
			programme := xmltvProgramme{
				Start:   start,
				Stop:    stop,
				Channel: channelID,
				Title:   []xmltvText{{Lang: "zh", Value: strings.TrimSpace(item.Name)}},
			}
			if strings.TrimSpace(item.Explain) != "" {
				programme.Desc = &xmltvText{Lang: "zh", Value: strings.TrimSpace(item.Explain)}
			}
			programmes = append(programmes, programme)
		}
	}
	return programmes, nil
}

func programmeTimes(item epgProgram) (string, string, bool) {
	start, stop, _, ok := programmeTimeRange(item)
	if !ok {
		return "", "", false
	}
	return xmltvTime(start), xmltvTime(stop), true
}

func programmeTimeRange(item epgProgram) (time.Time, time.Time, int64, bool) {
	startUnix, err := strconv.ParseInt(item.FullTime, 10, 64)
	if err != nil || startUnix <= 0 {
		return time.Time{}, time.Time{}, 0, false
	}
	duration, err := strconv.ParseInt(item.Duration, 10, 64)
	if err != nil || duration <= 0 {
		return time.Time{}, time.Time{}, 0, false
	}
	start := time.Unix(startUnix, 0)
	if begin, ok := clockFromHHMMSS(item.BeginTime); ok {
		start = alignEPGClock(start, begin)
	}
	stop := start.Add(time.Duration(duration) * time.Second)
	if end, ok := clockFromHHMMSS(item.EndTime); ok {
		alignedStop := alignEPGClock(stop, end)
		if alignedStop.After(start) {
			stop = alignedStop
		} else if alignedStop.Add(24 * time.Hour).After(start) {
			stop = alignedStop.Add(24 * time.Hour)
		}
	}
	return start, stop, duration, true
}

func clockFromHHMMSS(value string) (time.Duration, bool) {
	if len(value) < 4 {
		return 0, false
	}
	hour, err := strconv.Atoi(value[0:2])
	if err != nil || hour < 0 || hour > 23 {
		return 0, false
	}
	minute, err := strconv.Atoi(value[2:4])
	if err != nil || minute < 0 || minute > 59 {
		return 0, false
	}
	second := 0
	if len(value) >= 6 {
		var err error
		second, err = strconv.Atoi(value[4:6])
		if err != nil || second < 0 || second > 59 {
			return 0, false
		}
	}
	return time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(second)*time.Second, true
}

func alignEPGClock(reference time.Time, clock time.Duration) time.Time {
	base := time.Date(reference.Year(), reference.Month(), reference.Day(), 0, 0, 0, 0, time.Local).Add(clock)
	best := base
	bestDelta := absDuration(reference.Sub(base))
	for _, candidate := range []time.Time{base.Add(-24 * time.Hour), base.Add(24 * time.Hour)} {
		if delta := absDuration(reference.Sub(candidate)); delta < bestDelta {
			best = candidate
			bestDelta = delta
		}
	}
	return best
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

func xmltvTime(t time.Time) string {
	_, offset := t.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s %s%02d%02d", t.Format("20060102150405"), sign, offset/3600, offset%3600/60)
}

// StreamKey returns a unique key for a stream from a URL, e.g. "udp:239.1.1.1:5000".
func StreamKey(proto, host, port string) string {
	return fmt.Sprintf("%s:%s:%s", proto, host, port)
}
