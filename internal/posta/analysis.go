package posta

import (
	"encoding/json"
	"strconv"
	"strings"

	"posta/internal/jx"
)

// Analysis — итог полного анализа записи.
type Analysis = jx.M

// Model responses are untrusted even when a JSON schema was requested.
// Distinguish an invalid score from a genuine zero; permissive conversion
// would otherwise turn a malformed response into negative training evidence.
func modelNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64, float32, int, int64:
		return jx.ToFloat(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func validModelPercent(value any) bool {
	n, ok := modelNumber(value)
	return ok && n >= 0 && n <= 100
}

func validModelContentVerdict(row jx.M) bool {
	if _, ok := row["advertising"].(bool); !ok || !validModelPercent(row["relevance"]) {
		return false
	}
	if value := row["topic_match"]; value != nil {
		if _, ok := value.(bool); !ok {
			return false
		}
	}
	return true
}

// The independent judge must explicitly confirm every required condition.
// Do not interpret missing safety information as an empty list.
func validOpenEditorialVerdict(row jx.M) bool {
	if !validModelContentVerdict(row) {
		return false
	}
	if _, ok := row["topic_match"].(bool); !ok {
		return false
	}
	switch flags := row["safety"].(type) {
	case []any:
		for _, flag := range flags {
			s, ok := flag.(string)
			if !ok || !contains([]string{"lewd_humor", "adult", "shock"}, s) {
				return false
			}
		}
	case []string:
		for _, s := range flags {
			if !contains([]string{"lewd_humor", "adult", "shock"}, s) {
				return false
			}
		}
	default:
		return false
	}
	return true
}

// Open editorial relevance covers the entire request, including exclusion
// clauses. Only historical comparison tests use a second subject score.
func (u *U) editorialRefinement(topic string) string {
	if u.openProfilesEnabled() {
		return ""
	}
	return TopicQueryOf(topic)
}

func (u *U) validEditorialVerdict(row jx.M) bool {
	if u.openProfilesEnabled() {
		return validOpenEditorialVerdict(row)
	}
	return validModelContentVerdict(row)
}
