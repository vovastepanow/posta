package posta

import (
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestTransactionalCatalogMembershipPreservesLiteralIntent(t *testing.T) {
	entry := jx.M{"topics": []string{"C++"}}
	if !databaseAppCatalogEntryMatches(&autopilotJob{Topic: "C++"}, entry) {
		t.Fatal("exact manual source rejected")
	}
	for _, query := range []string{"C", "C#"} {
		if databaseAppCatalogEntryMatches(&autopilotJob{Topic: query}, entry) {
			t.Fatalf("unrelated literal query %q inherited source", query)
		}
	}
	excluded := jx.M{"excluded_topics": []string{"C++"}}
	if databaseAppCatalogEntryMatches(&autopilotJob{Topic: "C++"}, excluded) || !databaseAppCatalogEntryMatches(&autopilotJob{Topic: "C#"}, excluded) {
		t.Fatal("topic exclusion lost literal punctuation")
	}
}

func TestFullIntentSourceMembershipMatchesDeliveryGuard(t *testing.T) {
	a := &App{DB: &db.DB{}}
	const base = "C++"
	const intent = "C++ ? без рекламы"
	const other = "C++ ? только видео"
	for _, tc := range []struct {
		entry jx.M
		topic string
		want  bool
	}{
		{jx.M{"topics": []string{intent}}, intent, true},
		{jx.M{"topics": []string{intent}}, base, false},
		{jx.M{"topics": []string{intent}}, other, false},
		{jx.M{"topics": []string{base}}, intent, true},
		{jx.M{"topics": []string{base}, "excluded_topics": []string{intent}}, intent, false},
		{jx.M{"topics": []string{base}, "excluded_topics": []string{intent}}, other, true},
		{jx.M{"topics": []string{base}, "query": "без рекламы"}, intent, true},
		{jx.M{"topics": []string{base}, "query": "без рекламы"}, other, false},
	} {
		job := &autopilotJob{Topic: tc.topic, TopicKey: autopilotTopicKey(tc.topic)}
		if got := a.CatalogEntryMatchesTopic(tc.entry, tc.topic, false); got != tc.want {
			t.Fatalf("collector membership: %q, %v, got %v", tc.topic, tc.entry, got)
		}
		if got := databaseAppCatalogEntryMatches(job, tc.entry); got != tc.want {
			t.Fatalf("transaction membership: %q, %v, got %v", tc.topic, tc.entry, got)
		}
	}
	profiles := jx.M{autopilotTopicKey(intent): jx.M{"topic": intent, "state": "active"}, autopilotTopicKey(other): jx.M{"topic": other, "state": "probation"}}
	got := autopilotProjectionTopics(profiles)
	if len(got) != 2 || got[0] == base || got[1] == base {
		t.Fatalf("projection lost explicit qualifications: %v", got)
	}
}
