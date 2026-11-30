package posta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- ВКонтакте ----

const vkIDTokenURL = "https://id.vk.ru/oauth2/auth"

// VKOAuthRedirectURI uses the externally visible application URL, including
// its deployment prefix; an explicit registered callback remains supported.
func (a *App) VKOAuthRedirectURI() string {
	if s := strings.TrimSpace(a.Cfg.VKRedirectURI); s != "" {
		// VK ID rejects query parameters in registered redirect URIs.
		// Upgrade the former built-in route even when copied into posta.env.
		if strings.HasSuffix(s, "/index.php?action=vk_oauth_callback") {
			return strings.TrimSuffix(s, "/index.php?action=vk_oauth_callback") + "/auth/vk/callback"
		}
		return s
	}
	if base := strings.TrimRight(strings.TrimSpace(a.Cfg.PublicURL), "/"); base != "" {
		return base + "/auth/vk/callback"
	}
	return ""
}

// Existing deployments keep their configured application. A new deployment
// may supply the public app ID from owner settings without a service restart.
func (a *App) VKOAuthClientID() string {
	if a.Cfg.VKClientID != "" {
		return a.Cfg.VKClientID
	}
	if a.DB != nil {
		if id := KV(a, context.Background(), "vk_login_client_id", ""); id != "" {
			return id
		}
	}
	// Public application ID supplied by the operator of posta.rocks.
	// Keep self-hosted deployments and explicit overrides independent.
	if strings.TrimRight(strings.TrimSpace(a.Cfg.PublicURL), "/") == "https://posta.rocks" {
		return "54876825"
	}
	return ""
}
func (a *App) VKOAuthConfigured() bool { return a.VKOAuthClientID() != "" && a.VKOAuthRedirectURI() != "" }
func (a *App) VKOAuthClientIDSave(ctx context.Context,id string)error{
 id=strings.TrimSpace(id)
 if a.Cfg.VKClientID!="" && id!=a.Cfg.VKClientID{return Conflict("ID приложения уже задан в конфигурации сервера.")}
 if n,err:=strconv.ParseUint(id,10,64);err!=nil||n==0||strconv.FormatUint(n,10)!=id{return Bad("Укажите числовой ID приложения VK ID.")}
 return a.KVSet(ctx,"vk_login_client_id",id,0)
}

func vkTokenKey(ctx context.Context) string {
	uid, _ := ctx.Value(vkUserContextKey{}).(string)
	if !IsValidUserID(uid) {
		return ""
	}
	return "vk_tokens:" + uid
}

// VK OAuth tokens are scoped to the user and encrypted with a user-specific context.
func (a *App) vkTokens(ctx context.Context) jx.M {
	key := vkTokenKey(ctx)
	if key == "" {
		return jx.M{}
	}
	var enc string
	if !a.KVGet(ctx, key, &enc) || enc == "" {
		return jx.M{}
	}
	plain, ok := a.Box.Decrypt(enc, key)
	if !ok {
		return jx.M{}
	}
	if m := jx.Unmarshal([]byte(plain)); ok && m != nil {
		return m
	}
	return jx.M{}
}

func (a *App) SaveVKTokens(ctx context.Context, t jx.M) {
	key := vkTokenKey(ctx)
	if key != "" {
		a.KVSet(ctx, key, a.Box.Encrypt(string(jx.Marshal(t)), key), 0)
	}
}

func (a *App) vkOAuthPost(params url.Values) (jx.M, error) {
	b, status, err := a.HTTPPost(vkIDTokenURL, []byte(params.Encode()), "", nil, 20*time.Second)
	m := jx.Unmarshal(b)
	if err != nil || m == nil || status < 200 || status >= 300 || jx.Bool(m, "error") {
		msg := jx.Str(m, "error_description")
		if msg == "" {
			msg = jx.Str(m, "error")
		}
		if msg == "" && err != nil {
			msg = err.Error()
		}
		if msg == "" {
			msg = fmt.Sprintf("Ошибка запроса к VK ID (HTTP %d).", status)
		}
		return nil, Bad("%s", msg)
	}
	return m, nil
}

