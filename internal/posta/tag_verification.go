package posta

import (
	"fmt"
	"regexp"
	"strings"

	"posta/internal/jx"
)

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

// A completed editorial verdict carries only independent safety flags.
// There is no second thematic-classification model call.
func (u *U) applyContentClassification(result jx.M, description, caption string, private bool) {
	finishOpenContentLabels(result, contentSafetyLabels(result["tags"]))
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
	if len(ContentGallery(item)) > 1 {
		return u.completeAlbumVideoEditorialEvidence(item, topic)
	}
	tags, unsafe := u.describePublicVideoFile(localVideo, PostCaptionForAI(item), true)
	if unsafe || tags == nil {
		return ""
	}
	return u.completePublicMediaEvidence(item)
}

// All video observations in an album refer to the exact local files from
// which the editorial frames were extracted. Photo evidence is supplied
// jointly in the final visual call rather than fetched a second time.
func (u *U) completeAlbumVideoEditorialEvidence(item jx.M, topic string) string {
	if u.analysisPrivate(topic, item) || sourceReviewSensitive(item) || u.publicContentExcluded(item) ||
		!postMediaInventoryComplete(item) {
		return ""
	}
	var observations []string
	for i, file := range ContentGallery(item) {
		if jx.Str(file, "video") == "" {
			continue
		}
		local := u.MediaExisting(jx.Str(file, "video_local"))
		if local == "" {
			return ""
		}
		u.publicMediaDescriptions = nil
		u.classificationErr = nil
		tags, unsafe := u.describePublicVideoFile(u.MediaPath(local), PostCaptionForAI(item), true)
		if unsafe || tags == nil || len(u.publicMediaDescriptions) != 1 {
			return ""
		}
		observations = append(observations, fmt.Sprintf("Вложение %d (видео): %s", i+1, u.publicMediaDescriptions[0]))
	}
	evidence := strings.Join(observations, "\n")
	if len(evidence) > 60000 {
		return ""
	}
	return evidence
}
