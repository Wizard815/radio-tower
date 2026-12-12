package tower

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Scrub masks what must never reach the kitchen: secrets (the rules from
// T.I.T.A.N and A.U.T.O's internal/redact), then URLs, IP addresses, host
// names, ports, file paths, and any exact terms Wizard lists in
// RADIO_SCRUB_TERMS (real host names, family names). It returns the clean
// text and how much of the text was masked (0 to 1).
type Scrubber struct {
	terms []*regexp.Regexp
}

var secretRules = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), "[secret]"},
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_\-]{16,}|\bgh[pousr]_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}|\bxox[abprs]-[A-Za-z0-9\-]{10,}|\bAKIA[0-9A-Z]{16}\b|\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`), "[secret]"},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/\-]{12,}=*`), "[secret]"},
	{regexp.MustCompile(`(?i)\b([a-z_]*(?:password|passwd|secret|token|api[_-]?key|apikey|auth)[a-z_]*)(\s*[=:]\s*|"\s*:\s*")["']?[^\s"',;&]{3,}`), "[secret]"},
	{regexp.MustCompile(`(?i)(://[^/\s:@]+:)[^@\s/]+@`), "${1}[secret]@"},
	{regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`), "[email]"},
}

var placeRules = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://\S+`), "[link]"},
	{regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?(?::\d{1,5})?\b`), "[address]"},
	{regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){2,7}[0-9a-f]{0,4}\b`), "[address]"},
	{regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?)*\.(?:local|lan|home|internal|localdomain|arpa|com|net|org|io|dev|app|cloud|xyz|me)\b`), "[host]"},
	{regexp.MustCompile(`(?:^|\s)(?:~|\.{1,2})?(?:/[\w.\-]+){2,}/?`), " [path]"},
	{regexp.MustCompile(`(?i)\b[a-z]:\\[^\s]+`), "[path]"},
	{regexp.MustCompile(`(?:^|\s):\d{2,5}\b`), " [port]"},
	{regexp.MustCompile(`\b[0-9a-fA-F]{24,}\b|\b[A-Za-z0-9+/_\-]{32,}={0,2}`), "[secret]"},
}

// NewScrubber takes Wizard's own list of exact words to mask (comma separated).
func NewScrubber(terms string) *Scrubber {
	s := &Scrubber{}
	for _, t := range strings.Split(terms, ",") {
		t = strings.TrimSpace(t)
		if len(t) < 2 {
			continue
		}
		s.terms = append(s.terms, regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(t)+`\b`))
	}
	return s
}

// Text cleans text for the kitchen.
func (s *Scrubber) Text(text string) (string, float64) {
	before := utf8.RuneCountInString(strings.TrimSpace(text))
	out := text
	masked := 0
	apply := func(re *regexp.Regexp, with string) {
		out = re.ReplaceAllStringFunc(out, func(m string) string {
			masked += utf8.RuneCountInString(strings.TrimSpace(m))
			return re.ReplaceAllString(m, with)
		})
	}
	for _, r := range secretRules {
		apply(r.re, r.with)
	}
	for _, re := range s.terms {
		apply(re, "[name]")
	}
	for _, r := range placeRules {
		apply(r.re, r.with)
	}
	out = strings.TrimSpace(strings.Join(strings.Fields(out), " "))
	if before == 0 {
		return out, 0
	}
	f := float64(masked) / float64(before)
	if f > 1 {
		f = 1
	}
	return out, f
}

// Secrets masks only secrets: every room gets this, the kitchen gets Text.
func Secrets(text string) string {
	for _, r := range secretRules {
		text = r.re.ReplaceAllString(text, r.with)
	}
	return text
}
