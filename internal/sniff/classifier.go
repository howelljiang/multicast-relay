package sniff

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
)

var multicastURLPattern = regexp.MustCompile(`(?i)\b(?:rtp|udp)://239(?:\.\d{1,3}){3}:\d{2,5}\b|\b239(?:\.\d{1,3}){3}:\d{2,5}\b`)

func Classify(record HTTPRecord) Result {
	text := strings.ToLower(record.Request.URL + "\n" + record.Request.BodySample + "\n" + record.Response.BodySample)
	playlistScore, playlistEvidence, playlistMapping := scorePlaylist(text, record.Response.BodySample)
	epgScore, epgEvidence, epgMapping := scoreEPG(text)
	authScore, authEvidence := scoreAuth(text)

	result := Result{Type: "unknown", Confidence: 0}
	if playlistScore >= epgScore && playlistScore >= authScore && playlistScore > 0 {
		result = Result{Type: "playlist", Confidence: clampConfidence(playlistScore), Evidence: playlistEvidence, SuggestedMapping: playlistMapping}
	}
	if epgScore > playlistScore && epgScore >= authScore && epgScore > 0 {
		result = Result{Type: "epg", Confidence: clampConfidence(epgScore), Evidence: epgEvidence, SuggestedMapping: epgMapping}
	}
	if authScore > playlistScore && authScore > epgScore && authScore > 0 {
		result = Result{Type: "auth", Confidence: clampConfidence(authScore), Evidence: authEvidence}
	}
	return result
}

func scorePlaylist(text, body string) (float64, []string, map[string]string) {
	score := 0.0
	var evidence []string
	mapping := map[string]string{}
	if multicastURLPattern.MatchString(body) || strings.Contains(text, "rtp://") || strings.Contains(text, "udp://") {
		score += 0.45
		evidence = append(evidence, "contains multicast stream URLs")
		mapping["url"] = firstField(text, "playurl", "playurlbak", "url")
	}
	for _, field := range []struct {
		key   string
		std   string
		value float64
	}{
		{"channelid", "id", 0.12},
		{"channelname", "name", 0.14},
		{"playurl", "url", 0.14},
		{"playurlbak", "url", 0.08},
		{"logoimg", "logo", 0.05},
		{"category", "category", 0.04},
	} {
		if strings.Contains(text, field.key) {
			score += field.value
			evidence = append(evidence, "field matched: "+field.key)
			if mapping[field.std] == "" {
				mapping[field.std] = field.key
			}
		}
	}
	if countLikelyItems(body) >= 5 {
		score += 0.1
		evidence = append(evidence, "response contains repeated objects")
	}
	return score, evidence, cleanMapping(mapping)
}

func scoreEPG(text string) (float64, []string, map[string]string) {
	score := 0.0
	var evidence []string
	mapping := map[string]string{}
	for _, field := range []struct {
		key   string
		std   string
		value float64
	}{
		{"schedulelist", "programs", 0.18},
		{"playbill", "programs", 0.16},
		{"program", "programs", 0.12},
		{"channelid", "channelId", 0.1},
		{"starttime", "start", 0.1},
		{"endtime", "end", 0.1},
		{"fulltime", "start", 0.12},
		{"duration", "duration", 0.1},
		{"title", "title", 0.08},
		{"name", "title", 0.05},
	} {
		if strings.Contains(text, field.key) {
			score += field.value
			evidence = append(evidence, "field matched: "+field.key)
			if mapping[field.std] == "" {
				mapping[field.std] = field.key
			}
		}
	}
	return score, evidence, cleanMapping(mapping)
}

func scoreAuth(text string) (float64, []string) {
	score := 0.0
	var evidence []string
	for _, key := range []string{"token", "session", "userid", "account", "stbid", "deviceid", "mac", "area", "region"} {
		if strings.Contains(text, key) {
			score += 0.11
			evidence = append(evidence, "identity field matched: "+key)
		}
	}
	return score, evidence
}

func RedactRecord(record *HTTPRecord) {
	fields := make(map[string]bool)
	record.Request.Headers = redactHeaders(record.Request.Headers, fields)
	record.Response.Headers = redactHeaders(record.Response.Headers, fields)
	record.Request.URL = redactSensitiveString(record.Request.URL, fields)
	record.Request.Query = redactSensitiveString(record.Request.Query, fields)
	record.Request.BodySample = redactSensitiveString(record.Request.BodySample, fields)
	record.Response.BodySample = redactSensitiveString(record.Response.BodySample, fields)
	if len(fields) > 0 {
		record.Privacy.Redacted = true
		for field := range fields {
			record.Privacy.SensitiveFields = append(record.Privacy.SensitiveFields, field)
		}
		sort.Strings(record.Privacy.SensitiveFields)
	}
}

func redactHeaders(headers map[string]string, fields map[string]bool) map[string]string {
	if headers == nil {
		return nil
	}
	redacted := make(map[string]string, len(headers))
	for key, value := range headers {
		if isSensitiveKey(key) {
			fields[key] = true
			redacted[key] = "<redacted>"
		} else {
			redacted[key] = redactSensitiveString(value, fields)
		}
	}
	return redacted
}

func redactSensitiveString(value string, fields map[string]bool) string {
	out := value
	for _, key := range []string{"token", "access_token", "session", "sid", "userid", "user_id", "account", "stbid", "stb", "deviceid", "device_id", "mac", "authorization", "cookie", "password"} {
		re := regexp.MustCompile(`(?i)(` + regexp.QuoteMeta(key) + `)(["'=:\s]+)([^&\s,"'}]+)`)
		if re.MatchString(out) {
			fields[key] = true
			out = re.ReplaceAllString(out, `${1}${2}<redacted>`)
		}
	}
	return out
}

func isSensitiveKey(key string) bool {
	key = strings.ToLower(key)
	return key == "cookie" || key == "authorization" || strings.Contains(key, "token") || strings.Contains(key, "session")
}

func HashBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func clampConfidence(score float64) float64 {
	if score > 1 {
		return 1
	}
	return score
}

func countLikelyItems(body string) int {
	return strings.Count(body, "},{") + strings.Count(body, "}, {") + strings.Count(body, "</")/2
}

func firstField(text string, fields ...string) string {
	for _, field := range fields {
		if strings.Contains(text, field) {
			return field
		}
	}
	return ""
}

func cleanMapping(mapping map[string]string) map[string]string {
	for key, value := range mapping {
		if value == "" {
			delete(mapping, key)
		}
	}
	if len(mapping) == 0 {
		return nil
	}
	return mapping
}
