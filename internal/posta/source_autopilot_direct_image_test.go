package posta

import (
	"bytes"
	"image"
	"image/gif"
	"image/png"
	"testing"
	"time"

	"posta/internal/jx"
)

func directImageTestBytes(t *testing.T) []byte {
	t.Helper()
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0,0,16,16))); err != nil {t.Fatal(err)}
	return raw.Bytes()
}

func TestAutopilotDirectImageInputAndProof(t *testing.T) {
	at := time.Now().Unix()
	source := "telegram:marketing_digest"
	post := jx.M{"source_url":"https://t.me/marketing_digest","url":"https://t.me/marketing_digest/1",
		"posted_at":at,"image":"https://example.org/a.png","text":"caption"}
	if !autopilotDirectImageInput(source, post, at) {
		t.Fatal("safe single image was rejected")
	}
	for _, extra := range []jx.M{
		{"audio_declared":true}, {"video":"https://example.org/v.mp4"},
		{"media_incomplete":true}, {"text_incomplete":true},
		{"attachment_recovered":true}, {"fetched_via":"telegram_mtproto"},
		{"image":"https://example.org/a.png?token=private"},
		{"url":"https://t.me/another_digest/1"},
		{"images":[]string{"https://example.org/a.png","https://example.org/b.png"}},
		{"source_attachments":[]jx.M{{"kind":"photo","image":"https://example.org/b.png"}}},
	} {
		if autopilotDirectImageInput(source, jx.Merge(post,extra),at) {
			t.Fatalf("unsafe image input: %v",extra)
		}
	}
	hash := autopilotMediaDigest(directImageTestBytes(t))
	proof := jx.M{"direct_image_assessed":true,"media_evidence_complete":true}
	if autopilotDirectPostProof(source,post,proof,at) {t.Fatal("missing cache accepted")}
	post["repeat_file_hashes"]=[]string{hash}
	post["image_local"]="/media/"+MediaCacheName("autopilot:image:"+hash,"png")
	if !autopilotDirectPostProof(source,post,proof,at) {t.Fatal("complete direct proof rejected")}
	if autopilotDirectPostProof(source,post,jx.M{"media_evidence_complete":true},at) {t.Fatal("ordinary caption analysis accepted as direct image proof")}
	post["image_local"]="/media/"+MediaCacheName("other-content","png")
	if autopilotDirectPostProof(source,post,proof,at) {t.Fatal("unrelated cache accepted")}
}

func TestAutopilotDirectImageRequiresStaticDecodedBytes(t *testing.T) {
	raw := directImageTestBytes(t)
	if autopilotDirectImageExtension(raw)!="png" {t.Fatal("valid PNG rejected")}
	if autopilotDirectImageExtension(raw[:25])!="" {t.Fatal("truncated image accepted")}
	if autopilotDirectImageExtension(append(append([]byte(nil),raw...),[]byte("acTL")...))!="" {t.Fatal("animated PNG accepted")}
	var animated bytes.Buffer
	if err:=gif.Encode(&animated,image.NewRGBA(image.Rect(0,0,16,16)),nil);err!=nil{t.Fatal(err)}
	if autopilotDirectImageExtension(animated.Bytes())!="" {t.Fatal("GIF accepted as static image")}
}
