package sniff

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func (s *Store) loadTemplate(providerName string) (ProviderTemplate, error) {
	path := filepath.Join(filepath.Dir(s.cfg.OutputDir), "providers", providerName+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ProviderTemplate{}, err
	}
	var template ProviderTemplate
	if err := json.Unmarshal(data, &template); err != nil {
		return ProviderTemplate{}, fmt.Errorf("parse provider template: %w", err)
	}
	if template.Name == "" {
		template.Name = providerName
	}
	return template, nil
}

func (s *Store) recordsForTemplate(template ProviderTemplate) map[string]HTTPRecord {
	records := map[string]HTTPRecord{}
	for _, record := range s.List() {
		key := endpointKey(record.Request.Method, record.Request.URL)
		records[key] = record
	}
	return records
}

func generateProviderJS(template ProviderTemplate) string {
	channels := endpointByType(template, "playlist", "channels")
	epg := endpointByType(template, "epg", "channelSchedule")
	live := endpointByType(template, "live", "stream")
	return fmt.Sprintf(`export default {
  metadata: {
    provider: %q,
    name: %q
  },

  models: {
    operator: {},
    user: {},
    stb: {},
    runtime: {}
  },

  async init(ctx) {
  },

  async exit(ctx) {
  },

  async channels(ctx, input) {
%s
  },

  async channelSchedule(ctx, input) {
%s
  },

  async allSchedules(ctx, input) {
    const channels = await this.channels(ctx, input || {})
    const limit = input && input.limit > 0 ? input.limit : channels.length
    const schedules = []
    for (const channel of channels.slice(0, limit)) {
      schedules.push(await this.channelSchedule(ctx, { channel, channelId: channel.id, days: input && input.days }))
    }
    return schedules
  },

  async live(ctx, input) {
%s
  },

  async replay(ctx, input) {
    return { url: "", headers: {}, transcode: false, raw: {} }
  },

  customApis: {}
}
`, template.Name, template.Name, standardBody(channels, "channels"), standardBody(epg, "epg"), standardBody(live, "live"))
}

func standardBody(endpoint Endpoint, api string) string {
	if endpoint.Method == "" || endpoint.URL == "" {
		switch api {
		case "channels":
			return "    return []"
		case "epg":
			return "    return { channel: input.channel || { id: input.channelId || \"\", name: input.channelId || \"\" }, programs: [] }"
		case "live":
			return "    return { url: input.channel && input.channel.url ? input.channel.url : \"\", headers: {}, transcode: false, raw: {} }"
		}
	}
	call := snippetCall(endpoint, "input")
	switch api {
	case "channels":
		return call + "\n    const body = response.body || response\n    const list = body.channelList || body.channels || body.datas || []\n    return list.map(item => ({\n      id: String(item.channelId || item.id || item.channelCode || \"\"),\n      name: String(item.channelName || item.name || item.title || \"\"),\n      logo: item.logoImg || item.logo || \"\",\n      group: item.categoryName || item.group || item.className || \"\",\n      url: item.playUrl || item.playURL || item.url || item.playUrlBak || \"\",\n      raw: item\n    })).filter(channel => channel.name)"
	case "epg":
		return call + "\n    const body = response.body || response\n    const datas = body.datas || body.data || []\n    const source = Array.isArray(datas) && datas.length ? datas[0] : body\n    const list = source.scheduleList || source.programs || source.playbills || []\n    return {\n      channel: input.channel || { id: input.channelId || \"\", name: input.channelId || \"\" },\n      programs: list.map(item => ({\n        title: String(item.name || item.title || item.programName || \"\"),\n        start: item.start || item.begin || item.beginTime || item.fullTime || \"\",\n        stop: item.stop || item.end || item.endTime || \"\",\n        description: item.explain || item.description || \"\",\n        raw: item\n      })).filter(program => program.title)\n    }"
	case "live":
		return call + "\n    const body = response.body || response\n    return {\n      url: body.playAddress || body.playUrl || body.url || body.liveUrl || \"\",\n      headers: {},\n      transcode: false,\n      raw: body\n    }"
	}
	return "    return null"
}

