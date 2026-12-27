package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// LoadFromUCI reads configuration from a UCI-style config file.
// UCI format:
//
//	config multicast-relay 'main'
//	    option enabled '1'
//	    option http_listen '0.0.0.0:8088'
//	    option multicast_interface ''
//	    option playlist_json '/etc/multicast-relay/playlist.json'
//	    option provider_dir '/etc/multicast-relay/providers'
//	    option epg_dir '/etc/multicast-relay'
//	    option socket_buffer_size '4194304'
//	    option max_clients '32'
//	    option max_clients_per_stream '8'
//	    option ffmpeg_worker_url 'http://docker-host:8090'
//	    option ffmpeg_input_base_url 'http://router:8088'
//	    option ffmpeg_fallback_direct '1'
//	    option sniff_enabled '0'
//	    option sniff_interface 'br-iptv'
//	    option sniff_output_dir '/etc/multicast-relay/sniff'
//	    option sniff_sample_dir '/tmp/multicast-relay/sniff/samples'
//
//	config channel 'cctv1'
//	    option name 'CCTV-1 HD'
//	    option url 'udp://239.1.1.1:5000'
//	    option logo 'http://...'
func LoadFromUCI(path string) (*Config, error) {
	cfg := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config: %w", err)
	}

	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	var currentSection string
	var currentOptions map[string]string
	flushSection := func() {
		switch currentSection {
		case "channel":
			ch := channelFromOptions(currentOptions)
			if ch.Name != "" && ch.URL != "" {
				cfg.Channels = append(cfg.Channels, ch)
			}
		case "ffmpeg_profile":
			profile := ffmpegProfileFromOptions(currentOptions)
			if profile.Name != "" {
				cfg.FFmpegProfiles = append(cfg.FFmpegProfiles, profile)
			}
		}
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if strings.HasPrefix(line, "config ") {
			if currentOptions != nil {
				flushSection()
			}

			parts := strings.Fields(line)
			if len(parts) >= 3 {
				currentSection = parts[1]
				currentOptions = make(map[string]string)
			}
			continue
		}

		if strings.HasPrefix(line, "option ") || strings.HasPrefix(line, "list ") {
			rest := line
			if strings.HasPrefix(rest, "option ") {
				rest = rest[7:]
			} else {
				rest = rest[5:]
			}

			key, value := parseUCIPair(rest)
			if key != "" && currentOptions != nil {
				currentOptions[key] = value
			}
		}
	}

	if currentOptions != nil {
		flushSection()
	}

	// Apply main settings from last seen main section
	// We need to re-scan for main section options
	applyMainOptions(data, cfg)

	return cfg, cfg.Validate()
}

func applyMainOptions(data []byte, cfg *Config) {
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	inMain := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "config multicast-relay") {
			inMain = true
			continue
		}
		if strings.HasPrefix(line, "config ") {
			inMain = false
			continue
		}
		if !inMain {
			continue
		}
		if strings.HasPrefix(line, "option ") {
			rest := line[7:]
			key, value := parseUCIPair(rest)
			switch key {
			case "enabled":
				cfg.Enabled = value == "1"
			case "http_listen":
				cfg.HTTPListen = value
			case "multicast_interface":
				cfg.MulticastInterface = value
			case "playlist_json":
				cfg.PlaylistJSON = value
			case "epg_dir":
				cfg.EPGDir = value
			case "socket_buffer_size":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.SocketBufferSize = n
				}
			case "max_clients":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.MaxClients = n
				}
			case "max_clients_per_stream":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.MaxClientsPerStream = n
				}
			case "ffmpeg_worker_url":
				cfg.FFmpegWorkerURL = value
			case "ffmpeg_input_base_url":
				cfg.FFmpegInputBaseURL = value
			case "ffmpeg_fallback_direct":
				cfg.FFmpegFallbackDirect = value == "1"
			case "ffmpeg_path":
				cfg.FFmpegPath = value
			case "ffprobe_path":
				cfg.FFprobePath = value
			case "hwaccel_device":
				cfg.HWAccelDevice = value
			case "max_transcode_jobs":
				if n, err := strconv.Atoi(value); err == nil && n > 0 {
					cfg.MaxTranscodeJobs = n
				}
			case "raw_flush_size":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.RawFlushSize = n
				}
			case "raw_flush_interval_ms":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.RawFlushIntervalMS = n
				}
			case "refresh_enabled":
				cfg.RefreshEnabled = value == "1"
			case "refresh_interval_hours":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.RefreshIntervalHours = n
				}
			case "channels_script":
				cfg.ChannelsScript = value
			case "epg_script":
				cfg.EPGScript = value
			case "provider_dir":
				cfg.ProviderDir = value
			case "active_provider":
				if value != "" {
					cfg.ActiveProvider = value
				}
			case "refresh_on_start":
				cfg.RefreshOnStart = value == "1"
			case "igmp_proxy_enabled":
				cfg.IGMPProxyEnabled = value == "1"
			case "igmp_upstream_interface":
				cfg.IGMPUpstreamInterface = value
			case "igmp_downstream_interface":
				cfg.IGMPDownstreamInterface = value
			case "igmp_quickleave":
				cfg.IGMPQuickLeave = value == "1"
			case "sniff_enabled":
				cfg.SniffEnabled = value == "1"
			case "sniff_interface":
				cfg.SniffInterface = value
			case "sniff_auto_extract":
				cfg.SniffAutoExtract = value == "1"
			case "sniff_output_dir":
				cfg.SniffOutputDir = value
			case "sniff_sample_dir":
				cfg.SniffSampleDir = value
			case "sniff_max_body_bytes":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.SniffMaxBodyBytes = n
				}
			case "sniff_retention_hours":
				if n, err := strconv.Atoi(value); err == nil {
					cfg.SniffRetentionHours = n
				}
			case "strm_enabled":
				cfg.STRMEnabled = value == "1"
			case "strm_dir":
				cfg.STRMDir = value
			case "strm_base_url":
				cfg.STRMBaseURL = value
			case "strm_retention_days":
				if n, err := strconv.Atoi(value); err == nil && n > 0 {
					cfg.STRMRetentionDays = n
				}
			}
		}
	}
}

func channelFromOptions(opts map[string]string) ChannelMapping {
	return ChannelMapping{
		Name: opts["name"],
		URL:  opts["url"],
		Logo: opts["logo"],
	}
}

func ffmpegProfileFromOptions(opts map[string]string) FFmpegProfile {
	return FFmpegProfile{
		Enabled:         opts["enabled"] != "0",
		Name:            opts["name"],
		Label:           opts["label"],
		Description:     opts["description"],
		WorkerURL:       opts["worker_url"],
		FFmpegInputArgs: opts["ffmpeg_input_args"],
		FFmpegArgs:      firstNonEmptyString(opts["ffmpeg_args"], opts["transcode_args"], opts["mux_args"]),
		HLSSegmentType:  opts["hls_segment_type"],
		HLSSegmentExt:   opts["hls_segment_ext"],
		Hidden:          opts["hidden"] == "1",
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func parseUCIPair(s string) (key, value string) {
	idx := strings.Index(s, " ")
	if idx < 0 {
		return s, ""
	}
	key = s[:idx]
	value = strings.TrimSpace(s[idx+1:])
	// Strip surrounding quotes
	if len(value) >= 2 {
		if (value[0] == '\'' && value[len(value)-1] == '\'') ||
			(value[0] == '"' && value[len(value)-1] == '"') {
			value = value[1 : len(value)-1]
		}
	}
	value = strings.ReplaceAll(value, `'\''`, `'`)
	return key, value
}
