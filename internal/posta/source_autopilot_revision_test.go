package posta

import (
	"testing"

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
