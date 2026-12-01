package posta

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"runtime/debug"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
	"posta/internal/llm"
)

type openPilotCase struct {
	ID, Topic, URL, Text, Reference, Note string
	Want                                  *bool
}

type openPilotRow struct {
	ID         string `json:"id"`
	Topic      string `json:"topic"`
	TextHash   string `json:"text_sha256"`
	Expected   *bool  `json:"expected"`
	Accepted   *bool  `json:"accepted"`
	TopicMatch *bool  `json:"topic_match"`
	Relevance  *int64 `json:"relevance"`
	Model      string `json:"model,omitempty"`
	Outcome    string `json:"outcome"`
}

type openPilotMetrics struct {
	Total, Labeled, Judged, TP, FP, TN, FN                            int
	UnknownPositive, UnknownNegative, Unlabeled                       int
	Coverage, Precision, Recall, F1, Accuracy, RecallIncludingUnknown *float64
}

func openPilotRatio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// A provider failure is not a negative verdict. Conditional recall is
// separately reported from conservative recall over all known positives.
func scoreOpenPilot(rows []openPilotRow) (openPilotMetrics, error) {
	m := openPilotMetrics{Total: len(rows)}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.ID == "" || seen[r.ID] {
			return m, errors.New("missing or duplicate case ID")
		}
		seen[r.ID] = true
		if r.Expected == nil {
			m.Unlabeled++
			continue
		}
		m.Labeled++
		if r.Accepted == nil {
			if *r.Expected {
				m.UnknownPositive++
			} else {
				m.UnknownNegative++
			}
			continue
		}
		m.Judged++
		switch {
		case *r.Expected && *r.Accepted:
			m.TP++
		case !*r.Expected && *r.Accepted:
			m.FP++
		case !*r.Expected && !*r.Accepted:
			m.TN++
		default:
			m.FN++
		}
	}
	m.Coverage = openPilotRatio(m.Judged, m.Labeled)
	m.Precision = openPilotRatio(m.TP, m.TP+m.FP)
	m.Recall = openPilotRatio(m.TP, m.TP+m.FN)
	m.F1 = openPilotRatio(2*m.TP, 2*m.TP+m.FP+m.FN)
	m.Accuracy = openPilotRatio(m.TP+m.TN, m.Judged)
	m.RecallIncludingUnknown = openPilotRatio(m.TP, m.TP+m.FN+m.UnknownPositive)
	return m, nil
}

type openImagePilotCase struct {
	ID, Topic, URL, Image, Caption, Note, Reference string
	Want                                            *bool
}

type openImagePilotRow struct {
	openPilotRow
	ImageHash   string   `json:"image_sha256"`
	Safety      []string `json:"safety,omitempty"`
	Advertising *bool    `json:"advertising"`
}

func auditSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Embed only the reviewed public cases, never the entire testdata directory.
//
//go:embed testdata/open_editorial_text_pilot.json testdata/open_editorial_image_pilot.json testdata/real_posts/rejected-0.jpg testdata/real_posts/rejected-16.jpg testdata/real_posts/rejected-22.jpg testdata/real_posts/rejected-34.jpg testdata/real_posts/rejected-35.jpg
var openEditorialFixtures embed.FS

const (
	openEditorialAuditKey       = "admin:open_editorial_audit:v1"
	openEditorialAuditTimeout   = 6 * time.Minute
	openEditorialAuditCooldown  = time.Hour
	openEditorialAuditRetention = 7 * 24 * time.Hour
	openEditorialTextLimit      = 12
	openEditorialImageLimit     = 10
)