// VKAccessToken — рабочий токен VK (обновляется по refresh_token) или "".
func (a *App) VKAccessToken(ctx context.Context) string {
	a.vkMu.Lock()
	defer a.vkMu.Unlock()
	t := a.vkTokens(ctx)
	if jx.Str(t, "access_token") == "" {
		return ""
	}
	if jx.Int(t, "expires_at") > now()+60 {
		return jx.Str(t, "access_token")
	}
	if jx.Str(t, "refresh_token") == "" || a.VKOAuthClientID() == "" || jx.Str(t, "device_id") == "" {
		return ""
	}
	state := randHex(16)
	p := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {jx.Str(t, "refresh_token")}, "client_id": {a.VKOAuthClientID()},
		"device_id": {jx.Str(t, "device_id")}, "state": {state}}
	if a.Cfg.VKServiceToken != "" {
		p.Set("service_token", a.Cfg.VKServiceToken)
	}
	nt, err := a.vkOAuthPost(p)
	if err != nil || jx.Str(nt, "access_token") == "" || jx.Str(nt, "refresh_token") == "" {
		return ""
	}
	if s := jx.Str(nt, "state"); s != "" && s != state {
		return ""
	}
	t = jx.Merge(t, nt)
	t["expires_at"] = now() + max(0, jx.Int(nt, "expires_in"))
	a.SaveVKTokens(ctx, t)
	return jx.Str(t, "access_token")
}

func (a *App) VKIsConnected(ctx context.Context) bool { return a.VKAccessToken(ctx) != "" }

// VKTokenForRead — OAuth-токен, иначе сервисный ключ приложения.
func (a *App) VKTokenForRead(ctx context.Context) string {
	if t := a.VKAccessToken(ctx); t != "" {
		return t
	}
	return a.Cfg.VKServiceToken
}

func (a *App) VKCanRead(ctx context.Context) bool { return a.VKTokenForRead(ctx) != "" }

// VKAPIError preserves the error code so callers can distinguish capability
// restrictions from transient errors without inspecting translated text.
type VKAPIError struct {
	Code    int
	Message string
}

func (e *VKAPIError) Error() string { return e.Message }

// VKAPI — запрос к VK API; service — метод читается сервисным ключом.
func (a *App) VKAPI(ctx context.Context, method string, params url.Values, service bool) (jx.M, error) {
	token := a.VKAccessToken(ctx)
	if service {
		token = a.VKTokenForRead(ctx)
	}
	if token == "" {
		return jx.M{}, nil
	}
	capabilityKey := "vk_capability:" + sha1Short(token, 24) + ":" + method
	if a.Mem != nil {
		if message, ok := Mem[string](a.Mem, capabilityKey); ok {
			return nil, &VKAPIError{Code: 1051, Message: message}
		}
	}
	params.Set("access_token", token)
	if params.Get("v") == "" {
		params.Set("v", "5.199")
	}
	b, status, err := a.HTTPPost("https://api.vk.com/method/"+url.PathEscape(method), []byte(params.Encode()), "", nil, 15*time.Second)
	var data struct {
		Response json.RawMessage `json:"response"`
		Error    *struct {
			Code int    `json:"error_code"`
			Msg  string `json:"error_msg"`
		} `json:"error"`
	}
	if err != nil || status < 200 || status >= 300 || json.Unmarshal(b, &data) != nil {
		return nil, Bad("Не удалось получить ответ VK API.")
	}
	if data.Error != nil {
		if data.Error.Code == 1051 && a.Mem != nil {
			a.Mem.Set(capabilityKey, data.Error.Msg, 30*time.Minute)
		}
		return nil, &VKAPIError{Code: data.Error.Code, Message: data.Error.Msg}
	}
	var m jx.M
	if json.Unmarshal(data.Response, &m) != nil {
		// groups.getById в старых версиях отдаёт список
		var list []any
		if json.Unmarshal(data.Response, &list) == nil {
			return jx.M{"groups": list}, nil
		}
		return jx.M{}, nil
	}
	return m, nil
}

func (a *App) VKWallItems(ctx context.Context, domain string, count, offset int) []jx.M {
	p := url.Values{"domain": {domain}, "count": {strconv.Itoa(max(1, min(100, count)))}}
	if offset > 0 {
		p.Set("offset", strconv.Itoa(offset))
	}
	r, err := a.VKAPI(ctx, "wall.get", p, true)
	if err != nil {
		return nil
	}
	return jx.Maps(r, "items")
}

