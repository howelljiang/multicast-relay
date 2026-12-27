package sniff

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

func generateSnippets(template ProviderTemplate, records map[string]HTTPRecord) ([]Snippet, map[string]string) {
	keys := make([]string, 0, len(template.Endpoints))
	for key := range template.Endpoints {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	snippets := make([]Snippet, 0, len(keys))
	files := map[string]string{}
	for _, name := range keys {
		endpoint := template.Endpoints[name]
		id := snippetID(name, endpoint)
		file := filepath.ToSlash(filepath.Join("snippets", id+".js"))
		record := records[endpointKey(endpoint.Method, endpoint.URL)]
		snippet := Snippet{
			ID:                id,
			Title:             snippetTitle(name, endpoint),
			Method:            endpoint.Method,
			Path:              endpointPath(endpoint.URL),
			Category:          snippetCategory(name, endpoint),
			Tags:              []string{"learned", strings.ToUpper(endpoint.Method)},
			Description:       "从抓包中识别到的业务接口",
			SnippetFile:       file,
			UsedByStandardAPI: usedByStandardAPI(name),
			Params:            snippetParams(endpoint),
			Headers:           endpoint.Headers,
			ResponseSample:    record.Response.BodySample,
		}
		snippets = append(snippets, snippet)
		files[file] = generateSnippetSource(id, endpoint)
	}
	return snippets, files
}

func generateSnippetSource(id string, endpoint Endpoint) string {
	name := lowerCamel(id)
	return fmt.Sprintf("async function %s(ctx, input = {}) {\n%s\n  return response\n}\n", name, indentSnippetCall(endpoint))
}

func indentSnippetCall(endpoint Endpoint) string {
	call := snippetCall(endpoint, "input")
	call = strings.TrimPrefix(call, "    ")
	return "  " + strings.ReplaceAll(call, "\n    ", "\n  ")
}

func snippetParams(endpoint Endpoint) []SnippetParam {
	params := make([]SnippetParam, 0)
	for key := range endpointQuery(endpoint.URL) {
		params = append(params, SnippetParam{Name: key, Source: paramSource(key)})
	}
	for key := range endpoint.Headers {
		if isTransportHeader(key) {
			continue
		}
		params = append(params, SnippetParam{Name: key, Source: paramSource(key)})
	}
	sort.SliceStable(params, func(i, j int) bool { return params[i].Name < params[j].Name })
	return params
}

func paramSource(name string) string {
	group := modelGroup(name)
	if group == "runtime" {
		return "runtime"
	}
	return "models." + group + "." + name
}

func snippetID(name string, endpoint Endpoint) string {
	base := strings.TrimSpace(name)
	if base == "" {
		base = endpoint.Method + "_" + endpointPath(endpoint.URL)
	}
	var out strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(base) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			out.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			out.WriteByte('_')
			lastDash = true
		}
	}
	return strings.Trim(out.String(), "_")
}

func lowerCamel(id string) string {
	parts := strings.Split(id, "_")
	for i := range parts {
		if parts[i] == "" {
			continue
		}
		if i == 0 {
			continue
		}
		parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
	}
	return strings.Join(parts, "")
}

func snippetTitle(name string, endpoint Endpoint) string {
	if name != "" {
		return name
	}
	return strings.ToUpper(endpoint.Method) + " " + endpointPath(endpoint.URL)
}

func snippetCategory(name string, endpoint Endpoint) string {
	lower := strings.ToLower(name + " " + endpoint.URL)
	switch {
	case strings.Contains(lower, "channel"):
		return "channels"
	case strings.Contains(lower, "epg") || strings.Contains(lower, "playbill") || strings.Contains(lower, "schedule"):
		return "epg"
	case strings.Contains(lower, "live") || strings.Contains(lower, "play") || strings.Contains(lower, "stream"):
		return "stream"
	case strings.Contains(lower, "auth") || strings.Contains(lower, "token") || strings.Contains(lower, "license"):
		return "auth"
	case strings.Contains(lower, "user"):
		return "user"
	case strings.Contains(lower, "stb") || strings.Contains(lower, "device"):
		return "stb"
	default:
		return "unknown"
	}
}

func usedByStandardAPI(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "playlist") || strings.Contains(lower, "channel"):
		return "channels"
	case strings.Contains(lower, "epg") || strings.Contains(lower, "schedule"):
		return "channelSchedule"
	case strings.Contains(lower, "live"):
		return "live"
	case strings.Contains(lower, "replay"):
		return "replay"
	default:
		return ""
	}
}

func isTransportHeader(name string) bool {
	switch strings.ToLower(name) {
	case "content-length", "accept-encoding", "connection", "keep-alive", "transfer-encoding":
		return true
	default:
		return false
	}
}

func mustJSON(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}
