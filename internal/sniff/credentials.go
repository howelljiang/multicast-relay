package sniff

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CredentialSnapshot holds auto-extracted IPTV operator/user/stb/auth values from STB traffic.
type CredentialSnapshot struct {
	UpdatedAt     time.Time            `json:"updatedAt,omitempty"`
	LastSource    string               `json:"lastSource,omitempty"`
	UpdateCount   uint64               `json:"updateCount"`
	Operator      map[string]string    `json:"operator"`
	User          map[string]string    `json:"user"`
	STB           map[string]string    `json:"stb"`
	Auth          map[string]string    `json:"auth"`
	Endpoints     map[string]string    `json:"endpoints"`
	LastChanges   map[string]string    `json:"lastChanges,omitempty"`
}

// CredentialSummary is a privacy-safe view for API/LuCI display.
type CredentialSummary struct {
	UpdatedAt   time.Time         `json:"updatedAt,omitempty"`
	LastSource  string            `json:"lastSource,omitempty"`
	UpdateCount uint64            `json:"updateCount"`
	Operator    map[string]string `json:"operator"`
	User        map[string]string `json:"user"`
	STB         map[string]string `json:"stb"`
	Auth        map[string]string `json:"auth"`
	Endpoints   map[string]string `json:"endpoints"`
	LastChanges []string          `json:"lastChanges,omitempty"`
}

type CredentialTracker struct {
	mu          sync.RWMutex
	snapshot    CredentialSnapshot
	statePath   string
	providerDir string
	provider    string
	onUpdate    func(changes map[string]string)
}

func NewCredentialTracker(outputDir, providerDir, providerName string, onUpdate func(changes map[string]string)) *CredentialTracker {
	if providerName == "" {
		providerName = "default"
	}
	return &CredentialTracker{
		snapshot:    newEmptySnapshot(),
		statePath:   filepath.Join(outputDir, "credentials.json"),
		providerDir: providerDir,
		provider:    providerName,
		onUpdate:    onUpdate,
	}
}

func newEmptySnapshot() CredentialSnapshot {
	return CredentialSnapshot{
		Operator:  map[string]string{},
		User:      map[string]string{},
		STB:       map[string]string{},
		Auth:      map[string]string{},
		Endpoints: map[string]string{},
	}
}

func (t *CredentialTracker) Load() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, err := os.ReadFile(t.statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snap CredentialSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	ensureSnapshotMaps(&snap)
	t.snapshot = snap
	return nil
}

func (t *CredentialTracker) Summary() CredentialSummary {
	t.mu.RLock()
	defer t.mu.RUnlock()

	changes := make([]string, 0, len(t.snapshot.LastChanges))
	for k := range t.snapshot.LastChanges {
		changes = append(changes, k)
	}
	return CredentialSummary{
		UpdatedAt:   t.snapshot.UpdatedAt,
		LastSource:  t.snapshot.LastSource,
		UpdateCount: t.snapshot.UpdateCount,
		Operator:    copyStringMap(t.snapshot.Operator),
		User:        maskMapValues(t.snapshot.User, map[string]bool{"userToken": true}),
		STB:         copyStringMap(t.snapshot.STB),
		Auth:        maskMapValues(t.snapshot.Auth, nil),
		Endpoints:   copyStringMap(t.snapshot.Endpoints),
		LastChanges: changes,
	}
}

// Snapshot returns a full unmasked copy for internal runtime use.
func (t *CredentialTracker) Snapshot() CredentialSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return CredentialSnapshot{
		UpdatedAt:   t.snapshot.UpdatedAt,
		LastSource:  t.snapshot.LastSource,
		UpdateCount: t.snapshot.UpdateCount,
		Operator:    copyStringMap(t.snapshot.Operator),
		User:        copyStringMap(t.snapshot.User),
		STB:         copyStringMap(t.snapshot.STB),
		Auth:        copyStringMap(t.snapshot.Auth),
		Endpoints:   copyStringMap(t.snapshot.Endpoints),
		LastChanges: copyStringMap(t.snapshot.LastChanges),
	}
}

