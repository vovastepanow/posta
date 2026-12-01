package posta

import (
	"context"
	"os"
	"strings"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestOpenSearchProfileIdentity(t *testing.T) {
	for _, pair := range [][2]string{
		{"C++", "C#"}, {"C#", "C"},
		{"Мемы про котов", "Мемы про котов без мата"},
		{"SMM", "SMM и блогинг"},
	} {
		if openSearchProfileKey(pair[0]) == openSearchProfileKey(pair[1]) || openSearchProfileID(pair[0]) == openSearchProfileID(pair[1]) {
			t.Fatalf("different intents merged: %q and %q", pair[0], pair[1])
		}
	}
	if openSearchProfileID("  SMM  ") != openSearchProfileID("smm") {
		t.Fatal("case and whitespace should not split identical queries")
	}
	query := "Практические советы по продвижению стоматологических клиник в Telegram без рекламы"
	entry := NormalizeTopicEntry(&Topic{ID: openSearchProfileID(query), Title: query})
	if entry.Title != query || entry.Parent != nil {
		t.Fatalf("query was truncated or assigned a parent: %+v", entry)
	}
}

func TestExactSearchProfileWinsOverLegacyAlias(t *testing.T) {
	legacy := &Topic{ID: "legacy", Title: "Programming", Aliases: []string{"C++"}}
	exact := &Topic{ID: openSearchProfileID("C++"), Title: "C++"}
	other := &Topic{ID: openSearchProfileID("C#"), Title: "C#"}
	a := &App{catalog: &Catalog{idx: buildTopicIndex([]*Topic{legacy, other, exact})}}
	if a.TopicLookup("C++") != exact || a.TopicLookup("C#") != other {
		t.Fatal("legacy normalization swallowed exact query")
	}
}

func TestOpenSettingsPreserveLiteralIntent(t *testing.T) {
	s := normalizedSettingsForMode(DefaultSettings(), jx.M{"topic": "C++", "topic2": "C#", "query": "C++ ? без рекламы"}, true)
	if jx.Str(s, "topic") != "C++" || jx.Str(s, "topic2") != "C#" || jx.Str(s, "query") != "C++ ? без рекламы" {
		t.Fatalf("search intent lost: %v", s)
	}
	long := strings.Repeat("a", 200)
	if literalIntentKey(long+" C++") == literalIntentKey(long+" C#") {
		t.Fatal("compound key was truncated")
	}
}

func TestLiteralIndexKeepsPunctuationDistinct(t *testing.T) {
	a, b := &Topic{ID: "first", Title: "C++"}, &Topic{ID: "second", Title: "C#"}
	idx := buildTopicIndex([]*Topic{a, b})
	if idx.byLiteral["c++"] != a || idx.byLiteral["c#"] != b || idx.byLiteral["c"] != nil {
		t.Fatal("literal lookup inherited a taxonomy alias")
	}
}

func TestOpenProfileTitlePreservesQuotes(t *testing.T) {
	query := `мемы про игру "The Sims" без рекламы`
	entry := NormalizeTopicEntry(&Topic{ID: openSearchProfileID(query), Title: query, Manual: true})
	if entry.Title != query || openSearchProfileKey(entry.Title) != openSearchProfileKey(query) {
		t.Fatalf("quoted literal search changed: %q", entry.Title)
	}
}

func TestOpenCriteriaMustMatchExactIntent(t *testing.T) {
	e := &Topic{Title: "C++", Key: "tech.programming", Profile: &TopicProfile{V: TopicProfileVersion, Criteria: "legacy"}}
	if openProfileCriteria(e) != nil {
		t.Fatal("old tree criteria used for independent profile")
	}
	e.Profile.OpenIntent = openSearchProfileKey(e.Title)
	if openProfileCriteria(e) != e.Profile {
		t.Fatal("fresh independent criteria ignored for historical title")
	}
	e.Title = "C#"
	if openProfileCriteria(e) != nil {
		t.Fatal("criteria reused after query changed")
	}
}

func TestOpenPromptPreservesFullIntentAndExactCriteria(t *testing.T) {
	const intent = "C++ + Linux ? без рекламы"
	first := &Topic{ID: openSearchProfileID("C++"), Title: "C++", Profile: &TopicProfile{
		V: TopicProfileVersion, OpenIntent: openSearchProfileKey("C++"), Criteria: "unrelated first profile",
	}}
	full := &Topic{ID: openSearchProfileID(intent), Title: intent, Profile: &TopicProfile{
		V: TopicProfileVersion, OpenIntent: openSearchProfileKey(intent), Criteria: "разборы Linux", Exclude: "реклама",
	}}
	a := &App{DB: &db.DB{}, catalog: &Catalog{idx: buildTopicIndex([]*Topic{first, full})}}
	if got := a.TopicPromptContext(intent); got != "«"+intent+"»" {
		t.Fatalf("prompt lost explicit constraints: %q", got)
	}
	if got := a.TopicProfileHint(intent); !strings.Contains(got, "разборы Linux") || !strings.Contains(got, "реклама") || strings.Contains(got, "unrelated first profile") || !strings.Contains(got, "не заменяют буквальный запрос") {
		t.Fatalf("prompt inherited or lost criteria: %q", got)
	}
}

func TestOpenProfileQueryPreservesSpecificity(t *testing.T) {
	for _, q := range []string{"C++23", "C# .NET", "Новости 2026 года без политики", `"The Sims" моды`, "SMM для стоматологических клиник без рекламы"} {
		if got := cleanOpenProfileQuery("  " + q + "  "); got != q {
			t.Fatalf("query %q lost specificity: %q", q, got)
		}
	}
}

func TestRegistryDoesNotMergeDerivedLiteralQueries(t *testing.T) {
	d := &SourceDB{Topics: []*Topic{{ID: "t12345678", Title: "Programming", Aliases: []string{"C++"}}}, Suggestions: []jx.M{{"topic": "C++"}, {"topic": "C#"}, {"topic": "C"}}}
	idx := buildTopicIndex(topicRegistryFromDB(d))
	for _, q := range []string{"C++", "C#", "C"} {
		e := idx.byLiteral[openSearchProfileKey(q)]
		if e == nil || e.ID != openSearchProfileID(q) || e.Title != q || e.Parent != nil {
			t.Fatalf("literal %q missing or inherited: %+v", q, e)
		}
	}
}

func TestCompoundSearchProfileDoesNotTruncateAtPrimaryLength(t *testing.T) {
	primary := strings.Repeat("а", 200)
	second := strings.Repeat("б", 200)
	first := primary + " + " + second + " ? C++"
	other := primary + " + " + second + " ? C#"
	if openSearchProfileID(first) == openSearchProfileID(other) {
		t.Fatal("distinct full profiles collapsed at primary length")
	}
	e := NormalizeTopicEntry(&Topic{ID: openSearchProfileID(first), Title: first, Manual: true})
	if e.Title != first || normalizeSearchIntent(first) != first {
		t.Fatalf("full intent lost: %q", e.Title)
	}
}

func TestLongOpenIntentPromptRetainsRefinement(t *testing.T) {
	a := &App{DB: &db.DB{}}
	intent := strings.Repeat("а", 100) + " + " + strings.Repeat("б", 100) + " ? без рекламы"
	if got := a.TopicPromptContext(intent); got != "«"+intent+"»" {
		t.Fatalf("prompt truncated: %q", got)
	}
}

func TestOpenEditorialVerdictRequiresExplicitMatchAndSafety(t *testing.T) {
	row := jx.M{"relevance": 90, "advertising": false, "topic_match": true, "safety": []any{}}
	if !validOpenEditorialVerdict(row) {
		t.Fatal("valid independent verdict rejected")
	}
	for _, patch := range []jx.M{
		{"topic_match": nil}, {"safety": nil}, {"safety": "adult"}, {"safety": []any{"unknown"}}, {"safety": []any{false}},
	} {
		if validOpenEditorialVerdict(jx.Merge(row, patch)) {
			t.Fatalf("incomplete or invalid verdict accepted: %v", patch)
		}
	}
	if !validOpenEditorialVerdict(jx.Merge(row, jx.M{"topic_match": false, "safety": []any{"adult"}})) {
		t.Fatal("explicit negative/safety verdict discarded")
	}
}

func TestVisibleSearchProfilesDoNotExposeOtherUserIntents(t *testing.T) {
	keys := visibleSearchProfileKeys([]string{"C++", "C++ ? без рекламы"}, []autopilotDemandSettings{{Topic: "Linux"}})
	for _, topic := range []string{"C++", "C++ ? без рекламы", "Linux", "Юмор и развлечения"} {
		if !keys[literalIntentKey(topic)] {
			t.Fatalf("missing allowed profile %q", topic)
		}
	}
	for _, topic := range []string{"C#", "C", "личный запрос другого пользователя"} {
		if keys[literalIntentKey(topic)] {
			t.Fatalf("exposed unrelated profile %q", topic)
		}
	}
}

func TestOpenProfileIDsKeepLegacyAndUse128BitsForNew(t *testing.T) {
	query := "C++ ? без рекламы"
	id := openSearchProfileID(query)
	if len(id) != 33 || !topicIDRe.MatchString(id) {
		t.Fatalf("new profile ID is not a valid 128-bit identifier: %q", id)
	}
	for _, existing := range []string{"t12345678", id} {
		entry := NormalizeTopicEntry(&Topic{ID: existing, Title: query, Manual: true})
		if entry.ID != existing {
			t.Fatalf("stored profile ID rewritten: %s", entry.ID)
		}
	}
	entry := NormalizeTopicEntry(&Topic{Title: query, Manual: true})
	if entry.ID != id {
		t.Fatalf("missing ID fell back to lossy legacy identity: %s", entry.ID)
	}
}

func TestOpenProfilesConcurrentEnsurePostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := &App{DB: d}, &App{DB: d}
	for _, app := range []*App{a, b} {
		if err := app.LoadCatalog(ctx); err != nil {
			t.Fatal(err)
		}
	}
	query := "C++ без рекламы " + randHex(6)
	created, err := a.ensureOpenSearchProfile(ctx, query)
	if err != nil || created == nil {
		t.Fatalf("profile creation: %v %v", created, err)
	}
	withCriteria := *created
	withCriteria.Profile = &TopicProfile{OpenIntent: literalIntentKey(query), V: TopicProfileVersion, Criteria: "Практические примеры", Question: "Соответствует запросу?", Smart: true}
	if _, err := a.TopicSave(ctx, &withCriteria); err != nil {
		t.Fatal(err)
	}
	// B still has the snapshot from before A created this profile.
	got, err := b.ensureOpenSearchProfile(ctx, query)
	if err != nil || got == nil || got.ID != created.ID || openProfileCriteria(got) == nil {
		t.Fatalf("stale ensure overwrote existing criteria: %v %v", got, err)
	}
	// A stale LLM generation can arrive after another process saved its result.
	late := &TopicProfile{OpenIntent: literalIntentKey(query), V: TopicProfileVersion, Criteria: "Запоздалый результат", Question: "Соответствует запросу?", Smart: true}
	winner, err := b.saveOpenGeneratedProfile(ctx, created, late)
	if err != nil || winner == nil || winner.Criteria != withCriteria.Profile.Criteria {
		t.Fatalf("late generation replaced existing criteria: %v %v", winner, err)
	}
	other := withCriteria
	other.Title = query + " C#"
	if _, err := b.TopicSave(ctx, &other); err == nil {
		t.Fatal("conflicting profile ID overwrote a different query")
	}
	if err := a.refreshCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	if got := a.TopicLookup(query); got == nil || openProfileCriteria(got) == nil {
		t.Fatal("original profile was lost")
	}
	if a.TopicLookup(other.Title) != nil {
		t.Fatal("conflicting profile was saved")
	}
}

func TestLiteralSourceCountsDoNotInheritOrDoubleCount(t *testing.T) {
	d := &SourceDB{
		Telegram: []jx.M{
			{"id": "first", "topics": []string{"C++", " c++ ", "C#"}},
			{"id": "second", "topics": []string{"C++ без рекламы"}},
		},
		VK: []jx.M{{"id": "third", "topics": []string{"C", "C#"}}},
	}
	counts := literalTopicSourceCounts(d)
	a := &App{DB: &db.DB{}}
	for query, want := range map[string]int{"C++": 1, "C#": 2, "C": 1, "C++ без рекламы": 1, "Programming": 0} {
		if got := counts[literalIntentKey(query)]; got != want {
			t.Errorf("batch %q=%d, want %d", query, got, want)
		}
		if got := a.TopicOwnSourceCount(&Topic{Title: query}, d); got != want {
			t.Errorf("single %q=%d, want %d", query, got, want)
		}
	}
}
