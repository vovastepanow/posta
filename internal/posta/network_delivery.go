package posta

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"posta/internal/jx"
)

// ---- Отправка поста очереди ----

func preparedFromPost(post jx.M) []Prepared {
	var out []Prepared
	for _, f := range jx.Maps(post, "media") {
		out = append(out, Prepared{Kind: jx.Str(f, "kind"), Path: jx.Str(f, "path"), Name: jx.Str(f, "name"), Src: jx.Str(f, "src"),
			Width: int(jx.Int(f, "width")), Height: int(jx.Int(f, "height")), Duration: int(jx.Int(f, "duration")),CoverPath:jx.Str(f,"cover_path")})
	}
	return out
}

// OutboxSendPost — отправка поста очереди в соцсеть канала.
func (a *App) OutboxSendPost(ctx context.Context, uid string, post jx.M, c *Channel) (*SentResult, error) {
	n, err := a.NetworkFor(c.Platform)
	if err != nil {
		return nil, err
	}
	media := preparedFromPost(post)
	text := jx.Str(post, "text")
	var poll jx.M
	if raw := jx.Map(post, "poll"); raw != nil {
		poll, err = NetworkPollCheck(c.Platform, raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", err, ErrNetworkRejected)
		}
		text,err=PollContentText(c.Platform,text,len(media),poll)
		if err!=nil{return nil,fmt.Errorf("%s: %w",err,ErrNetworkRejected)}
	}
	extras, err := PublishExtrasForChannel(c,text,PreparedKinds(media),poll,jx.Map(post,"extras"))
	if err!=nil{return nil,fmt.Errorf("%s: %w",err,ErrNetworkRejected)}
 if err:=CheckVideoCovers(c.Platform,media,extras);err!=nil{return nil,fmt.Errorf("%s: %w",err,ErrNetworkRejected)}
	if c.Platform == "telegram" {
		if poll != nil {
			return a.TelegramPublishPoll(ctx, c, poll)
		}
		return a.TelegramPublishPrepared(ctx, c, text, media, nil, extras)
	}
	if !PostExtrasStandalone(extras){if err := a.NetworkPreparedPreflight(c.Platform, PollPreflightText(text,poll), media); err != nil {
		return nil, fmt.Errorf("%s: %w", err, ErrNetworkRejected)
	}}
	if err := a.networkRefreshChannel(ctx, n, c); err != nil {
		return nil, err
	}
	kept, skipped := networkFitMedia(n, media)
	if len(skipped) > 0 {
		return nil, fmt.Errorf("%s: публикация остановлена, чтобы не потерять вложения: %s: %w", n.Title, strings.Join(skipped, "; "), ErrNetworkRejected)
	}
	if len(kept) == 0 && strings.TrimSpace(text) == "" && poll==nil && !PostExtrasStandalone(extras) {
		return nil, fmt.Errorf("%s: в посте нет подходящих файлов и текста: %w", n.Title, ErrNetworkRejected)
	}
	sent, err := n.Publish(a, ctx, c, NetPost{Text: text, Media: kept, Poll: poll, Extras:extras})
	if err != nil {
		return nil, err
	}
	if err := validateNetworkReceipt(sent); err != nil {
		return nil, err
	}
	return &SentResult{URL: sent.URL, ExternalIDs: sent.MessageIDs, Skipped: skipped, MediaKept: orPrepared(kept),Warning:sent.Warning,CommentID:sent.CommentID}, nil
}

// A successful HTTP status is not proof that a post was created.
func validateNetworkReceipt(sent *NetSent) error {
	if sent == nil || len(sent.MessageIDs) == 0 {
		return uncertainPublish("Соцсеть не вернула идентификатор публикации.")
	}
	for _, id := range sent.MessageIDs {
		id = strings.TrimSpace(id)
		if id == "" || id == "0" || id == "null" {
			return uncertainPublish("Соцсеть вернула недействительный идентификатор публикации.")
		}
	}
	return nil
}

func orPrepared(p []Prepared) []Prepared {
	if p == nil {
		return []Prepared{}
	}
	return p
}

func telegramNetworkPublish(a *App, ctx context.Context, c *Channel, p NetPost) (*NetSent, error) {
	var s *SentResult
	var err error
	if p.Poll != nil {
		s, err = a.TelegramPublishPoll(ctx, c, p.Poll)
	} else {
		s, err = a.TelegramPublishPrepared(ctx, c, p.Text, p.Media, nil,p.Extras)
	}
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, id := range s.MessageIDs {
		ids = append(ids, strconv.Itoa(id))
	}
	return &NetSent{URL: s.URL, MessageIDs: ids}, nil
}