// Observe inspects an unredacted STB HTTP exchange and extracts any changed credentials or hosts.
func (t *CredentialTracker) Observe(ex CapturedExchange) map[string]string {
	if isStaticAssetPath(ex.Request.Path) {
		return nil
	}
	extractedOp := map[string]string{}
	extractedUser := map[string]string{}
	extractedSTB := map[string]string{}
	extractedAuth := map[string]string{}
	extractedEndpoints := map[string]string{}

	u, err := url.Parse(ex.Request.URL)
	path := ex.Request.Path
	if err == nil && u.Path != "" {
		path = u.Path
	}
	lowerPath := strings.ToLower(path)

	// Record known IPTV API hosts dynamically in case ISP changes backend IPs.
	host := strings.TrimSpace(ex.Request.Host)
	if host != "" {
		switch {
		case strings.Contains(lowerPath, "/iptv_epg/channel/getchannelslist") || strings.Contains(lowerPath, "/iptv_epg/channel/getplaybillsbychannelid"):
			extractedEndpoints["epgBaseUrl"] = "http://" + host
		case strings.Contains(lowerPath, "/iptv_epg/live/getlivesource"):
			extractedEndpoints["liveBaseUrl"] = "http://" + host
		case strings.Contains(lowerPath, "/iptv-mgiauth/v1/toc/start/auth"):
			extractedEndpoints["authBaseUrl"] = "http://" + host
		case strings.Contains(lowerPath, "/aaa/apk/license") || strings.Contains(lowerPath, "/aaa/apk/live_detail_auth"):
			extractedEndpoints["aaaBaseUrl"] = "http://" + host
		}
	}

	// Only extract STB credentials from IPTV-relevant traffic (avoid unrelated LAN HTTP noise).
	if !isIPTVExchange(lowerPath, ex) {
		return nil
	}

	if ua := headerCaseInsensitive(ex.Request.Headers, "User-Agent"); ua != "" && strings.Contains(ua, "Dalvik") {
		extractedSTB["userAgent"] = ua
	}
	if cookie := headerCaseInsensitive(ex.Request.Headers, "Cookie"); cookie != "" {
		extractedAuth["cookie"] = cookie
	}
	if authz := headerCaseInsensitive(ex.Request.Headers, "Authorization"); authz != "" {
		extractedAuth["authorization"] = authz
	}

	// Extract from query parameters.
	if err == nil {
		for key, vals := range u.Query() {
			if len(vals) == 0 {
				continue
			}
			val := strings.TrimSpace(vals[0])
			if val == "" || strings.Contains(val, "<redacted>") {
				continue
			}
			classifyParam(lowerPath, key, val, extractedOp, extractedUser, extractedSTB, extractedAuth)
		}
	}

	// Extract from form-encoded request body if present.
	if body := strings.TrimSpace(ex.Request.BodySample); body != "" && strings.Contains(body, "=") && !strings.HasPrefix(body, "{") {
		if vals, err := url.ParseQuery(body); err == nil {
			for key, list := range vals {
				if len(list) == 0 || strings.TrimSpace(list[0]) == "" {
					continue
				}
				classifyParam(lowerPath, key, strings.TrimSpace(list[0]), extractedOp, extractedUser, extractedSTB, extractedAuth)
			}
		}
	}

	// Extract dynamic auth fields from JSON response bodies (e.g. /aaa/apk/license, /aaa/apk/live_detail_auth).
	if respBody := strings.TrimSpace(ex.Response.BodySample); strings.HasPrefix(respBody, "{") {
		var payload map[string]any
		if err := json.Unmarshal([]byte(respBody), &payload); err == nil {
			if msg, ok := payload["msg"].(map[string]any); ok {
				if v := stringValue(msg["license"]); v != "" {
					extractedAuth["license"] = v
				}
				if v := stringValue(msg["playAuthSign"]); v != "" {
					extractedAuth["playAuthSign"] = v
				}
				if v := stringValue(msg["authTimestamp"]); v != "" {
					extractedAuth["authTimestamp"] = v
				}
				if v := stringValue(msg["ability"]); v != "" {
					extractedUser["usergroup"] = v
				}
				if v := stringValue(msg["mgUserId"]); v != "" {
					extractedUser["mgUserId"] = v
				}
			}
			if v := stringValue(payload["userToken"]); v != "" {
				extractedUser["userToken"] = v
				extractedAuth["userToken"] = v
			}
		}
	}

	t.mu.Lock()
	ensureSnapshotMaps(&t.snapshot)
	changes := map[string]string{}
	mergeChanges(t.snapshot.Operator, extractedOp, "operator.", changes)
	mergeChanges(t.snapshot.User, extractedUser, "user.", changes)
	mergeChanges(t.snapshot.STB, extractedSTB, "stb.", changes)
	mergeChanges(t.snapshot.Auth, extractedAuth, "auth.", changes)
	mergeChanges(t.snapshot.Endpoints, extractedEndpoints, "endpoints.", changes)

	if len(changes) == 0 {
		t.mu.Unlock()
		return nil
	}

	t.snapshot.UpdatedAt = time.Now()
	t.snapshot.LastSource = ex.Request.Method + " " + path
	t.snapshot.UpdateCount++
	t.snapshot.LastChanges = changes
	snapCopy := t.snapshot
	t.mu.Unlock()

	_ = t.saveState(snapCopy)
	_ = t.syncToProviderModels(snapCopy)
	if t.onUpdate != nil {
		t.onUpdate(changes)
	}
	return changes
}

func isIPTVExchange(lowerPath string, ex CapturedExchange) bool {
	if strings.Contains(lowerPath, "iptv") || strings.Contains(lowerPath, "/aaa/") ||
		strings.Contains(lowerPath, "playbill") || strings.Contains(lowerPath, "channel") ||
		strings.Contains(lowerPath, "livesource") {
		return true
	}
	q := strings.ToLower(ex.Request.Query)
	return strings.Contains(q, "usertoken=") || strings.Contains(q, "stbid=") || strings.Contains(q, "userid=")
}

