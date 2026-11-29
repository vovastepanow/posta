package llm

import (
	"context"
	"testing"
)

func TestAnalysisThresholdUsesOneSettingsSnapshot(t *testing.T) {
	loads := 0
	r := &Router{LoadSettings: func() Settings {
		loads++
		s := Preset("free")
		if loads > 1 {
			s.Roles[RoleAnalysis] = RoleConfig{Primary: Off, Fallback: Off}
		}
		return s
	}}
	if got := r.AnalysisThreshold(context.Background(), 80); got != 65 || loads != 1 {
		t.Fatalf("threshold=%d settings loads=%d", got, loads)
	}
}