type openEditorialAuditReport struct {
	Schema            int                         `json:"schema"`
	RunID             string                      `json:"run_id"`
	Status            string                      `json:"status"`
	Revision          string                      `json:"server_revision"`
	Started           int64                       `json:"started_at"`
	Finished          int64                       `json:"finished_at,omitempty"`
	RetryAt           int64                       `json:"retry_at,omitempty"`
	Policy            int                         `json:"policy_version"`
	AttemptedCalls    int                         `json:"attempted_calls"`
	MaxCalls          int                         `json:"max_calls"`
	TextStatus        string                      `json:"text_status"`
	ImageStatus       string                      `json:"image_status"`
	RetrievalStatus   string                      `json:"retrieval_status"`
	RetrievalRows     []openEditorialRetrievalRow `json:"retrieval_rows,omitempty"`
	TextRows          []openPilotRow              `json:"text_rows"`
	ImageRows         []openImagePilotRow         `json:"image_rows"`
	TextMetrics       openPilotMetrics            `json:"text_metrics"`
	ImageMetrics      openPilotMetrics            `json:"image_metrics"`
	TextTopicMetrics  openPilotMetrics            `json:"text_topic_match_metrics"`
	ImageTopicMetrics openPilotMetrics            `json:"image_topic_match_metrics"`
}

func openEditorialAuditFixtures() ([]openPilotCase, []openImagePilotCase, map[string][]byte, error) {
	var texts []openPilotCase
	var images []openImagePilotCase
	for path, dst := range map[string]any{
		"testdata/open_editorial_text_pilot.json":  &texts,
		"testdata/open_editorial_image_pilot.json": &images,
	} {
		raw, err := openEditorialFixtures.ReadFile(path)
		if err != nil {
			return nil, nil, nil, err
		}
		if err = json.Unmarshal(raw, dst); err != nil {
			return nil, nil, nil, err
		}
	}
	// Fail closed if a future fixture edit introduces a nonpublic reference.
	seen := map[string]bool{}
	check := func(id, topic, url string, want *bool) bool {
		if id == "" || seen[id] || topic == "" || want == nil || !autopilotPublicPostURL(url, false) {
			return false
		}
		seen[id] = true
		return true
	}
	for _, c := range texts {
		if !check(c.ID, c.Topic, c.URL, c.Want) || c.Text == "" || runeLen(c.Text) > 6000 {
			return nil, nil, nil, errors.New("invalid embedded text audit case")
		}
	}
	data := map[string][]byte{}
	for _, c := range images {
		if !check(c.ID, c.Topic, c.URL, c.Want) {
			return nil, nil, nil, errors.New("invalid embedded image audit case")
		}
		if data[c.Image] == nil {
			raw, err := openEditorialFixtures.ReadFile(c.Image)
			if err != nil || imgx.ValidateStatic(raw) != nil {
				return nil, nil, nil, errors.New("invalid embedded public image")
			}
			data[c.Image] = raw
		}
	}
	if len(texts) != 24 || len(images) != 10 || len(data) != 5 {
		return nil, nil, nil, errors.New("unexpected editorial audit fixture count")
	}
	return texts, images, data, nil
}

func newOpenEditorialAuditReport(texts []openPilotCase, images []openImagePilotCase, data map[string][]byte, at int64) openEditorialAuditReport {
	r := openEditorialAuditReport{Schema: 1, RunID: randHex(16), Status: "running", Revision: "unknown", Started: at,
		RetryAt: at + int64(openEditorialAuditCooldown/time.Second), Policy: TopicProfileVersion, MaxCalls: openEditorialTextLimit + openEditorialImageLimit,
		TextStatus: "not_attempted", ImageStatus: "not_attempted", RetrievalStatus: "not_attempted"}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				r.Revision = s.Value[:7]
				break
			}
		}
	}
	for _, c := range texts {
		r.TextRows = append(r.TextRows, openPilotRow{ID: c.ID, Topic: c.Topic, TextHash: auditSHA256(c.Text), Expected: c.Want, Outcome: "not_attempted"})
	}
	for _, c := range images {
		r.ImageRows = append(r.ImageRows, openImagePilotRow{openPilotRow: openPilotRow{ID: c.ID, Topic: c.Topic, TextHash: auditSHA256(c.Caption), Expected: c.Want, Outcome: "not_attempted"}, ImageHash: autopilotMediaDigest(data[c.Image])})
	}
	r.score()
	return r
}