func isStaticAssetPath(rawPath string) bool {
	path := rawPath
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}
	lower := strings.ToLower(path)
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".svg", ".ico", ".css", ".js", ".woff", ".woff2", ".ttf", ".ts", ".m4s"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func classifyParam(lowerPath, key, val string, op, user, stb, auth map[string]string) {
	switch key {
	case "userToken", "user_token":
		user["userToken"] = val
		auth["userToken"] = val
	case "userId", "user_id":
		user["userId"] = val
	case "usergroup":
		user["usergroup"] = val
	case "userMac", "mac":
		stb["userMac"] = val
		user["userMac"] = val
	case "uhdUser":
		user["uhdUser"] = val
	case "ctvUser":
		user["ctvUser"] = val
	case "stbId", "stb_id":
		stb["stbId"] = val
	case "did":
		stb["did"] = val
	case "mod":
		stb["mod"] = val
	case "mf":
		stb["mf"] = val
	case "romVer":
		stb["romVer"] = val
	case "appVersion":
		stb["appVersion"] = val
	case "version":
		stb["version"] = val
	case "support":
		// Keep full IPTV EPG support flag over short start/auth variant.
		if !strings.Contains(lowerPath, "start/auth") || stb["support"] == "" {
			stb["support"] = val
		}
	case "verMod":
		stb["verMod"] = val
	case "areaCode":
		op["areaCode"] = val
	case "operator":
		if val != "" {
			op["operator"] = val
		}
	case "platform":
		op["platform"] = val
	case "cp":
		op["cp"] = val
	case "perRecommend":
		op["perRecommend"] = val
	case "abt":
		op["abt"] = val
	case "isIptvPlugin":
		op["isIptvPlugin"] = val
	case "sOperatorId":
		op["sOperatorId"] = val
	case "agemod":
		op["agemod"] = val
	case "license":
		auth["license"] = val
	case "signatures":
		auth["signatures"] = val
	case "timestamp":
		auth["timestamp"] = val
	case "sign":
		if strings.Contains(lowerPath, "start/auth") {
			auth["startAuthSign"] = val
		} else if strings.Contains(lowerPath, "live_detail_auth") {
			auth["liveDetailAuthSign"] = val
		} else {
			auth["sign"] = val
		}
	case "data":
		if strings.HasPrefix(val, "{") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(val), &obj); err == nil {
				for dk, dv := range obj {
					if sv := stringValue(dv); sv != "" {
						classifyParam(lowerPath, dk, sv, op, user, stb, auth)
					}
				}
			}
		}
	}
}

func (t *CredentialTracker) saveState(snap CredentialSnapshot) error {
	if err := os.MkdirAll(filepath.Dir(t.statePath), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := t.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, t.statePath)
}

func (t *CredentialTracker) syncToProviderModels(snap CredentialSnapshot) error {
	if t.providerDir == "" {
		return nil
	}
	modelsPath := filepath.Join(t.providerDir, t.provider, "models.json")
	if err := os.MkdirAll(filepath.Dir(modelsPath), 0755); err != nil {
		return err
	}

	existing := map[string]any{}
	if data, err := os.ReadFile(modelsPath); err == nil {
		_ = json.Unmarshal(data, &existing)
	}

	mergeSection := func(section string, values map[string]string) {
		if len(values) == 0 {
			return
		}
		sec, ok := existing[section].(map[string]any)
		if !ok || sec == nil {
			sec = map[string]any{}
		}
		for k, v := range values {
			if v != "" {
				sec[k] = v
			}
		}
		existing[section] = sec
	}

	mergeSection("operator", snap.Operator)
	mergeSection("user", snap.User)
	mergeSection("stb", snap.STB)
	mergeSection("auth", snap.Auth)
	mergeSection("endpoints", snap.Endpoints)
	if _, ok := existing["runtime"]; !ok {
		existing["runtime"] = map[string]any{}
	}

	data, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return err
	}
	tmp := modelsPath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, modelsPath)
}

func ensureSnapshotMaps(s *CredentialSnapshot) {
	if s.Operator == nil {
		s.Operator = map[string]string{}
	}
	if s.User == nil {
		s.User = map[string]string{}
	}
	if s.STB == nil {
		s.STB = map[string]string{}
	}
	if s.Auth == nil {
		s.Auth = map[string]string{}
	}
	if s.Endpoints == nil {
		s.Endpoints = map[string]string{}
	}
}

func mergeChanges(dst, src map[string]string, prefix string, changes map[string]string) {
	for k, v := range src {
		if v == "" || dst[k] == v {
			continue
		}
		dst[k] = v
		changes[prefix+k] = v
	}
}

func copyStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func maskMapValues(src map[string]string, onlyKeys map[string]bool) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		if onlyKeys == nil || onlyKeys[k] {
			out[k] = maskSecret(v)
		} else {
			out[k] = v
		}
	}
	return out
}

func maskSecret(v string) string {
	if len(v) <= 8 {
		if v == "" {
			return ""
		}
		return "****"
	}
	return v[:4] + "****" + v[len(v)-4:]
}

func headerCaseInsensitive(headers map[string]string, key string) string {
	for k, v := range headers {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
