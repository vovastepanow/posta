package posta

import (
	"posta/internal/config"
	"regexp"
	"strings"

	"posta/internal/jx"
)

// The relevance judge sees the requested topic. Check its labels separately,
// without the collection topic or source name, using the actual topic meanings.
func (u *U) verifyContentTags(raw any, description, caption string, private bool) []string {
	safety := u.contentSafetyTags(raw)
	// Newly detected sensitive content must not be sent to another external call.
	if len(safety) > 0 {
		private = true
	}
	tags := u.classifyContent(description, caption, private)
	if tags == nil {
		if !private {
			return nil
		}
		tags = []string{}
	}
	if len(tags)+len(safety) > config.ContentTagsMax {
		tags = tags[:max(0, config.ContentTagsMax-len(safety))]
	}
	tags = append(tags, safety...)
	return tags
}

func (u *U) confirmedContentTags(tags []string, response jx.M, text string) []string {
	normalize := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, "ё", "е"))), " ")
	}
	text = normalize(text)
	confirmed := map[string]bool{}
	for _, entry := range jx.Maps(response, "verified") {
		quote := normalize(jx.Str(entry, "evidence"))
		if jx.Bool(entry, "matches") && runeLen(quote) >= 12 && contentEvidenceGrounded(text, quote) {
			confirmed[jx.Str(entry, "tag")] = true
		}
	}
	out := []string{}
	for _, key := range tags {
		if tagInfo[key].NSFW || confirmed[key] {
			out = append(out, key)
		}
	}
	return out
}

var contentMetadataToken = regexp.MustCompile(`(^|[^\pL\pN_])([#@][\pL\pN_]+|https?://[^\s]+)`)

// A literal quote is necessary, but metadata alone is not evidence of subject.
// This is a provenance check, not a keyword-based semantic classifier.
func contentEvidenceGrounded(text, quote string) bool {
	normalize := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, "ё", "е"))), " ")
	}
	text, quote = normalize(text), normalize(quote)
	if quote == "" || !strings.Contains(text, quote) {
		return false
	}
	text = normalize(contentMetadataToken.ReplaceAllString(text, "$1 "))
	quote = normalize(contentMetadataToken.ReplaceAllString(quote, "$1 "))
	return runeLen(quote) >= 4 && strings.Contains(text, quote)
}

// Safety labels are independent of search intent and never compete for the
// limited number of old thematic labels. Keep compatibility with stored flags.
func contentSafetyLabels(raw any) []string {
	out := []string{}
	for _, value := range jx.ToStrs(raw) {
		key := strings.ToLower(strings.TrimSpace(value))
		switch {
		case key == "lewd_humor" || key == ContentLewdHumorTag:
			key = ContentLewdHumorTag
		case key == "adult" || strings.HasPrefix(key, "adult."):
			key = "adult"
		case key == "shock" || strings.HasPrefix(key, "shock."):
			key = "shock"
		default:
			continue
		}
		if !contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

func (u *U) contentSafetyTags(raw any) []string {
	return contentSafetyLabels(raw)
}

// Topic relevance and optional content labels are independent decisions. A
// provider outage must not erase a valid relevance analysis or its safety flags.
func (u *U) applyContentClassification(result jx.M, description, caption string, private bool) {
	raw := result["tags"]
	if u.openProfilesEnabled() {
		finishOpenContentLabels(result, u.contentSafetyTags(raw))
		return
	}
	tags := u.verifyContentTags(raw, description, caption, private)
	pending := tags == nil && !private
	if pending {
		tags = u.contentSafetyTags(raw)
	}
	result["tags"] = tags
	result["tags_classification_pending"] = pending
	if pending {
		reason := u.classificationReason
		if reason == "" {
			reason = "unresolved"
		}
		result["tags_classification_reason"] = reason
	} else {
		delete(result, "tags_classification_reason")
	}
}

// The collector's relevance analysis can use a storyboard, but topic labels
// must be based on the complete video and its sound.
func (u *U) applyVideoClassification(result jx.M, item jx.M, localVideo, caption string, private bool) {
	safety := u.contentSafetyTags(result["tags"])
	if private || jx.Bool(item, "source_sensitive") || jx.Bool(item, "nsfw") || len(jx.ToStrs(item["safety"])) > 0 || len(safety) > 0 {
		result["tags"] = safety
		result["tags_classification_pending"] = true
		result["tags_classification_reason"] = "sensitive_media"
		return
	}
	u.classificationMediaSafety = nil
	u.publicMediaDescriptions = nil
	u.classificationErr = nil
	u.classificationReason = ""
	// The full-video/audio check is still mandatory. Only its extra
	// taxonomy call is removed in open-search mode.
	previous := u.publicObservationOnly
	if u.openProfilesEnabled() {
		u.publicObservationOnly = true
	}
	defer func() { u.publicObservationOnly = previous }()
	var tags []string
	var unsafe bool
	if len(ContentGallery(item)) > 1 {
		tags, unsafe = u.classifyPublicMixedAlbum(item, caption)
	} else if localVideo != "" {
		tags, unsafe = u.classifyPublicVideoFile(localVideo, caption)
	} else {
		tags, unsafe = u.classifyPublicVideo(jx.Str(item, "video"), caption)
	}
	if unsafe {
		result["tags"] = u.contentAnalysisTags("", safety, u.classificationMediaSafety)
		result["tags_classification_pending"] = true
		result["tags_classification_reason"] = "sensitive_media"
		return
	}
	result["tags"] = tags
	result["tags_classification_pending"] = tags == nil
	if tags == nil {
		reason := u.classificationReason
		if reason == "" {
			reason = "unresolved"
		}
		result["tags_classification_reason"] = reason
	} else {
		delete(result, "tags_classification_reason")
	}
}

// Keep safety flags separate from editorial relevance; no topic labels
// are needed to complete the analysis of a text or image.
func finishOpenContentLabels(result jx.M, safety []string) {
	result["tags"] = safety
	result["tags_classification_pending"] = false
	delete(result, "tags_classification_reason")
}

// completeVideoEditorialEvidence prepares a public, query-independent media
// observation before the editorial judge. Unknown or sensitive media never
// becomes a negative relevance verdict or a public model input on retry.
func (u *U) completeVideoEditorialEvidence(item jx.M, localVideo, topic string) string {
	u.classificationErr = nil
	u.classificationReason = ""
	u.publicMediaDescriptions = nil
	u.classificationMediaSafety = nil
	if u.analysisPrivate(topic, item) || sourceReviewSensitive(item) || u.publicContentExcluded(item) ||
		jx.Bool(item, "media_incomplete") || jx.Bool(item, "text_incomplete") || jx.Bool(item, "video_unavailable") ||
		(localVideo == "" && len(ContentGallery(item)) <= 1) {
		return ""
	}
	result := jx.M{}
	u.applyVideoClassification(result, item, localVideo, PostCaptionForAI(item), false)
	if jx.Bool(result, "tags_classification_pending") || len(u.contentSafetyTags(result["tags"])) > 0 {
		return ""
	}
	return u.completePublicMediaEvidence(item)
}
