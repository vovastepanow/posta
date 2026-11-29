package posta

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/secret"
)

// ---- Подключения (VK и прочие ключи пользователя) ----

func (u *U) Connections() jx.M {
	var raw []byte
	db.Value(u.Ctx, u.DB.Pool, &raw, `SELECT connections FROM users WHERE id = $1`, u.ID)
	if m := jx.Unmarshal(raw); m != nil {
		return m
	}
	return jx.M{}
}

func (u *U) ConnectionsUpdate(fn func(c jx.M) jx.M) (jx.M, error) {
	var result jx.M
	err := u.DB.Tx(u.Ctx, func(tx pgx.Tx) error {
		if err := ensureUser(u.Ctx, tx, u.ID); err != nil {
			return err
		}
		var raw []byte
		tx.QueryRow(u.Ctx, `SELECT connections FROM users WHERE id = $1 FOR UPDATE`, u.ID).Scan(&raw)
		cur := jx.Unmarshal(raw)
		if cur == nil {
			cur = jx.M{}
		}
		next := fn(cur)
		if next == nil {
			result = cur
			return nil
		}
		result = next
		_, err := tx.Exec(u.Ctx, `UPDATE users SET connections = $1 WHERE id = $2`, db.JSON(next), u.ID)
		return err
	})
	return result, err
}

// ---- Каналы (ресурсы соцсетей) ----

var ChannelHashtagModes = []string{"off", "rubric", "full"}

// Channel — ресурс соцсети пользователя. Secrets — расшифрованные секреты (наружу не отдавать).
type Channel struct {
	ID           string            `json:"id"`
	UserID       string            `json:"user_id"`
	Platform     string            `json:"platform"`
	Ref          string            `json:"ref"`
	Meta         jx.M              `json:"meta"`
	Position     int               `json:"position"`
	BotID        int64             `json:"bot_id"`
	BotUsername  string            `json:"bot_username"`
	ChatID       int64             `json:"chat_id"`
	ChatTitle    string            `json:"chat_title"`
	ChatUsername string            `json:"chat_username"`
	ChatType     string            `json:"chat_type"`
	ConnectedAt  int64             `json:"connected_at"`
	Schedule     jx.M              `json:"schedule"`
	Style        jx.M              `json:"style"`
	Hashtags     string            `json:"hashtags"`
	Secrets      map[string]string `json:"-"`
	Token        string            `json:"-"` // токен бота Telegram
}

const channelCols = `id, user_id, platform, ref, secrets_enc, meta, position, token_enc, bot_id, bot_username, chat_id, chat_title, chat_username, chat_type, connected_at, schedule, style, hashtags`

func (a *App) scanChannel(row pgx.Row) (*Channel, error) {
	var c Channel
	var secretsEnc, tokenEnc string
	var meta, sched, style []byte
	err := row.Scan(&c.ID, &c.UserID, &c.Platform, &c.Ref, &secretsEnc, &meta, &c.Position, &tokenEnc, &c.BotID, &c.BotUsername, &c.ChatID,
		&c.ChatTitle, &c.ChatUsername, &c.ChatType, &c.ConnectedAt, &sched, &style, &c.Hashtags)
	if err != nil {
		return nil, err
	}
	c.Meta, c.Schedule, c.Style = orEmpty(jx.Unmarshal(meta)), orEmpty(jx.Unmarshal(sched)), orEmpty(jx.Unmarshal(style))
	if !contains(ChannelHashtagModes, c.Hashtags) {
		c.Hashtags = "off"
	}
	c.Secrets = map[string]string{}
	if plain, ok := a.Box.Decrypt(secretsEnc, secret.ChannelAAD(c.UserID, c.ID, c.Platform, "secrets")); ok && secretsEnc != "" {
		var m map[string]any
		if json.Unmarshal([]byte(plain), &m) == nil {
			for k, v := range m {
				c.Secrets[k] = jx.ToStr(v)
			}
		}
	} else if tok, ok := a.Box.Decrypt(tokenEnc, secret.ChannelAAD(c.UserID, c.ID, c.Platform, "token")); ok && tok != "" {
		c.Secrets["token"] = tok
	}
	if c.Platform == "telegram" {
		c.Token = c.Secrets["token"]
	}
	return &c, nil
}

func orEmpty(m jx.M) jx.M {
	if m == nil {
		return jx.M{}
	}
	return m
}

func (u *U) Channels() []*Channel { return u.App.ChannelsOf(u.Ctx, u.ID) }

