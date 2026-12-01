package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPaidPostRoutingAndBudget(t *testing.T) {
	var models []string
	var sorts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Provider struct{ Sort string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		models = append(models, body.Model)
		sorts = append(sorts, body.Provider.Sort)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"yes"}}],"usage":{"cost":0.0001}}`))
	}))
	defer srv.Close()
	r := NewRouter(NewOllama(""), NewOpenRouter(srv.URL, "test", "", ""))
	s := Preset("free")
	s.PaidPostAnalysis = true
	s.DailyBudgetUSD = 1
	r.LoadSettings = func() Settings { return s }
	spent := 0.
	r.Spent = func() float64 { return spent }
	bg := context.Background()
	for _, tc := range []struct {
		ctx      context.Context
		selected bool
		spent    float64
		want     Target
	}{
		{bg, true, 0, PaidVision}, {bg, false, 0, FreeVision}, {WithFreeOnly(bg), true, 0, FreeVision},
		{WithFreeDiscovery(bg), true, 0, PaidVision}, {WithFreeDiscovery(bg), false, 0, FreeVision},
		{bg, true, 1, FreeVision},
	} {
		spent = tc.spent
		before := len(models)
		_, err := r.Generate(tc.ctx, &Request{Role: RoleText, EditorialPost: tc.selected, Prompt: "test"})
		if err != nil || len(models) != before+1 || models[before] != tc.want.Model || (sorts[before] == "price") != (tc.want == PaidVision) {
			t.Fatalf("routing %+v: %v %v %v", tc, models, sorts, err)
		}
	}
}
