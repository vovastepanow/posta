package posta

// Restricted search names are an independent conservative safety vocabulary,
// not a hierarchy or source-selection rule. Legacy exact names remain blocked
// even when the historical catalog has been removed.
func restrictedIntentName(text string) bool {
	switch TopicNorm(text) {
	case "для взрослых", "взрослое", "эротика", "ню", "фап контент", "порно", "xxx",
		"хентай", "hentai", "rule34", "пошлый юмор", "пошлые мемы", "жесть",
		"шок контент", "треш", "драки и насилие", "драки", "насилие",
		"аварии и катастрофы", "аварии", "дтп", "катастрофы", "nsfw":
		return true
	}
	return adultAgeMarker.MatchString(text) || len(contentSafetyLabels([]string{text})) != 0
}
