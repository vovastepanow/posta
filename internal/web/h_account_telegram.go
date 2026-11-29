package web

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
	"posta/internal/posta"
)

// ---- Telegram: бот и канал ----

var (
	botTokenRe   = regexp.MustCompile(`^\d{5,12}:[A-Za-z0-9_-]{30,50}$`)
	channelRefRe = regexp.MustCompile(`^(@[A-Za-z][A-Za-z0-9_]{4,31}|-100\d{5,15})$`)
	tmePrefixRe  = regexp.MustCompile(`(?i)^(https?://)?t\.me/`)
)

func telegramConnect(c *Ctx) (any, error) {
	u := c.U
	channel := tmePrefixRe.ReplaceAllString(strings.TrimSpace(c.Str("channel")), "@")
	var token string
	if same := c.Str("bot"); same != "" {
		ch := u.Channel(same)
		if ch == nil || ch.Token == "" {
			return nil, fail(400, "Бот не найден: введите токен.")
		}
		token = ch.Token
	} else {
		token = strings.TrimSpace(c.Str("token"))
		if !botTokenRe.MatchString(token) {
			return nil, fail(400, "Токен бота выглядит иначе: 123456789:AA… — его выдаёт @BotFather.")
		}
	}
	if !channelRefRe.MatchString(channel) {
		return nil, fail(400, "Укажите канал как @имя_канала или числовой id вида -100…")
	}
	ctx := c.R.Context()
	call := func(method string, fields map[string]string) (jx.M, error) {
		raw, err := c.A.TelegramBotRequest(ctx, token, method, fields, nil, 20*time.Second, nil)
		if err != nil {
			return nil, fail(400, "Telegram: "+err.Error())
		}
		return jx.Unmarshal(raw), nil
	}
	bot, err := call("getMe", nil)
	if err != nil {
		return nil, err
	}
	chat, err := call("getChat", map[string]string{"chat_id": channel})
	if err != nil {
		return nil, err
	}
	chatID := jx.Int(chat, "id")
	member, err := call("getChatMember", map[string]string{"chat_id": strconv.FormatInt(chatID, 10), "user_id": strconv.FormatInt(jx.Int(bot, "id"), 10)})
	if err != nil {
		return nil, err
	}
	status := jx.Str(member, "status")
	if status != "creator" && !(status == "administrator" && (jx.Str(chat, "type") != "channel" || jx.Bool(member, "can_post_messages"))) {
		title := jx.Str(chat, "title")
		if title == "" {
			title = channel
		}
		return nil, fail(400, "Бот @"+jx.Str(bot, "username")+" не может публиковать в «"+title+"»: добавьте его администратором канала с правом публикации.")
	}
	if d := u.ChannelConnectDenied(chatID); d != "" {
		return nil, fail(409, d)
	}
	over := u.ChannelOverLimit(chatID)
	if _, err := u.ChannelSave(&posta.Channel{Platform: "telegram", Token: token, BotID: jx.Int(bot, "id"), BotUsername: jx.Str(bot, "username"), ChatID: chatID,
		ChatTitle: jx.Str(chat, "title"), ChatUsername: jx.Str(chat, "username"), ChatType: jx.Str(chat, "type"), Position: -1}); err != nil {
		return nil, err
	}
	return ok(jx.M{"channels": channelsPublic(c), "over_limit": over, "telegram": telegramPublic(c)}), nil
}
