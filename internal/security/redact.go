// Package security contains shared, conservative redaction helpers.
package security

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	bearerPattern     = regexp.MustCompile(`(?i)(\bBearer\s+)[A-Za-z0-9._~+/-]+=*`)
	assignmentPattern = regexp.MustCompile(`(?i)(["']?\b(?:access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|password|passwd|api[_-]?key|authorization|cookie|set-cookie)\b["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&}]+)`)
	urlPattern        = regexp.MustCompile(`https?://[^\s"'<>]+`)
)

// IsSensitiveKey reports whether a structured field name commonly carries credentials.
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "-", ""), "_", ""))
	switch k {
	case "authorization", "proxyauthorization", "cookie", "setcookie", "password", "passwd", "secret", "clientsecret", "accesstoken", "refreshtoken", "idtoken", "apikey", "privatekey", "credential", "credentials":
		return true
	default:
		return strings.Contains(k, "secret") || strings.HasSuffix(k, "token") || strings.Contains(k, "password") || strings.Contains(k, "credential") || strings.Contains(k, "apikey") || strings.Contains(k, "privatekey")
	}
}

// RedactText masks common credential representations and sensitive URL query values.
func RedactText(value string) string {
	value = bearerPattern.ReplaceAllString(value, `${1}[REDACTED]`)
	value = assignmentPattern.ReplaceAllString(value, `${1}[REDACTED]`)
	return urlPattern.ReplaceAllStringFunc(value, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.RawQuery == "" {
			return raw
		}
		q := u.Query()
		changed := false
		for key := range q {
			if IsSensitiveKey(key) {
				q.Set(key, "[REDACTED]")
				changed = true
			}
		}
		if !changed {
			return raw
		}
		u.RawQuery = q.Encode()
		return u.String()
	})
}