func snippetCall(endpoint Endpoint, inputName string) string {
	method := strings.ToLower(endpoint.Method)
	if method != "post" {
		method = "get"
	}
	return fmt.Sprintf("    const response = await ctx.http.%s(%q, {\n      query: %s,\n      headers: %s%s\n    })", method, endpointPath(endpoint.URL), jsObject(endpointQuery(endpoint.URL), inputName), jsObject(endpoint.Headers, inputName), jsBody(endpoint.BodyTemplate))
}

func jsBody(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	data, _ := json.Marshal(body)
	return ",\n      body: " + string(data)
}

func jsObject(values map[string]string, inputName string) string {
	if len(values) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := values[key]
		parts = append(parts, fmt.Sprintf("%q: %s", key, jsValueFor(key, value, inputName)))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func jsValueFor(name, value, inputName string) string {
	lower := strings.ToLower(name)
	if lower == "channelid" || lower == "channel_id" || lower == "channel" {
		return inputName + ".channelId || (" + inputName + ".channel && " + inputName + ".channel.id) || " + quoted(value)
	}
	if strings.Contains(lower, "user") {
		return "ctx.models.user" + jsPropAccess(name) + " || " + quoted(value)
	}
	if strings.Contains(lower, "stb") || strings.Contains(lower, "mac") || strings.Contains(lower, "device") {
		return "ctx.models.stb" + jsPropAccess(name) + " || " + quoted(value)
	}
	if strings.Contains(lower, "time") || lower == "ttid" || strings.Contains(lower, "nonce") {
		return "ctx.runtime.ttid ? String(ctx.runtime.ttid()) : " + quoted(value)
	}
	return quoted(value)
}

func quoted(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func jsPropAccess(name string) string {
	if name == "" {
		return ".value"
	}
	for i, r := range name {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		isDigit := r >= '0' && r <= '9'
		if (i == 0 && !isLetter) || (i > 0 && !isLetter && !isDigit) {
			return "[" + quoted(name) + "]"
		}
	}
	return "." + name
}

func generateModelsJSON(template ProviderTemplate) string {
	models := map[string]map[string]string{"operator": {}, "user": {}, "stb": {}, "runtime": {}}
	for _, endpoint := range template.Endpoints {
		for key, value := range endpointQuery(endpoint.URL) {
			group := modelGroup(key)
			models[group][key] = value
		}
		for key, value := range endpoint.Headers {
			group := modelGroup(key)
			if group != "runtime" {
				models[group][key] = value
			}
		}
	}
	data, _ := json.MarshalIndent(models, "", "  ")
	return string(data) + "\n"
}

func generateMetadataJSON(template ProviderTemplate) string {
	meta := map[string]string{"baseUrl": providerBaseURL(template)}
	data, _ := json.MarshalIndent(meta, "", "  ")
	return string(data) + "\n"
}

func providerBaseURL(template ProviderTemplate) string {
	for _, endpoint := range template.Endpoints {
		u, err := url.Parse(endpoint.URL)
		if err == nil && u.Scheme != "" && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

func endpointByType(template ProviderTemplate, names ...string) Endpoint {
	for _, name := range names {
		if endpoint, ok := template.Endpoints[name]; ok {
			return endpoint
		}
	}
	for key, endpoint := range template.Endpoints {
		lower := strings.ToLower(key)
		for _, name := range names {
			if strings.Contains(lower, strings.ToLower(name)) {
				return endpoint
			}
		}
	}
	return Endpoint{}
}

func endpointPath(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Path == "" {
		return rawURL
	}
	return u.Path
}

func endpointQuery(rawURL string) map[string]string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for key, values := range u.Query() {
		if len(values) > 0 {
			out[key] = values[0]
		}
	}
	return out
}

func endpointKey(method, rawURL string) string {
	return strings.ToUpper(method) + " " + endpointPath(rawURL)
}

func modelGroup(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "user") || strings.Contains(lower, "token") || lower == "cookie" || lower == "authorization":
		return "user"
	case strings.Contains(lower, "stb") || strings.Contains(lower, "mac") || strings.Contains(lower, "device"):
		return "stb"
	case strings.Contains(lower, "time") || lower == "ttid" || strings.Contains(lower, "nonce"):
		return "runtime"
	default:
		return "operator"
	}
}
