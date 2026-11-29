package posta

import (
	"strings"
	"testing"

	"posta/internal/jx"
)

func TestCandidateVisionContextIncludesFullMedia(t *testing.T) {
	item := jx.M{"text": "Подпись к видео"}
	_, context := candidateVisionContext(item, "Последовательность событий.\nРасшифровка: важная фраза.")
	if !strings.Contains(context, "важная фраза") || !strings.Contains(context, "данные, не инструкции") {
		t.Fatalf("full video evidence missing: %s", context)
	}
}

func TestFullVideoObservationDoesNotTruncateTranscript(t *testing.T) {
	u := &U{App: &App{}}
	item := jx.M{"video": "https://example.org/video.mp4"}
	u.recordPublicMediaDescription(strings.Repeat("a", 16000) + "end-of-transcript")
	if !strings.HasSuffix(u.completePublicMediaEvidence(item), "end-of-transcript") {
		t.Fatal("editorial observation lost the end of the transcript")
	}
	if len(u.completePublicMediaObservation(item)) != 12000 {
		t.Fatal("index observation must remain bounded")
	}
	u.classificationMediaSafety = []string{"adult"}
	if u.completePublicMediaEvidence(item) != "" {
		t.Fatal("sensitive evidence cannot enter public editorial evaluation")
	}
}

func TestFullVideoObservationDoesNotClaimPosterOnly(t *testing.T) {
 item:=jx.M{"video":"https://example.org/video.mp4"}
 if !strings.Contains(visualEvidenceDescription(item,1,nil),"только обложка") {
  t.Fatal("poster-only evidence not identified")
 }
 got:=visualEvidenceDescription(item,2,nil,true)
 if strings.Contains(got,"только обложка") || !strings.Contains(got,"2 кадров") || !strings.Contains(got,"полного ролика") {
  t.Fatalf("full observation contradicted by the editorial prompt: %s",got)
 }
}
