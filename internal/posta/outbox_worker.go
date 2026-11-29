package posta

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"posta/internal/jx"
)

// ---- Публикатор: горутина сервера (раньше — cron tools/publisher.php) ----

var publisherWake = make(chan struct{}, 1)

func (u *U) KickPublisher() {
	select {
	case publisherWake <- struct{}{}:
	default:
	}
}

// RunPublisher — созревшие посты всех пользователей уходят по времени; раз в 20 с и по сигналу.
func (a *App) RunPublisher(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		r := a.OutboxProcessDue(ctx)
		if r["sent"]+r["failed"] > 0 {
			fmt.Printf("публикатор: отправлено %d, не вышло %d\n", r["sent"], r["failed"])
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-publisherWake:
		}
	}
}

// outboxDueIDs excludes posts in retry backoff before applying the batch
// limit. Otherwise 60 old retries can starve newly due posts.
func (a *App) outboxDueIDs(ctx context.Context, at int64) ([]string, error) {
	rows, err := a.DB.Pool.Query(ctx, `SELECT id FROM outbox WHERE status='queued' AND publish_at <= $1
		AND CASE WHEN jsonb_typeof(data->'next_try_at')='number' THEN (data->>'next_try_at')::numeric ELSE 0 END <= $1
		ORDER BY publish_at, id LIMIT 60`, at)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// outboxClaimDue rechecks the actual schedule after acquiring the row
// lock. A post can be rescheduled after the due IDs have been listed.
func (a *App) outboxClaimDue(ctx context.Context, id string, at int64) (uid string, post jx.M, err error) {
	err = a.DB.Tx(ctx, func(tx pgx.Tx) error {
		var status string
		var publishAt int64
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT user_id, status, publish_at, data FROM outbox WHERE id=$1 FOR UPDATE`, id).Scan(&uid, &status, &publishAt, &raw); err != nil {
			return err
		}
		if status != "queued" || publishAt > at {
			return errSkip
		}
		post = jx.Unmarshal(raw)
		if post == nil || jx.Int(post, "next_try_at") > at {
			return errSkip
		}
		post["status"], post["attempts"], post["sending_at"] = "sending", jx.Int(post, "attempts")+1, at
		_, err := tx.Exec(ctx, `UPDATE outbox SET status='sending', data=$1 WHERE id=$2`, jx.Marshal(post), id)
		return err
	})
	return uid, post, err
}

// OutboxProcessDue — отправить созревшие посты. Возвращает sent и failed.
func (a *App) OutboxProcessDue(ctx context.Context) map[string]int {
	res := map[string]int{"sent": 0, "failed": 0}
	t := now()
	rows, err := a.DB.Pool.Query(ctx, `SELECT id, user_id, data FROM outbox WHERE status = 'sending'`)
	if err == nil {
		type stuck struct {
			id, uid string
			post    jx.M
		}
		var list []stuck
		for rows.Next() {
			var id, uid string
			var raw []byte
			if rows.Scan(&id, &uid, &raw) == nil {
				list = append(list, stuck{id, uid, jx.Unmarshal(raw)})
			}
		}
		rows.Close()
		for _, s := range list {
			if jx.Has(s.post, "confirmed_receipt") {
				if err := a.outboxRecoverReceipt(ctx, s.id, s.uid, s.post); err != nil {
					fmt.Printf("публикатор: подтверждённый пост %s ожидает сохранения журнала: %v\n", s.id, err)
				} else {
					res["sent"]++
				}
				continue
			}
			if jx.Int(s.post, "sending_at") > t-outboxSendingTimeout {
				continue
			}
			if a.outboxRetryOrFail(ctx, s.id, s.uid, s.post, "Отправка прервалась: проверьте канал — пост мог выйти. Если его нет — нажмите «Повторить».", true) {
				res["failed"]++
			}
		}
	}
	ids, err := a.outboxDueIDs(ctx, t)
	if err != nil {
		return res
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		uid, post, err := a.outboxClaimDue(ctx, id, now())
		if err != nil {
			continue
		}
		c := a.ChannelForPost(ctx, uid, jx.Str(post, "channel"))
		if c == nil {
			if a.outboxRetryOrFail(ctx, id, uid, post, "Канал отключён", true) {
				res["failed"]++
			}
			continue
		}
		sent, err := func() (*SentResult, error) {
			if !outboxMediaReady(post) {
				return nil, Bad("Файлы поста не найдены.")
			}
			return a.OutboxSendPost(ctx, uid, post, c)
		}()
		if err != nil {
			if a.outboxRetryOrFail(ctx, id, uid, post, err.Error(), errors.Is(err, ErrNetworkRejected) || errors.Is(err, ErrPublishUncertain)) {
				res["failed"]++
			}
			continue
		}
		if !outboxConfirmedResult(sent) {
			if a.outboxRetryOrFail(ctx, id, uid, post, "Соцсеть не подтвердила идентификатор поста. Проверьте канал перед повтором.", true) {
				res["failed"]++
			}
			continue
		}
		// Once the provider accepted a post, retain its receipt even if the
		// ordinary worker context was cancelled during a graceful shutdown.
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		if err := a.outboxStoreReceipt(finishCtx, id, uid, post, c, sent); err != nil {
			fmt.Printf("публикатор: не удалось сохранить подтверждение %s: %v\n", id, err)
		}
		if err := a.outboxFinishSent(finishCtx, id, uid, post, c, sent); err != nil {
			// If persisted, the receipt lets a later pass finish locally.
			// Otherwise the stale-sending guard still prevents blind retry.
			fmt.Printf("публикатор: пост %s отправлен, но запись результата не завершена: %v\n", id, err)
			cancel()
			continue
		}
		if rec := jx.Str(post, "record"); rec != "" {
			a.User(finishCtx, uid, nil).ContentMarkPosted(rec)
		}
		cancel()
		res["sent"]++
	}
	return res
}

func (a *App) outboxNotifyFailed(ctx context.Context, uid string, post jx.M) {
	var tgID int64
	a.DB.Pool.QueryRow(ctx, `SELECT COALESCE(telegram_id, 0) FROM users WHERE id = $1`, uid).Scan(&tgID)
	bot := a.TelegramLoginBot(ctx)
	if tgID <= 0 || bot == nil {
		return
	}
	u := a.User(ctx, uid, nil)
	loc := time.Local
	if c := u.Channel(jx.Str(post, "channel")); c != nil {
		loc, _ = loadTZ(jx.Str(ChannelSchedule(c), "tz"))
	}
	when := time.Unix(jx.Int(post, "publish_at"), 0).In(loc).Format("02.01.2006 15:04")
	a.TelegramBotRequest(ctx, jx.Str(bot, "token"), "sendMessage", map[string]string{"chat_id": strconv.FormatInt(tgID, 10), "disable_web_page_preview": "true",
		"text": fmt.Sprintf("Пост в «%s» на %s не вышел: %s. Повторить или удалить — в «Личном кабинете» → «Соцсети» → «Очередь».", jx.Str(post, "channel_title"), when, jx.Str(post, "error"))},
		nil, 30*time.Second, nil)
}

var errSkip = errors.New("пропуск")