func (r *openEditorialAuditReport) score() {
	r.TextMetrics, _ = scoreOpenPilot(r.TextRows)
	var imageRows, textTopics, imageTopics []openPilotRow
	for _, row := range r.TextRows {
		row.Accepted = row.TopicMatch
		textTopics = append(textTopics, row)
	}
	for _, row := range r.ImageRows {
		imageRows = append(imageRows, row.openPilotRow)
		v := row.openPilotRow
		v.Accepted = v.TopicMatch
		imageTopics = append(imageTopics, v)
	}
	r.ImageMetrics, _ = scoreOpenPilot(imageRows)
	r.TextTopicMetrics, _ = scoreOpenPilot(textTopics)
	r.ImageTopicMetrics, _ = scoreOpenPilot(imageTopics)
}

// Gate the actual provider attempt, including router fallbacks, rather than
// estimating the number of calls from the number of posts. The real router
// still reserves every free attempt in the existing persistent daily ledger.
func openEditorialAuditGate(attempts *int, limit int) func(context.Context, llm.Target) error {
	return func(ctx context.Context, target llm.Target) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if target.Empty() || target.Provider != "openrouter" || !target.Free() {
			return errors.New("editorial audit permits only free OpenRouter targets")
		}
		if *attempts >= limit {
			return errors.New("editorial audit attempt limit")
		}
		*attempts = *attempts + 1
		return nil
	}
}

func openEditorialFreeRole(router *llm.Router, role llm.Role) bool {
	if router == nil || router.OpenRouter == nil || !router.OpenRouter.Configured() {
		return false
	}
	rc := router.Settings().Roles[role]
	for _, t := range []llm.Target{rc.Primary, rc.Fallback} {
		if !t.Empty() && t.Provider == "openrouter" && t.Free() {
			return true
		}
	}
	return false
}

// Only the fixed public data are evaluated. There is no pool admission,
// source-state update, history access or verdict cache write.
func runOpenEditorialText(u *U, cases []openPilotCase, rows []openPilotRow, stop func() bool, progress func()) string {
	for off := 0; off < len(cases); {
		if stop() || u.Ctx.Err() != nil {
			return "budget_or_time_limit"
		}
		end := off + 1
		for end < len(cases) && cases[end].Topic == cases[off].Topic && end-off < 6 {
			end++
		}
		texts := make([]string, end-off)
		for i, c := range cases[off:end] {
			texts[i] = c.Text
		}
		got, err := u.AnalyzeTextBatch(texts, cases[off].Topic, EmptyHistory())
		if err != nil {
			for i := off; i < end; i++ {
				rows[i].Outcome = "model_unavailable"
			}
			progress()
			return "model_unavailable"
		}
		for i, c := range cases[off:end] {
			row := &rows[off+i]
			row.Outcome = "invalid_or_unverified_evidence"
			if i >= len(got) || got[i] == nil || !collectorTextEvidenceValid(got[i], c.Text) {
				continue
			}
			v := got[i]
			match, ok := v["topic_match"].(bool)
			if !ok {
				continue
			}
			score := jx.Int(v, "relevance")
			item := jx.M{"url": c.URL, "text": c.Text, "text_post": true}
			accepted := len(contentSafetyLabels(v["tags"])) == 0 && u.contentAdmissionReason(v, item, c.Topic, c.Text) == ""
			row.TopicMatch, row.Relevance, row.Accepted = &match, &score, &accepted
			row.Model = jx.Str(v, "model")
			row.Outcome = "rejected"
			if accepted {
				row.Outcome = "accepted"
			}
		}
		progress()
		off = end
	}
	return "completed"
}

