package posta

import "testing"

func TestRestrictedIntentWithoutCatalog(t *testing.T) {
	a := &App{}
	for _, topic := range []string{"18+", "мемы 18+", "Пошлый юмор", "Жесть", "Аварии и катастрофы", "rule34", "adult.erotic", "C++ + Жесть"} {
		if !a.TopicIsRestricted(topic) {
			t.Fatalf("restricted query lost without taxonomy: %q", topic)
		}
	}
	for _, topic := range []string{"C++", "История 1812 года", "Физика 18", "Кулинария"} {
		if a.TopicIsRestricted(topic) {
			t.Fatalf("unrelated query restricted: %q", topic)
		}
	}
}
