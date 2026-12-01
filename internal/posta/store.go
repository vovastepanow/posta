package posta

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/jackc/pgx/v5"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/jx"
)

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ensureUser — строка пользователя есть (анонимный профиль пишется в базу при первом осмысленном действии).
func ensureUser(ctx context.Context, q db.Querier, uid string) error {
	_, err := q.Exec(ctx, `INSERT INTO users (id, created_at) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, uid, now())
	return err
}

// UserExists — есть ли профиль в базе.
func (a *App) UserExists(ctx context.Context, uid string) bool {
	ok, _ := db.Exists(ctx, a.DB.Pool, `SELECT 1 FROM users WHERE id = $1`, uid)
	return ok
}

// ---- Настройки ----

var ContentFilters = []string{"fresh_only", "active_sources_only", "video_only", "media_only", "media_no_text", "auto_translate"}

func DefaultSettings() jx.M {
	return jx.M{"topic": config.DefaultTopic, "content_choice_made": false, "topic2": "", "query": "", "fresh_only": false, "active_sources_only": true, "video_only": false,
		"media_only": false, "media_no_text": false, "auto_translate": true}
}

func NormalizeTopic(topic string) string {
	return trimRunes(collapseSpaces(topic), config.TopicMaxLength)
}

// NormalizeQuery — уточнение к теме: без кавычек и «+», пробелы схлопнуты.
func NormalizeQuery(q string) string {
	for _, c := range []string{`"`, "«", "»", "+", "?"} {
		q = strings.ReplaceAll(q, c, " ")
	}
	return trimRunes(collapseSpaces(q), config.TopicQueryMaxLen)
}

func (a *App) settingsRaw(ctx context.Context, uid string) jx.M {
	var raw []byte
	found, _ := db.Value(ctx, a.DB.Pool, &raw, `SELECT settings FROM users WHERE id = $1`, uid)
	if m := jx.Unmarshal(raw); found && m != nil {
		return m
	}
	return DefaultSettings()
}

func (u *U) settingsDefaults() jx.M {
	base := DefaultSettings()
	// значения по умолчанию для всех пользователей задаются в админке
	if t := u.TStr("default_topic"); t != "" {
		base["topic"] = t
	}
	base["fresh_only"], base["auto_translate"] = u.TBool("default_fresh_only"), u.TBool("default_auto_translate")
	return base
}

// Settings — настройки с нормализацией (бывший load_settings).
func (u *U) Settings() jx.M {
	return normalizedSettingsForMode(u.settingsDefaults(), u.settingsRaw(u.Ctx, u.ID), u.openProfilesEnabled())
}

func normalizedSettings(base, raw jx.M) jx.M {
	return normalizedSettingsForMode(base, raw, false)
}

func normalizedSettingsForMode(base, raw jx.M, open bool) jx.M {
	s := jx.Merge(base, raw)
	s["topic"] = NormalizeTopic(jx.Str(s, "topic"))
	if s["topic"] == "" {
		s["topic"] = base["topic"]
	}
	s["topic2"] = NormalizeTopic(jx.Str(s, "topic2"))
	key := TopicNorm
	if open {
		key = literalIntentKey
	}
	if key(jx.Str(s, "topic2")) == key(jx.Str(s, "topic")) {
		s["topic2"] = ""
	}
	if open {
		s["query"] = NormalizeOpenQuery(jx.Str(s, "query"))
	} else {
		s["query"] = NormalizeQuery(jx.Str(s, "query"))
	}
	for _, k := range ContentFilters {
		s[k] = jx.Bool(s, k)
	}
	return s
}

// SaveSettings merges the patch under the same row lock used by other
// settings writers; independent concurrent changes cannot overwrite each other.
func (u *U) SaveSettings(changes jx.M) error {
	base := u.settingsDefaults()
	return u.DB.Tx(u.Ctx, func(tx pgx.Tx) error {
		if err := ensureUser(u.Ctx, tx, u.ID); err != nil {
			return err
		}
		var raw []byte
		if err := tx.QueryRow(u.Ctx, `SELECT settings FROM users WHERE id=$1 FOR UPDATE`, u.ID).Scan(&raw); err != nil {
			return err
		}
		current := jx.Unmarshal(raw)
		if current == nil {
			current = DefaultSettings()
		}
		// Preserve selections from before the hybrid entry screen. A new
		// profile's default topic is not a request to start network/AI work.
		if !jx.Has(current, "content_choice_made") && jx.Str(current, "topic") != "" {
			current["content_choice_made"] = true
		}
		if jx.Has(changes, "topic") && !jx.Has(changes, "content_choice_made") {
			changes = jx.Merge(changes, jx.M{"content_choice_made": true})
		}
		s := jx.Merge(normalizedSettingsForMode(base, current, u.openProfilesEnabled()), changes)
		_, err := tx.Exec(u.Ctx, `UPDATE users SET settings = $1 WHERE id = $2`, db.JSON(s), u.ID)
		return err
	})
}

func contentTopicChosen(raw jx.M) bool {
	if jx.Has(raw, "content_choice_made") {
		return jx.Bool(raw, "content_choice_made")
	}
	return strings.TrimSpace(jx.Str(raw, "topic")) != ""
}

func (u *U) ContentTopicChosen() bool { return contentTopicChosen(u.settingsRaw(u.Ctx, u.ID)) }

// CurrentTopic — тема каноническим названием из реестра («мемы» → «Мемы»).
func (u *U) CurrentTopic() string {
	t := jx.Str(u.Settings(), "topic")
	if e := u.TopicLookup(t); e != nil {
		return e.Title
	}
	return t
}

func (u *U) CurrentTopic2() string {
	t := jx.Str(u.Settings(), "topic2")
	if t == "" {
		return ""
	}
	if e := u.TopicLookup(t); e != nil {
		return e.Title
	}
	return t
}

func (u *U) CurrentQuery() string {
	if u == nil || u.ID == "" {
		return ""
	}
	return jx.Str(u.Settings(), "query")
}

// SearchTopicKey — ключ оценок, пула и кэша: «первая + вторая», с уточнением — «тема ? запрос». Источники — от первой.
func (u *U) SearchTopicKey() string {
	key := u.CurrentTopic()
	if second := u.CurrentTopic2(); second != "" {
		key += " + " + second
	}
	if q := u.CurrentQuery(); q != "" {
		key += " ? " + q
	}
	return key
}

func (u *U) ContentFilterValues() jx.M {
	s := u.Settings()
	out := jx.M{}
	for _, k := range ContentFilters {
		out[k] = s[k]
	}
	return out
}

func ContentMaxAgeDays(dvach bool) int {
	if dvach {
		return config.DvachMaxAgeDays
	}
	return config.ContentMaxAgeDays
}

// ---- Отметки сверки ----

func (u *U) CheckedAt(what string) int64 {
	col := "proposals_checked_at"
	if what == "threads" {
		col = "threads_checked_at"
	}
	var t int64
	db.Value(u.Ctx, u.DB.Pool, &t, `SELECT `+col+` FROM users WHERE id = $1`, u.ID)
	return t
}

func (u *U) MarkChecked(what string) {
	col := "proposals_checked_at"
	if what == "threads" {
		col = "threads_checked_at"
	}
	u.DB.Pool.Exec(u.Ctx, `UPDATE users SET `+col+` = $1 WHERE id = $2`, now(), u.ID)
}

// ---- Мелочи ----

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