// VKWallPost — запись стены → пост с картинками или nil.
// vkVideoFields extracts a public video page and the best thumbnail returned by VK.
func vkVideoFields(v jx.M) (string, string) {
	owner, id := jx.Int(v, "owner_id"), jx.Int(v, "id")
	if owner == 0 || id <= 0 || jx.Bool(v, "is_private") {
		return "", ""
	}
	page := fmt.Sprintf("https://vk.com/video%d_%d", owner, id)
	best, size := "", int64(-1)
	for _, field := range []string{"image", "first_frame"} {
		for _, im := range jx.Maps(v, field) {
			u := jx.Str(im, "url")
			if u == "" {
				u = jx.Str(im, "src")
			}
			if n := jx.Int(im, "width") * jx.Int(im, "height"); strings.HasPrefix(u, "https://") && n > size {
				best, size = u, n
			}
		}
	}
	if best == "" {
		for _, k := range []string{"photo_800", "photo_640", "photo_320", "photo_130"} {
			if v := jx.Str(v, k); strings.HasPrefix(v, "https://") {
				best = v
				break
			}
		}
	}
	return page, best
}

func VKWallPost(post jx.M, sourceName, domain string, withText bool, minText int) jx.M {
	var images []string
	var attachments []jx.M
	videoPage, videoCover := "", ""
	videoCount := 0
	incomplete := false
	for _, a := range jx.Maps(post, "attachments") {
		switch jx.Str(a, "type") {
		case "photo":
			sizes := jx.Maps(jx.Map(a, "photo"), "sizes")
			sort.SliceStable(sizes, func(i, j int) bool {
				return jx.Int(sizes[i], "width")*jx.Int(sizes[i], "height") > jx.Int(sizes[j], "width")*jx.Int(sizes[j], "height")
			})
			found := false
			for _, size := range sizes {
				if image := jx.Str(size, "url"); strings.HasPrefix(image, "https://") {
					images = append(images, image)
					attachments = append(attachments, jx.M{"kind": "photo", "image": image})
					found = true
					break
				}
			}
			if !found {
				incomplete = true
			}
		case "video":
			page, cover := vkVideoFields(jx.Map(a, "video"))
			if page == "" {
				incomplete = true
				continue
			}
			videoCount++
			attachments = append(attachments, jx.M{"kind": "video", "image": cover, "video_page": page, "video_via": "ytdlp"})
			if videoPage == "" {
				videoPage, videoCover = page, cover
			}
		}
	}
	if videoCover != "" {
		images = append([]string{videoCover}, images...)
	}
	// VK API text is already plain text, not HTML. Preserve newlines and
	// literal angle brackets rather than stripping them as markup.
	text := strings.TrimSpace(jx.Str(post, "text"))
	textOnly := len(images) == 0 && videoPage == "" && withText && runeLen(text) >= minText
	if len(images) == 0 && !textOnly && videoPage == "" {
		return nil
	}
	owner, id := jx.Str(post, "owner_id"), jx.Str(post, "id")
	link := "https://vk.com/" + url.PathEscape(domain)
	if owner != "" && id != "" {
		link = "https://vk.com/wall" + owner + "_" + id
	}
	if text == "" {
		text = EmptyPostText
	}
	images = uniqueStrings(images)
	main := ""
	if len(images) > 0 {
		main = images[0]
	}
	var views any
	if v := jx.Map(post, "views"); v != nil && jx.Has(v, "count") {
		views = jx.Int(v, "count")
	}
	p := jx.M{"image": main, "images": images, "text": text, "text_post": textOnly, "source": sourceName, "post_id": id, "posted_at": jx.Int(post, "date"),
		"source_attachments": attachments, "attachment_inventory_incomplete": incomplete, "media_incomplete": incomplete || videoCount > 1, "expected_video_count": videoCount,
		"likes": jx.Int(jx.Map(post, "likes"), "count"), "reposts": jx.Int(jx.Map(post, "reposts"), "count"), "comments": jx.Int(jx.Map(post, "comments"), "count"),
		"views": views, "url": link}
	if videoPage != "" {
		p["video_via"], p["video_page"] = "ytdlp", videoPage
	}
	// Keep repost attribution separate from the author's own comment.
	if copies := jx.Maps(post, "copy_history"); len(copies) > 0 {
		var originals []jx.M
		for _, original := range copies {
			owner, id := jx.Int(original, "owner_id"), jx.Int(original, "id")
			if owner != 0 && id > 0 {
				originals = append(originals, jx.M{"url": fmt.Sprintf("https://vk.com/wall%d_%d", owner, id), "text": jx.Str(original, "text"), "posted_at": jx.Int(original, "date")})
			}
		}
		p["repost_context"] = originals
	}
	return p
}