func runOpenEditorialImages(u *U, cases []openImagePilotCase, data map[string][]byte, rows []openImagePilotRow, stop func() bool, progress func()) string {
	for i, c := range cases {
		if stop() || u.Ctx.Err() != nil {
			return "budget_or_time_limit"
		}
		row := &rows[i]
		item := jx.M{"url": c.URL, "image": c.Image, "text": c.Caption, "text_post": false}
		v, _, err := u.analyzeCandidateVision([][]byte{data[c.Image]}, item, EmptyHistory(), c.Topic, nil)
		if err != nil {
			row.Outcome = "model_or_response_unavailable"
			progress()
			return "model_or_response_unavailable"
		}
		row.Outcome = "invalid_or_unverified_evidence"
		if v != nil && !jx.Bool(v, "tags_classification_pending") && jx.Str(v, "model") != "" && validModelPercent(v["relevance"]) {
			match, matchOK := v["topic_match"].(bool)
			ad, adOK := v["advertising"].(bool)
			if matchOK && adOK {
				score := jx.Int(v, "relevance")
				row.TopicMatch, row.Relevance, row.Advertising = &match, &score, &ad
				row.Model = jx.Str(v, "model")
				row.Safety = contentSafetyLabels(v["tags"])
				accepted := len(row.Safety) == 0 && u.contentAdmissionReason(v, item, c.Topic, AnalysisText(item)) == ""
				row.Accepted = &accepted
				row.Outcome = "rejected"
				if accepted {
					row.Outcome = "accepted"
				}
			}
		}
		progress()
	}
	return "completed"
}

func (a *App) OpenEditorialAuditStatus(ctx context.Context) openEditorialAuditReport {
	var report openEditorialAuditReport
	if !a.KVGet(ctx, openEditorialAuditKey, &report) {
		return openEditorialAuditReport{Schema: 1, Status: "idle", MaxCalls: openEditorialTextLimit + openEditorialImageLimit}
	}
	if report.Status == "running" && now()-report.Started > int64((openEditorialAuditTimeout+30*time.Second)/time.Second) {
		report.Status = "interrupted"
	}
	return report
}

// Atomic cross-process claim and cooldown. A server restart cannot
// accidentally trigger another provider run. No automatic startup job.
func (a *App) claimOpenEditorialAudit(ctx context.Context, r openEditorialAuditReport) (bool, error) {
	tag, err := a.DB.Pool.Exec(ctx, `INSERT INTO kv(key,value,expires_at,updated_at)
		VALUES($1,$2,$3,now()) ON CONFLICT(key) DO UPDATE
		SET value=EXCLUDED.value,expires_at=EXCLUDED.expires_at,updated_at=now()
		WHERE kv.expires_at>0 AND (kv.expires_at<=$4 OR (kv.value->>'retry_at')::bigint<=$4)`, openEditorialAuditKey, jx.Marshal(r), r.Started+int64(openEditorialAuditRetention/time.Second), r.Started)
	return err == nil && tag.RowsAffected() == 1, err
}

func (a *App) saveOpenEditorialAudit(ctx context.Context, r openEditorialAuditReport) error {
	_, err := a.DB.Pool.Exec(ctx, `UPDATE kv SET value=$2,updated_at=now()
		WHERE key=$1 AND value->>'run_id'=$3`, openEditorialAuditKey, jx.Marshal(r), r.RunID)
	return err
}

