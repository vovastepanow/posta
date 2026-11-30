package posta

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/jx"
)

// ---- История оценок ----

type History map[string][]jx.M

func EmptyHistory() History {
	h := History{}
	for _, c := range config.HistoryCollections {
		h[c] = []jx.M{}
	}
	return h
}

// All — записи всех коллекций подряд.
func (h History) All() []jx.M {
	var out []jx.M
	for _, c := range config.HistoryCollections {
		out = append(out, h[c]...)
	}
	return out
}

func (a *App) historyLoadChecked(ctx context.Context, q db.Querier, uid string) (History, error) {
	h := EmptyHistory()
	rows, err := q.Query(ctx, `SELECT collection, data FROM history_items WHERE user_id = $1 ORDER BY collection, position,id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var coll string
		var raw []byte
		if err := rows.Scan(&coll, &raw); err != nil {
			return nil, err
		}
		m := jx.Unmarshal(raw)
		if m == nil {
			return nil, fmt.Errorf("invalid history record")
		}
		if !contains(config.HistoryCollections, coll) {
			return nil, fmt.Errorf("unknown history collection %q", coll)
		}
		h[coll] = append(h[coll], m)
	}
	return h, rows.Err()
}

func (a *App) historyLoad(ctx context.Context, q db.Querier, uid string) History {
	h, err := a.historyLoadChecked(ctx, q, uid)
	if err != nil {
		return EmptyHistory()
	}
	return h
}

func (u *U) History() History { return u.historyLoad(u.Ctx, u.DB.Pool, u.ID) }

func (a *App) HistoryOf(ctx context.Context, uid string) History {
	return a.historyLoad(ctx, a.DB.Pool, uid)
}

// HistoryUpdate — заменить историю целиком (fn возвращает nil — не менять).
func (u *U) HistoryUpdate(fn func(h History) History) (History, error) {
	return u.App.historyUpdate(u.Ctx, u.ID, fn)
}

func (a *App) historyUpdate(ctx context.Context, uid string, fn func(h History) History) (History, error) {
	return a.historyUpdateTx(ctx, uid, func(_ pgx.Tx, h History) (History, error) {
		return fn(h), nil
	})
}

func (a *App) historyUpdateTx(ctx context.Context, uid string, fn func(pgx.Tx, History) (History, error)) (History, error) {
	lock := a.userLock(uid)
	lock.Lock()
	defer lock.Unlock()
	var result History
	err := a.DB.Tx(ctx, func(tx pgx.Tx) error {
		if err := ensureUser(ctx, tx, uid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "posta:content:"+uid); err != nil {
			return err
		}
		cur, stored, snapshot, err := historyLoadForUpdate(ctx, tx, uid)
		if err != nil {
			return err
		}
		next, err := fn(tx, cur)
		if err != nil {
			return err
		}
		if next == nil {
			result = cur
			return nil
		}
		if err := syncRepeatRecords(ctx, tx, uid, decodeRepeatSnapshot(snapshot), next.All(), true); err != nil {
			return err
		}
		result = next
		return historyWriteChanges(ctx, tx, uid, stored, next)
	})
	return result, err
}

type storedHistoryKey struct {
	collection, data, image string
	hidden                  bool
}

func historyLoadForUpdate(ctx context.Context, tx pgx.Tx, uid string) (History, map[storedHistoryKey][]storedPoolRow, []string, error) {
	h := EmptyHistory()
	stored := map[storedHistoryKey][]storedPoolRow{}
	byCollection := map[string][]string{}
	rows, err := tx.Query(ctx, `SELECT id, collection, position, image_key, proposal_hidden, data FROM history_items WHERE user_id=$1 ORDER BY collection,position,id FOR UPDATE`, uid)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r storedPoolRow
		var key storedHistoryKey
		var raw []byte
		if err := rows.Scan(&r.id, &key.collection, &r.position, &key.image, &key.hidden, &raw); err != nil {
			return nil, nil, nil, err
		}
		item := jx.Unmarshal(raw)
		if item == nil || !contains(config.HistoryCollections, key.collection) {
			return nil, nil, nil, fmt.Errorf("invalid history record in collection %q", key.collection)
		}
		key.data = string(jx.Marshal(item))
		byCollection[key.collection] = append(byCollection[key.collection], key.data)
		stored[key] = append(stored[key], r)
		h[key.collection] = append(h[key.collection], item)
	}
	var snapshot []string
	for _, coll := range config.HistoryCollections {
		snapshot = append(snapshot, byCollection[coll]...)
	}
	return h, stored, snapshot, rows.Err()
}

func historyWriteChanges(ctx context.Context, tx pgx.Tx, uid string, stored map[storedHistoryKey][]storedPoolRow, next History) error {
	delta := storedRowDelta[storedHistoryKey]{stored: stored}
	for _, coll := range config.HistoryCollections {
		for i, item := range next[coll] {
			key := storedHistoryKey{collection: coll, data: string(jx.Marshal(item)), image: ContentImageKey(item), hidden: jx.Bool(item, "proposal_hidden")}
			if !delta.keep(key, i) {
				delta.inserted = append(delta.inserted, []any{uid, coll, i, key.image, key.hidden, []byte(key.data)})
			}
		}
	}
	return delta.write(ctx, tx, uid, "history_items", []string{"user_id", "collection", "position", "image_key", "proposal_hidden", "data"})
}

// HistoryAppend — одна запись в историю (голос). Картинка уже есть в истории — остаётся только последняя оценка.
func (u *U) HistoryAppend(collection string, record jx.M) error {
	lock := u.userLock(u.ID)
	lock.Lock()
	defer lock.Unlock()
	err := u.DB.Tx(u.Ctx, func(tx pgx.Tx) error {
		if err := ensureUser(u.Ctx, tx, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(u.Ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "posta:content:"+u.ID); err != nil {
			return err
		}
		return u.historyAppendTx(tx, collection, record)
	})
	if err == nil {
		u.historyVoteCommitted(collection, record)
	}
	return err
}

// historyAppendTx requires the caller to hold the per-user content lock.
// Pool transitions and history writes can therefore share one transaction.
func (u *U) historyAppendTx(tx pgx.Tx, collection string, record jx.M) error {
	record["repeat_action_at"] = now()
	if err := rememberRepeat(u.Ctx, tx, u.ID, record, now()); err != nil {
		return err
	}
	var pos int
	if err := tx.QueryRow(u.Ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM history_items WHERE user_id = $1 AND collection = $2`, u.ID, collection).Scan(&pos); err != nil {
		return err
	}
	key := ContentImageKey(record)
	identity := ContentItemKey(record)
	if identity != "" {
		// For videos and text, the stable record key may differ from the
		// indexed thumbnail. For photos, narrow the candidate set first.
		rows, err := tx.Query(u.Ctx, `SELECT id,data FROM history_items WHERE user_id=$1 AND (image_key=$2 OR $3)`, u.ID, key, key == "" || identity != key)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			if ContentItemKey(jx.Unmarshal(raw)) == identity {
				ids = append(ids, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) > 0 {
			if _, err := tx.Exec(u.Ctx, `DELETE FROM history_items WHERE user_id=$1 AND id=ANY($2::bigint[])`, u.ID, ids); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(u.Ctx, `INSERT INTO history_items (user_id, collection, position, image_key, proposal_hidden, data) VALUES ($1, $2, $3, $4, $5, $6)`,
		u.ID, collection, pos, key, jx.Bool(record, "proposal_hidden"), db.JSON(record))
	return err
}

func (u *U) historyVoteCommitted(collection string, record jx.M) {
	if collection == "liked" || collection == "disliked" || collection == "undecided" || (collection == "complaints" && jx.Str(record, "complaint_reason") == "match_error") {
		u.SourceQualityUpdate(u.Ctx, record)
	}
}

// VotePool atomically moves a rated item from the pool into history.
// A nil item means that another request already removed the item.
func (u *U) VotePool(key, vote string, reason any) (before, after []jx.M, item, record jx.M, err error) {
	collection, known := config.ContentVoteCollections[vote]
	if key == "" || (!known && vote != "postpone") {
		return nil, nil, nil, nil, fmt.Errorf("invalid pool vote")
	}
	after, err = u.poolUpdate(func(tx pgx.Tx, pool []jx.M) ([]jx.M, error) {
		before = append([]jx.M(nil), pool...)
		item = PoolFindItem(pool, key)
		if item == nil {
			return nil, nil
		}
		next := u.ApplyVote(pool, key, vote, reason, func(r jx.M, _ string) {
			record = r
		})
		if record != nil {
			// Preserve explicit feedback separately from publication bookkeeping.
			record["preference_vote"] = vote
			if err := u.historyAppendTx(tx, collection, record); err != nil {
				return nil, err
			}
		}
		return next, nil
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if record != nil && !u.App.GuestProfile(u.Ctx, u.ID) {
		u.historyVoteCommitted(collection, record)
	}
	return before, after, item, record, nil
}

// AllUsersPoolItems — записи пулов и историй всех пользователей: их медиа нельзя удалять при уборке кэша.
func (a *App) AllUsersPoolItems(ctx context.Context) []jx.M {
	// A nil result means the snapshot could not be read, not an empty database.
	// One statement also gives a consistent snapshot while a vote moves a post.
	rows, err := a.DB.Pool.Query(ctx, `SELECT data FROM pool_items UNION ALL SELECT data FROM history_items`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []jx.M{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil
		}
		item := jx.Unmarshal(raw)
		if item == nil {
			return nil
		}
		out = append(out, item)
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}
