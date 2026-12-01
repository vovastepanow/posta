package posta

import (
	"context"

	"github.com/jackc/pgx/v5"

	"posta/internal/db"
	"posta/internal/jx"
)

// ---- Пул ----

func decodeRows(rows pgx.Rows) ([]jx.M, error) {
	var out []jx.M
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return out, err
		}
		if m := jx.Unmarshal(raw); m != nil {
			out = append(out, m)
		} else {
			out = append(out, jx.M{})
		}
	}
	return out, rows.Err()
}

func (a *App) poolLoadChecked(ctx context.Context, q db.Querier, uid string) ([]jx.M, error) {
	rows, err := q.Query(ctx, `SELECT data FROM pool_items WHERE user_id = $1 ORDER BY position`, uid)
	if err != nil {
		return nil, err
	}
	return decodeRows(rows)
}

func (a *App) poolLoad(ctx context.Context, q db.Querier, uid string) []jx.M {
	list, _ := a.poolLoadChecked(ctx, q, uid)
	return list
}

// Pool — пул пользователя по порядку показа.
func (u *U) Pool() []jx.M { return u.poolLoad(u.Ctx, u.DB.Pool, u.ID) }

// PoolUpdate — заменить пул целиком: fn получает текущий и возвращает новый (nil — не менять). Возвращает итог.
func (u *U) PoolUpdate(fn func(pool []jx.M) []jx.M) ([]jx.M, error) {
	return u.poolUpdate(func(_ pgx.Tx, pool []jx.M) ([]jx.M, error) { return fn(pool), nil })
}

func (u *U) poolUpdate(fn func(pgx.Tx, []jx.M) ([]jx.M, error)) ([]jx.M, error) {
	if guard, ok := u.Ctx.Value(autopilotDeliveryContextKey{}).(autopilotDeliveryGuard); ok && guard.owner != u.ID {
		return nil, errAutopilotLeaseLost
	}
	lock := u.userLock(u.ID)
	lock.Lock()
	defer lock.Unlock()
	var result []jx.M
	err := autopilotEffectTx(u.Ctx, u.DB, func(tx pgx.Tx) error {
		if err := ensureUser(u.Ctx, tx, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(u.Ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "posta:content:"+u.ID); err != nil {
			return err
		}
		// Serialize the final media check + pool insertion with public-cache
		// eviction. Normal pool writers already take this lock on INSERT.
		if _, err := tx.Exec(u.Ctx, `LOCK TABLE pool_items IN ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		cur, stored, snapshot, err := u.poolLoadForUpdate(tx)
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
		// Reuse the canonical JSON already captured under the row locks.
		// Only decode the old records if the callback actually writes.
		if err := syncRepeatRecords(u.Ctx, tx, u.ID, decodeRepeatSnapshot(snapshot), next, false); err != nil {
			return err
		}
		result = next
		return u.poolWriteChanges(tx, stored, next)
	})
	return result, err
}

// Keep unchanged database rows stable across votes, maintenance, and
// collector admissions. Lock rows before invoking the callback so a concurrent
// classification update cannot be lost between the snapshot and the write.
type storedPoolKey struct {
	data, image, topic string
}

type storedPoolRow struct {
	id       int64
	position int32
}

func poolRowKey(item jx.M) storedPoolKey {
	return storedPoolKey{data: string(jx.Marshal(item)), image: ContentImageKey(item), topic: jx.Str(item, "topic")}
}

func (u *U) poolLoadForUpdate(tx pgx.Tx) ([]jx.M, map[storedPoolKey][]storedPoolRow, []string, error) {
	rows, err := tx.Query(u.Ctx, `SELECT id, position, image_key, topic, data FROM pool_items WHERE user_id=$1 ORDER BY position,id FOR UPDATE`, u.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	stored := map[storedPoolKey][]storedPoolRow{}
	var cur []jx.M
	var snapshot []string
	for rows.Next() {
		var r storedPoolRow
		var key storedPoolKey
		var raw []byte
		if err := rows.Scan(&r.id, &r.position, &key.image, &key.topic, &raw); err != nil {
			return nil, nil, nil, err
		}
		item := jx.Unmarshal(raw)
		if item == nil {
			item = jx.M{}
		}
		key.data = string(jx.Marshal(item))
		snapshot = append(snapshot, key.data)
		stored[key] = append(stored[key], r)
		cur = append(cur, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	return cur, stored, snapshot, nil
}

func (u *U) poolWriteChanges(tx pgx.Tx, stored map[storedPoolKey][]storedPoolRow, next []jx.M) error {
	delta := storedRowDelta[storedPoolKey]{stored: stored}
	for i, item := range next {
		key := poolRowKey(item)
		if !delta.keep(key, i) {
			delta.inserted = append(delta.inserted, []any{u.ID, i, key.image, key.topic, []byte(key.data)})
		}
	}
	return delta.write(u.Ctx, tx, u.ID, "pool_items", []string{"user_id", "position", "image_key", "topic", "data"})
}