func (a *App) BuildVKPreviewPosts(ctx context.Context, src jx.M, count int, withText bool, minText int) []jx.M {
	domain := strings.TrimSpace(jx.Str(src, "id"))
	if !IsValidVKDomain(domain) {
		return []jx.M{}
	}
	name := jx.Str(src, "name")
	if name == "" {
		name = SourceDisplayName(PlatformVK, domain)
	}
	posts := []jx.M{}
	if !a.VKCanRead(ctx) {
		posts, _ = a.vkPublicPosts(domain, name, count, withText, minText)
		return a.VKResolveVideoCovers(ctx, posts)
	}
	for _, it := range a.VKWallItems(ctx, domain, count, 0) {
		if p := VKWallPost(it, name, domain, withText, minText); p != nil {
			posts = append(posts, p)
		}
		if len(posts) >= count {
			break
		}
	}
	if len(posts) == 0 {
		posts, _ = a.vkPublicPosts(domain, name, count, withText, minText)
	}
	return a.VKResolveVideoCovers(ctx, posts)
}

// VKResolveVideoCovers fills missing VK thumbnails from the public video page.
// Bound work per pass; entries whose covers cannot be fetched remain ineligible
// for image analysis instead of masquerading as ordinary photos.
func (a *App) VKResolveVideoCovers(ctx context.Context, posts []jx.M) []jx.M {
	const maxLookups = 3
	attempts := 0
	for _, p := range posts {
		page := jx.Str(p, "video_page")
		if jx.Str(p, "image") != "" || VideoPageVia(page) != "ytdlp" || attempts >= maxLookups || ctx.Err() != nil {
			continue
		}
		attempts++
		r := a.YtdlpRun(ctx, []string{"--skip-download", "--no-playlist", "-j", "--", page}, 12*time.Second, true, nil)
		if !r.OK {
			continue
		}
		data := jx.Unmarshal([]byte(r.Stdout))
		cover := jx.Str(data, "thumbnail")
		if !strings.HasPrefix(cover, "https://") {
			cover = tiktokBestThumbnail(jx.Maps(data, "thumbnails"))
		}
		if strings.HasPrefix(cover, "https://") {
			p["image"], p["images"] = cover, []string{cover}
		}
	}
	return posts
}

// VKSearchGroups — открытые сообщества по запросу, крупные первыми.
func (a *App) VKSearchGroups(ctx context.Context, query string, count int) ([]jx.M, error) {
	r, err := a.VKAPI(ctx, "groups.search", url.Values{"q": {query}, "count": {strconv.Itoa(max(1, min(100, count)))}, "sort": {"0"}}, false)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, g := range jx.Maps(r, "items") {
		if jx.Int(g, "is_closed") == 0 && jx.Str(g, "type") != "event" {
			ids = append(ids, jx.Str(g, "id"))
		}
	}
	if len(ids) == 0 {
		return []jx.M{}, nil
	}
	d, err := a.VKAPI(ctx, "groups.getById", url.Values{"group_ids": {strings.Join(ids, ",")}, "fields": {"members_count,description,country"}}, true)
	if err != nil {
		return nil, err
	}
	var groups []jx.M
	for _, g := range jx.Maps(d, "groups") {
		name := jx.Str(g, "screen_name")
		if name == "" {
			name = "club" + jx.Str(g, "id")
		}
		if !IsValidVKDomain(name) {
			continue
		}
		title := CleanHTMLText(jx.Str(g, "name"))
		if title == "" {
			title = name
		}
		groups = append(groups, jx.M{"id": name, "title": title, "description": trimRunes(CleanHTMLText(jx.Str(g, "description")), 500),
			"subscribers": jx.Int(g, "members_count"), "country": g["country"]})
	}
	sort.SliceStable(groups, func(i, j int) bool { return jx.Int(groups[i], "subscribers") > jx.Int(groups[j], "subscribers") })
	return groups, nil
}
