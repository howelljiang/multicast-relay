package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"multicast-relay/internal/provider"
)

func (s *Server) handleAPIProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	providers, err := s.providers.Providers(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, providers)
}

func (s *Server) handleAPIProvider(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/providers/"), "/")
	if name == "" || strings.Contains(name, "/") {
		http.Error(w, "invalid provider", http.StatusBadRequest)
		return
	}
	meta, err := s.providers.Metadata(r.Context(), name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, meta)
}

func (s *Server) handleAPIIPTV(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/iptv/"), "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		http.Error(w, "invalid provider API path", http.StatusBadRequest)
		return
	}
	name, api := parts[0], parts[1]
	switch api {
	case "channels":
		s.handleProviderChannels(w, r, name)
	case "epg":
		s.handleProviderEPG(w, r, name)
	case "live":
		s.handleProviderLive(w, r, name)
	case "replay":
		s.handleProviderReplay(w, r, name)
	case "custom":
		if len(parts) != 3 {
			http.Error(w, "missing custom API name", http.StatusBadRequest)
			return
		}
		s.handleProviderCustom(w, r, name, parts[2])
	default:
		http.Error(w, "provider API not found", http.StatusNotFound)
	}
}

func (s *Server) handleProviderChannels(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	channels, err := s.providers.Channels(r.Context(), name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, channels)
}

func (s *Server) handleProviderEPG(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	channelID := r.URL.Query().Get("channelId")
	if channelID == "" {
		channelID = r.URL.Query().Get("channel")
	}
	if channelID != "" {
		schedule, err := s.providers.ChannelSchedule(r.Context(), name, provider.ChannelScheduleInput{
			ChannelID: channelID,
			Date:      r.URL.Query().Get("date"),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, schedule)
		return
	}
	input := provider.AllSchedulesInput{}
	if limit := r.URL.Query().Get("limit"); limit != "" {
		input.Limit = atoiDefault(limit, 0)
	}
	if days := r.URL.Query().Get("days"); days != "" {
		input.Days = atoiDefault(days, 0)
	}
	schedules, err := s.providers.AllSchedules(r.Context(), name, input)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, schedules)
}

func (s *Server) handleProviderLive(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	stream, err := s.providers.Live(r.Context(), name, provider.LiveInput{ChannelID: firstQuery(r, "channelId", "channel")})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, stream)
}

func (s *Server) handleProviderReplay(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	stream, err := s.providers.Replay(r.Context(), name, provider.ReplayInput{
		ChannelID: firstQuery(r, "channelId", "channel"),
		StartTime: firstQuery(r, "start", "beginTime", "startTime"),
		EndTime:   firstQuery(r, "end", "endTime"),
		Time:      r.URL.Query().Get("time"),
		Latest:    r.URL.Query().Get("latest") == "1" || r.URL.Query().Get("latest") == "true",
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, stream)
}

func (s *Server) handleProviderCustom(w http.ResponseWriter, r *http.Request, name, api string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var input provider.CustomInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil && err.Error() != "EOF" {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	result, err := s.providers.Custom(r.Context(), name, api, input)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, result)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(value)
}

func firstQuery(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if value := r.URL.Query().Get(key); value != "" {
			return value
		}
	}
	return ""
}

func atoiDefault(value string, fallback int) int {
	result := fallback
	for _, r := range value {
		if r < '0' || r > '9' {
			return fallback
		}
		result = result*10 + int(r-'0')
	}
	return result
}
