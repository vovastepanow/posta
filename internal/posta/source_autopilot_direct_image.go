package posta

import (
	"bytes"
	"context"
	"encoding/hex"
	"image"
	"path/filepath"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
)

// A conservative first independent media lane. A caption, thumbnail,
// unverified gallery, private download or animated image cannot qualify.
func autopilotDirectImageInput(source string, post jx.M, at int64) bool {
	date := jx.Int(post, "posted_at")
	if date <= 0 || date > at+300 || IsPostOutdated(date, at, 2) ||
		!autopilotPublicPostURL(jx.Str(post, "url"), false) ||
		!autopilotPostMatchesSource(source, post) ||
		!publicVisualSingleImage(post) || jx.Bool(post, "advertising") ||
		PostIsAdvertisement(post) || PostSearchIsAd(post) ||
		len(jx.List(post, "media")) > 0 || len(jx.Marshal(post)) > 16000 ||
		CandidatePostKey(post) == "" {
		return false
	}
	// A singleton attachment inventory must identify the exact image,
	// not merely assert that some photo exists.
	inventory := jx.Maps(post, "source_attachments")
	if len(inventory) > 0 && (len(inventory) != 1 || jx.Str(inventory[0], "kind") != "photo" ||
		jx.Str(inventory[0], "image") != ContentImageKey(post)) {
		return false
	}
	for _, member := range jx.Maps(post, "gallery") {
		if jx.Str(member, "image_local") != "" || jx.Str(member, "video_local") != "" {
			return false
		}
	}
	return true
}

// Only actual fully decoded static JPEG/PNG bytes qualify. In particular,
// animated GIF/WebP/APNG cannot be assessed from their first frame.
func autopilotDirectImageExtension(data []byte) string {
	if imgx.Validate(data) != nil {
		return ""
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") ||
		(format == "png" && bytes.Contains(data, []byte("acTL"))) {
		return ""
	}
	if _, err := imgx.Decode(data); err != nil {
		return ""
	}
	if format == "jpeg" {
		return "jpg"
	}
	return "png"
}

func autopilotDirectPostProof(source string, post, analysis jx.M, at int64) bool {
	if !PostItemHasMedia(post) {
		return len(autopilotSafePostHints(source, []jx.M{post}, at)) == 1
	}
	if !autopilotDirectImageInput(source, post, at) ||
		!jx.Bool(analysis, "direct_image_assessed") || !jx.Bool(analysis, "media_evidence_complete") {
		return false
	}
	hashes := jx.Strs(post, "repeat_file_hashes")
	if len(hashes) != 1 || len(hashes[0]) != 64 {
		return false
	}
	if _, err := hex.DecodeString(hashes[0]); err != nil {
		return false
	}
	name := filepath.Base(jx.Str(post, "image_local"))
	return name == MediaCacheName("autopilot:image:"+hashes[0], "jpg") ||
		name == MediaCacheName("autopilot:image:"+hashes[0], "png")
}

func (a *App) saveAutopilotDirectImageResult(ctx context.Context, job *autopilotJob, source string, input, analysis jx.M, image []byte) (bool, error) {
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind ||
		!autopilotDirectImageInput(source, input, time.Now().Unix()) {
		return false, nil
	}
	ext := autopilotDirectImageExtension(image)
	if ext == "" {
		return false, nil
	}
	hash := autopilotMediaDigest(image)
	name := MediaCacheName("autopilot:image:"+hash, ext)
	post := jx.Copy(input)
	// The original primary URL and inventory are unchanged. Cache metadata
	// is excluded from the canonical input revision by PostgreSQL.
	post["image_local"] = a.Cfg.MediaURL + "/" + name
	post["phash"] = ImagePhash(image)
	post["repeat_file_hashes"] = []string{hash}
	analysis = jx.Copy(analysis)
	analysis["direct_image_assessed"], analysis["media_evidence_complete"] = true, true
	u := a.User(ctx, "", nil)
	if !autopilotDirectPostEligible(u, source, job.Topic, post, analysis, time.Now().Unix()) {
		return false, nil
	}
	return a.persistAutopilotDirectResult(ctx, job, source, input, post, analysis, func() error {
		_, err := a.MediaWrite(name, image)
		return err
	})
}
