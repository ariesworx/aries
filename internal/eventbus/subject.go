package eventbus

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Subject returns the NATS subject for kind in projectID under prefix:
// <prefix>.v1.<project>.<kind>. prefix and projectID are sanitized to
// [a-zA-Z0-9_-] so untrusted values cannot inject '.', '*', '>' or
// whitespace. kind must be one of the four v1 kinds.
func Subject(prefix, projectID, kind string) (string, error) {
	p, err := sanitizeToken(prefix)
	if err != nil {
		return "", fmt.Errorf("subject prefix: %w", err)
	}
	proj, err := sanitizeToken(projectID)
	if err != nil {
		return "", fmt.Errorf("subject project: %w", err)
	}
	switch kind {
	case KindToolStarted, KindToolCompleted, KindUsageRecorded, KindGuardDecided:
	default:
		return "", fmt.Errorf("subject kind %q is not a v1 event kind", kind)
	}
	return p + ".v1." + proj + "." + kind, nil
}

func sanitizeToken(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("empty token")
	}
	var b strings.Builder
	b.Grow(len(s))
	kept := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		if allowedSubjectRune(r) {
			b.WriteRune(r)
			kept++
			continue
		}
		b.WriteByte('_')
	}
	out := b.String()
	if kept == 0 {
		return "", fmt.Errorf("token %q has no allowed characters", s)
	}
	return out, nil
}

func allowedSubjectRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}