func (a *App) ChannelsOf(ctx context.Context, uid string) []*Channel {
	rows, err := a.DB.Pool.Query(ctx, `SELECT `+channelCols+` FROM channels WHERE user_id = $1 ORDER BY position, connected_at`, uid)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*Channel
	for rows.Next() {
		if c, err := a.scanChannel(rows); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// TelegramChannels — только каналы Telegram.
func (u *U) TelegramChannels() []*Channel {
	var out []*Channel
	for _, c := range u.Channels() {
		if c.Platform == "telegram" {
			out = append(out, c)
		}
	}
	return out
}

// Channel — канал пользователя по id (чужой — nil).
func (u *U) Channel(id string) *Channel {
	c, err := u.scanChannel(u.DB.Pool.QueryRow(u.Ctx, `SELECT `+channelCols+` FROM channels WHERE id = $1 AND user_id = $2`, id, u.ID))
	if err != nil {
		return nil
	}
	return c
}

// ChannelSave — добавить или обновить (по сети и ref) ресурс; секреты хранятся зашифрованными с привязкой к записи.
func (u *U) ChannelSave(c *Channel) (string, error) {
	if c.Platform == "" {
		c.Platform = "telegram"
	}
	if c.Platform == "telegram" {
		c.Ref = strconv.FormatInt(c.ChatID, 10)
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	if c.Token != "" {
		c.Secrets["token"] = c.Token
	}
	if c.ConnectedAt == 0 {
		c.ConnectedAt = now()
	}
	var id string
	err := u.DB.Tx(u.Ctx, func(tx pgx.Tx) error {
		if err := ensureUser(u.Ctx, tx, u.ID); err != nil {
			return err
		}
		found, err := db.Value(u.Ctx, tx, &id, `SELECT id FROM channels WHERE user_id = $1 AND platform = $2 AND ref = $3`, u.ID, c.Platform, c.Ref)
		if err != nil {
			return err
		}
		if !found {
			id = "c" + randHex(5)
		}
		secrets, _ := json.Marshal(c.Secrets)
		secretsEnc := u.Box.Encrypt(string(secrets), secret.ChannelAAD(u.ID, id, c.Platform, "secrets"))
		tokenEnc := u.Box.Encrypt(c.Token, secret.ChannelAAD(u.ID, id, c.Platform, "token"))
		if found {
			_, err = tx.Exec(u.Ctx, `UPDATE channels SET platform=$1, ref=$2, secrets_enc=$3, meta=$4, token_enc=$5, bot_id=$6, bot_username=$7, chat_id=$8,
				chat_title=$9, chat_username=$10, chat_type=$11, connected_at=$12 WHERE id=$13`,
				c.Platform, c.Ref, secretsEnc, db.JSON(orEmpty(c.Meta)), tokenEnc, c.BotID, c.BotUsername, c.ChatID, c.ChatTitle, c.ChatUsername, c.ChatType, c.ConnectedAt, id)
			return err
		}
		pos := c.Position
		if pos < 0 {
			tx.QueryRow(u.Ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM channels WHERE user_id = $1`, u.ID).Scan(&pos)
		}
		_, err = tx.Exec(u.Ctx, `INSERT INTO channels (id, user_id, position, platform, ref, secrets_enc, meta, token_enc, bot_id, bot_username, chat_id, chat_title,
			chat_username, chat_type, connected_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
			id, u.ID, pos, c.Platform, c.Ref, secretsEnc, db.JSON(orEmpty(c.Meta)), tokenEnc, c.BotID, c.BotUsername, c.ChatID, c.ChatTitle, c.ChatUsername, c.ChatType, c.ConnectedAt)
		return err
	})
	return id, err
}

// ChannelUpdateField — сохранить расписание, стиль или режим хэштегов канала.
func (u *U) ChannelUpdateField(id, field string, value any) error {
	switch field {
	case "schedule", "style", "meta":
		_, err := u.DB.Pool.Exec(u.Ctx, `UPDATE channels SET `+field+` = $1 WHERE id = $2 AND user_id = $3`, db.JSON(value), id, u.ID)
		return err
	case "hashtags":
		_, err := u.DB.Pool.Exec(u.Ctx, `UPDATE channels SET hashtags = $1 WHERE id = $2 AND user_id = $3`, value, id, u.ID)
		return err
	}
	return fmt.Errorf("поле канала %s не меняется", field)
}

// ChannelSecretsSave — перезаписать секреты (обновлённый OAuth-токен).
func (u *U) ChannelSecretsSave(c *Channel) error {
	b, _ := json.Marshal(c.Secrets)
	_, err := u.DB.Pool.Exec(u.Ctx, `UPDATE channels SET secrets_enc = $1 WHERE id = $2 AND user_id = $3`,
		u.Box.Encrypt(string(b), secret.ChannelAAD(u.ID, c.ID, c.Platform, "secrets")), c.ID, u.ID)
	return err
}

func (u *U) ChannelDelete(id string) bool {
	n, _ := db.Exec(u.Ctx, u.DB.Pool, `DELETE FROM channels WHERE id = $1 AND user_id = $2`, id, u.ID)
	return n > 0
}

// ChannelMakeDefault — канал первым (по умолчанию), остальные сохраняют порядок.
func (u *U) ChannelMakeDefault(id string) error {
	return u.DB.Tx(u.Ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(u.Ctx, `SELECT id FROM channels WHERE user_id = $1 ORDER BY position, connected_at`, u.ID)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if !contains(ids, id) {
			return Bad("Такого канала нет.")
		}
		order := []string{id}
		for _, x := range ids {
			if x != id {
				order = append(order, x)
			}
		}
		for i, x := range order {
			if _, err := tx.Exec(u.Ctx, `UPDATE channels SET position = $1 WHERE id = $2`, i, x); err != nil {
				return err
			}
		}
		return nil
	})
}

// channelMoveToUser — передать ресурс другому профилю (слияние): секреты перешифровываются под нового владельца.
func (a *App) channelMoveToUser(ctx context.Context, q db.Querier, id, from, into string, position int) error {
	var platform, secretsEnc, tokenEnc string
	if err := q.QueryRow(ctx, `SELECT platform, secrets_enc, token_enc FROM channels WHERE id = $1 AND user_id = $2`, id, from).Scan(&platform, &secretsEnc, &tokenEnc); err != nil {
		return nil
	}
	reseal := func(enc, field string) string {
		if enc == "" {
			return ""
		}
		if plain, ok := a.Box.Decrypt(enc, secret.ChannelAAD(from, id, platform, field)); ok {
			return a.Box.Encrypt(plain, secret.ChannelAAD(into, id, platform, field))
		}
		return enc
	}
	_, err := q.Exec(ctx, `UPDATE channels SET user_id = $1, position = $2, secrets_enc = $3, token_enc = $4 WHERE id = $5`,
		into, position, reseal(secretsEnc, "secrets"), reseal(tokenEnc, "token"), id)
	return err
}
