package posta

import (
	"github.com/jackc/pgx/v5"

	"posta/internal/config"
	"posta/internal/jx"
)

// ContentMarkPosted — публикация или постановка в очередь = лайк: запись уходит в «liked» и скрыта из «Предложки».
// "liked" — отметили сейчас, "already" — раньше, "" — такой записи нет.
func (u *U) ContentMarkPosted(key string) string {
	if key == "" {
		return ""
	}
	var poolItem, record jx.M
	_, err := u.poolUpdate(func(tx pgx.Tx, pool []jx.M) ([]jx.M, error) {
		poolItem = PoolFindItem(pool, key)
		if poolItem == nil {
			return nil, nil
		}
		record = jx.Merge(u.ContentHistoryRecord(poolItem, nil), jx.M{"proposal_hidden": true, "published_at": now(), "preference_vote": "publication"})
		if err := u.historyAppendTx(tx, "liked", record); err != nil {
			return nil, err
		}
		return PoolWithoutImage(pool, key), nil
	})
	if err != nil {
		u.Log("Не удалось отметить опубликованный пост: %v", err)
		return ""
	}
	if poolItem != nil {
		u.historyVoteCommitted("liked", record)
		return "liked"
	}
	marked := ""
	_, err = u.HistoryUpdate(func(h History) History {
		canonical := historyCanonicalKey(h, key)
		if canonical == "" {
			return nil
		}
		for _, collection := range config.HistoryCollections {
			for i, r := range h[collection] {
				if ContentItemKey(r) != canonical {
					continue
				}
				at := now()
				if collection == "liked" {
					marked = "liked"
					if jx.Bool(r, "published_at") {
						marked = "already"
					}
					h[collection][i] = jx.Merge(r, jx.M{"proposal_hidden": true, "published_at": at, "repeat_action_at": at})
				} else {
					h[collection] = append(h[collection][:i], h[collection][i+1:]...)
					record = jx.Merge(r, jx.M{"proposal_hidden": true, "published_at": at, "repeat_action_at": at})
					if jx.Str(record, "preference_vote") == "" {
						// Legacy explicit dislikes must not turn into likes just
						// because the post entered the calendar.
						if collection == "disliked" {
							record["preference_vote"] = "dislike"
						} else {
							record["preference_vote"] = "publication"
						}
					}
					h["liked"] = append(h["liked"], record)
					marked = "liked"
				}
				return h
			}
		}
		return nil
	})
	if err != nil {
		u.Log("Не удалось обновить историю публикации: %v", err)
		return ""
	}
	if marked != "" && record != nil {
		u.historyVoteCommitted("liked", record)
	}
	return marked
}

func ContentMarkInLiked(h History, key string, at int64) History {
	changed := false
	for i, r := range h["liked"] {
		if ContentItemKey(r) != key || jx.Bool(r, "published_at") {
			continue
		}
		h["liked"][i] = jx.Merge(r, jx.M{"proposal_hidden": true, "published_at": at})
		changed = true
	}
	if changed {
		return h
	}
	return nil
}

// ContentUnmarkPosted — пост снят из очереди до выхода: запись возвращается в «Предложку» (лайк остаётся).
func (u *U) ContentUnmarkPosted(key string) bool {
	if key == "" {
		return false
	}
	done := false
	_, err := u.historyUpdateTx(u.Ctx, u.ID, func(tx pgx.Tx, h History) (History, error) {
		canonical := historyCanonicalKey(h, key)
		if canonical == "" {
			return nil, nil
		}
		// The queue and publisher use this same owner lock. A concurrent
		// finalization or schedule cannot slip between the check and restore.
		var locked int
		if err := tx.QueryRow(u.Ctx, `SELECT 1 FROM users WHERE id=$1 FOR NO KEY UPDATE`, u.ID).Scan(&locked); err != nil {
			return nil, err
		}
		var used bool
		if err := tx.QueryRow(u.Ctx, `SELECT EXISTS(SELECT 1 FROM outbox WHERE user_id=$1 AND data->>'record' IN ($2,$3))
			OR EXISTS(SELECT 1 FROM published WHERE user_id=$1 AND data->>'record' IN ($2,$3) AND data->>'status'='ok')`, u.ID, key, canonical).Scan(&used); err != nil {
			return nil, err
		}
		if used {
			return nil, nil
		}
		for i, r := range h["liked"] {
			if ContentItemKey(r) != canonical || !jx.Bool(r, "published_at") {
				continue
			}
			r = jx.Copy(r)
			delete(r, "published_at")
			r["proposal_hidden"] = false
			h["liked"][i] = r
			done = true
		}
		if done {
			return h, nil
		}
		return nil, nil
	})
	return err == nil && done
}
