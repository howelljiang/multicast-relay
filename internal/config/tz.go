package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// InitLocalTimezone loads OpenWrt's POSIX /etc/TZ (e.g. "CST-8") into time.Local
// because OpenWrt minimal images do not ship /usr/share/zoneinfo.
func InitLocalTimezone() *time.Location {
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		if loc, ok := parsePOSIXTZ(tz); ok {
			time.Local = loc
			return loc
		}
	}
	if data, err := os.ReadFile("/etc/TZ"); err == nil {
		if loc, ok := parsePOSIXTZ(strings.TrimSpace(string(data))); ok {
			time.Local = loc
			return loc
		}
	}
	// If time.Local already has a non-UTC offset (e.g. desktop Linux with /etc/localtime), keep it.
	_, offset := time.Now().Zone()
	if offset != 0 {
		return time.Local
	}
	// Default to China Standard Time (+08:00) for IPTV deployments when system TZ is missing.
	loc := time.FixedZone("CST", 8*3600)
	time.Local = loc
	return loc
}

// parsePOSIXTZ parses standard POSIX TZ strings such as "CST-8", "UTC0", "UTC+5", "IST-5:30".
// Note POSIX sign convention is inverted relative to ISO-8601: "CST-8" means UTC+8.
func parsePOSIXTZ(spec string) (*time.Location, bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, false
	}
	// Strip optional DST part after comma if present.
	if idx := strings.IndexByte(spec, ','); idx >= 0 {
		spec = spec[:idx]
	}
	// Split leading alphabetic zone name from numeric offset.
	i := 0
	for i < len(spec) && ((spec[i] >= 'A' && spec[i] <= 'Z') || (spec[i] >= 'a' && spec[i] <= 'z')) {
		i++
	}
	if i == 0 || i >= len(spec) {
		return nil, false
	}
	name := spec[:i]
	rest := spec[i:]
	// Stop at any trailing DST abbreviation (e.g. EST5EDT).
	j := 0
	for j < len(rest) && (rest[j] == '+' || rest[j] == '-' || rest[j] == ':' || (rest[j] >= '0' && rest[j] <= '9')) {
		j++
	}
	offStr := rest[:j]
	if offStr == "" {
		return nil, false
	}

	sign := 1 // POSIX: no sign or '+' means west of UTC (negative ISO offset)
	if offStr[0] == '-' {
		sign = -1
		offStr = offStr[1:]
	} else if offStr[0] == '+' {
		sign = 1
		offStr = offStr[1:]
	}

	parts := strings.Split(offStr, ":")
	hours, err := strconv.Atoi(parts[0])
	if err != nil || hours < 0 || hours > 24 {
		return nil, false
	}
	mins := 0
	if len(parts) >= 2 {
		mins, err = strconv.Atoi(parts[1])
		if err != nil || mins < 0 || mins >= 60 {
			return nil, false
		}
	}
	secs := 0
	if len(parts) >= 3 {
		secs, err = strconv.Atoi(parts[2])
		if err != nil || secs < 0 || secs >= 60 {
			return nil, false
		}
	}
	// Invert POSIX sign for Go FixedZone (east of UTC is positive).
	isoOffset := -sign * (hours*3600 + mins*60 + secs)
	return time.FixedZone(name, isoOffset), true
}