func (a *App) StartOpenEditorialAudit(ctx context.Context) (openEditorialAuditReport, error) {
	if a.DB == nil || a.ctx == nil || a.ctx.Err() != nil {
		return openEditorialAuditReport{}, Bad("Диагностика недоступна на сервере.")
	}
	// The read-only retrieval baseline does not need a model. Never allow
	// an inference route without the existing persistent free-quota gate.
	modelReady := a.LLM != nil && a.LLM.ReserveFree != nil
	texts, images, data, err := openEditorialAuditFixtures()
	if err != nil {
		return openEditorialAuditReport{}, err
	}
	report := newOpenEditorialAuditReport(texts, images, data, now())
	claimed, err := a.claimOpenEditorialAudit(ctx, report)
	if err != nil {
		return openEditorialAuditReport{}, err
	}
	if !claimed {
		return a.OpenEditorialAuditStatus(ctx), nil
	}
	// Copy the response before the worker mutates its own slices.
	initial := report
	initial.TextRows = append([]openPilotRow(nil), report.TextRows...)
	initial.ImageRows = append([]openImagePilotRow(nil), report.ImageRows...)
	a.Go("open-editorial-audit", func(parent context.Context) {
		runCtx, cancel := context.WithTimeout(parent, openEditorialAuditTimeout)
		defer cancel()
		textCalls, imageCalls, planCalls := 0, 0, 0
		persist := func() {
			report.AttemptedCalls = textCalls + imageCalls + planCalls
			report.score()
			saveCtx, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
			defer stop()
			_ = a.saveOpenEditorialAudit(saveCtx, report)
		}
		defer func() {
			if report.Status == "running" {
				report.Status = "interrupted"
			}
			report.Finished = now()
			persist()
		}()
		// Record all deterministic baselines before a slow provider can
		// consume the audit deadline. No AI or inventory writes here.
		report.RetrievalStatus = runOpenEditorialRetrieval(a.User(runCtx, "", nil), texts, func() bool { return true }, func(rows []openEditorialRetrievalRow) {
			report.RetrievalRows = rows
			persist()
		})
		if modelReady && openEditorialFreeRole(a.LLM, llm.RoleText) {
			report.TextStatus = "running"
			u := a.User(llm.WithCallGate(llm.WithFreeOnly(runCtx), openEditorialAuditGate(&textCalls, openEditorialTextLimit)), "", nil)
			report.TextStatus = runOpenEditorialText(u, texts, report.TextRows, func() bool { return textCalls >= openEditorialTextLimit }, persist)
		} else {
			report.TextStatus = "free_route_unavailable"
		}
		persist()
		if runCtx.Err() == nil && modelReady && openEditorialFreeRole(a.LLM, llm.RoleAnalysis) {
			report.ImageStatus = "running"
			u := a.User(llm.WithCallGate(llm.WithFreeOnly(runCtx), openEditorialAuditGate(&imageCalls, openEditorialImageLimit)), "", nil)
			report.ImageStatus = runOpenEditorialImages(u, images, data, report.ImageRows, func() bool { return imageCalls >= openEditorialImageLimit }, persist)
		} else {
			report.ImageStatus = "free_route_or_time_unavailable"
		}
		// Retrieval planning is secondary. It may use only the remaining
		// slots in the existing total cap, never an extra paid request.
		remaining := min(4, report.MaxCalls-textCalls-imageCalls)
		if runCtx.Err() != nil || remaining <= 0 {
			report.RetrievalStatus = "budget_or_time_limit"
		} else if !modelReady || !openEditorialFreeRole(a.LLM, llm.RoleSmart) {
			report.RetrievalStatus = "free_route_unavailable"
		} else {
			report.RetrievalStatus = "running"
			u := a.User(llm.WithCallGate(llm.WithFreeOnly(runCtx), openEditorialAuditGate(&planCalls, remaining)), "", nil)
			report.RetrievalStatus = runOpenEditorialRetrieval(u, texts, func() bool { return planCalls >= remaining }, func(rows []openEditorialRetrievalRow) {
				// If a repeated baseline fails under the deadline, retain
				// the earlier immutable baseline rather than losing it.
				for i := range rows {
					if rows[i].Literal == nil && i < len(report.RetrievalRows) && report.RetrievalRows[i].Query == rows[i].Query {
						rows[i].Literal = report.RetrievalRows[i].Literal
					}
					if rows[i].Fallback == nil && i < len(report.RetrievalRows) && report.RetrievalRows[i].Query == rows[i].Query {
						rows[i].Fallback = report.RetrievalRows[i].Fallback
					}
				}
				report.RetrievalRows = rows
				persist()
			})
		}
		report.score()
		report.Status = "completed"
		if report.TextStatus != "completed" || report.ImageStatus != "completed" ||
			report.TextMetrics.Judged != report.TextMetrics.Labeled || report.ImageMetrics.Judged != report.ImageMetrics.Labeled || report.RetrievalStatus != "completed" {
			report.Status = "partial"
		}
	})
	return initial, nil
}
