package posta

import (
	"strings"

	"posta/internal/jx"
)

// Audio-only posts and nonvisual attachments require a dedicated analysis
// path. They must never be treated as text or as the cover of an audio file.
func postHasStandaloneAudio(post jx.M) bool {
	return jx.Bool(post, "audio_declared") || strings.TrimSpace(jx.Str(post, "audio")) != "" || jx.Str(post, "audio_local") != "" ||
		jx.Str(post, "audio_url") != "" || len(jx.List(post, "audios")) > 0
}

// Return an ordered, exhaustive album (or nil for a single file/text).
// Some parsers supply only an images array for an image-only album.
// Never invent a missing member or silently drop a malformed attachment.
func completePostAlbum(post jx.M) ([]jx.M, bool) {
	if jx.Bool(post, "media_incomplete") || jx.Bool(post, "text_incomplete") ||
		jx.Bool(post, "video_unavailable") || jx.Bool(post, "attachment_inventory_incomplete") ||
		postHasStandaloneAudio(post) {
		return nil, false
	}
	raw := jx.Maps(post, "gallery")
	if len(jx.List(post, "gallery")) != len(raw) || len(raw) > 10 {
		return nil, false
	}
	var gallery []jx.M
	images := map[string]bool{}
	videos := map[string]bool{}
	videoCount := 0
	for _, file := range raw {
		image, video := jx.Str(file, "image"), jx.Str(file, "video")
		if (image == "" && video == "") || postHasStandaloneAudio(file) {
			return nil, false
		}
		gallery = append(gallery, jx.Copy(file))
		if image != "" {
			images[image] = true
		}
		if video != "" {
			videos[video] = true
			videoCount++
		}
	}
	// Single-file analysis reads the primary fields, not gallery members.
	// An adapter must not silently lose a file when it emits both forms.
	if len(raw) == 1 {
		image, video := jx.Str(raw[0], "image"), jx.Str(raw[0], "video")
		if video != "" {
			if video != jx.Str(post, "video") || (image != "" && image != ContentImageKey(post)) {
				return nil, false
			}
		} else if image != ContentImageKey(post) || PostItemHasVideo(post) {
			return nil, false
		}
	}
	// A bare image list is supported only if there are no unrepresented videos.
	if len(raw) <= 1 && !PostItemHasVideo(post) {
		var ordered []string
		seen := map[string]bool{}
		for _, image := range append([]string{ContentImageKey(post)}, jx.Strs(post, "images")...) {
			if image != "" && !seen[image] {
				ordered = append(ordered, image)
				seen[image] = true
			}
		}
		if len(ordered) > 10 {
			return nil, false
		}
		if len(ordered) > 1 {
			gallery = nil
			for _, image := range ordered {
				gallery = append(gallery, jx.M{"image": image})
				images[image] = true
			}
		}
	}
	if len(gallery) > 1 {
		for _, image := range append([]string{ContentImageKey(post)}, jx.Strs(post, "images")...) {
			if image != "" && !images[image] {
				return nil, false
			}
		}
		if video := jx.Str(post, "video"); video != "" && !videos[video] {
			return nil, false
		}
	} else {
		if PostItemHasVideo(post) {
			videoCount = 1
		}
		if len(jx.Strs(post, "images")) > 1 && PostItemHasVideo(post) {
			return nil, false
		}
	}
	if int(jx.Int(post, "expected_video_count")) > videoCount {
		return nil, false
	}
	inventory := jx.Maps(post, "source_attachments")
	if len(jx.List(post, "source_attachments")) != len(inventory) || len(inventory) > 10 {
		return nil, false
	}
	if len(inventory) != 0 && (len(inventory) > 1 || len(gallery) > 1) && len(inventory) != len(gallery) {
		return nil, false
	}
	for i, member := range inventory {
		kind := jx.Str(member, "kind")
		if kind != "photo" && kind != "video" {
			return nil, false
		}
		if len(gallery) > 1 {
			file := gallery[i]
			field := "image"
			if kind == "video" {
				field = "video"
			} else if jx.Str(file, "video") != "" {
				return nil, false
			}
			if jx.Str(member, field) == "" || jx.Str(member, field) != jx.Str(file, field) {
				return nil, false
			}
		} else if kind == "photo" {
			// A declared single photo must be the actual primary attachment,
			// not a cover, another photo or an unrelated playable video.
			if jx.Str(member, "image") == "" || jx.Str(member, "image") != ContentImageKey(post) || PostItemHasVideo(post) {
				return nil, false
			}
		} else if video := jx.Str(member, "video"); video != "" {
			if video != jx.Str(post, "video") {
				return nil, false
			}
		} else if page, via := jx.Str(member, "video_page"), jx.Str(member, "video_via"); page == "" || via == "" ||
			page != jx.Str(post, "video_page") || via != jx.Str(post, "video_via") || jx.Str(post, "video") != "" {
			return nil, false
		}
	}
	if len(gallery) <= 1 {
		return nil, true
	}
	return gallery, true
}

func postMediaInventoryComplete(post jx.M) bool {
	_, ok := completePostAlbum(post)
	return ok
}
