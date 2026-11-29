package posta

func newNetworkCatalog() map[string]*Network {
	na := func(title, note string) *Network { return &Network{Title: title, Status: "unavailable", Note: note} }
	r := map[string]*Network{
		"telegram": {Title: "Telegram", Prefix: "tg", Status: "ready", TextLimit: [2]int{1024, 4096}, MediaMax: 10, Kinds: []string{"photo", "video", "animation", "audio", "document", "voice","sticker","video_note"}, MaxBytes: map[string]int64{"audio": 50_000_000, "document": 50_000_000, "voice":50_000_000,"sticker":524288,"video_note":50_000_000}, Poll: true},
		"vk": {Title: "ВКонтакте (группа)", Prefix: "vk", Status: "beta", Note: "Ключ сообщества позволяет проверить и подключить группу; фотографии и видео могут требовать пользовательский токен с доступом к методам API VK.", TextLimit: [2]int{16384, 16384},
			MediaMax: 10, Kinds: []string{"photo","video","animation","document"}, MaxBytes: map[string]int64{"photo": 50_000_000,"video":200_000_000,"animation":50_000_000,"document":50_000_000}, Docs: "partly", Poll: true,
			Fields: []NetField{{"token", "Ключ сообщества или пользовательский токен VK", true}, {"group", "Адрес или id сообщества", false}}, Connect: vkConnect, Publish: vkPublish},
		"max": {Title: "MAX", Prefix: "max", Status: "beta", Note: "Бот MAX: текст, фотографии, GIF и видео. Реальная отправка требует прав в целевом чате.", TextLimit: [2]int{4000, 4000}, MediaMax: 12, Kinds: []string{"photo", "animation", "video", "audio", "document"}, MaxBytes: map[string]int64{"photo":50_000_000,"animation":50_000_000,"video":250_000_000,"audio":50_000_000,"document":50_000_000}, Docs: "ok",
			Fields: []NetField{{"token", "Токен бота (MAX для бизнеса)", true}, {"chat_id", "id чата, где бот админ", false}}, Connect: maxConnect, Publish: maxPublish},
		"bluesky": {Title: "Bluesky", Prefix: "bsky", Status: "beta", Note: "Пароль приложения Bluesky.", TextLimit: [2]int{300, 300}, MediaMax: 4, Kinds: []string{"photo"},
			MaxBytes: map[string]int64{"photo": 20_000_000}, Docs: "unverified",
			Fields: []NetField{{"identifier", "Ник (handle), например name.bsky.social", false}, {"password", "Пароль приложения (не основной)", true}}, Connect: blueskyConnect, Publish: blueskyPublish},
		"mastodon": {Title: "Mastodon", Prefix: "mastodon", Status: "ready", Note: "Токен доступа (write:statuses, write:media) и адрес сервера.", TextLimit: [2]int{500, 500},
			MediaMax: 4, Kinds: []string{"photo", "animation", "video"}, MaxBytes: map[string]int64{"photo": 16_000_000, "video": 99_000_000}, Docs: "ok",
			Fields: []NetField{{"instance", "Сервер, например mastodon.social", false}, {"token", "Токен доступа (write:statuses, write:media)", true}}, Connect: mastodonConnect, Publish: mastodonPublish},
		"discord": {Title: "Discord", Prefix: "discord", Status: "ready", Note: "Вебхук канала.", TextLimit: [2]int{2000, 2000}, MediaMax: 10, Kinds: []string{"photo", "animation", "video"},
			MaxBytes: map[string]int64{"photo": 10_000_000, "animation": 10_000_000, "video": 10_000_000}, Docs: "ok",
			Fields: []NetField{{"webhook", "Адрес вебхука канала", true}}, Connect: discordConnect, Publish: discordPublish},
		"dzen": {Title: "Дзен", Status: "manual", Note: "Публичного API публикации нет. Посты Telegram-канала выходят в Дзене сами: Дзен-студия → настройки канала → код для Telegram → бот @zen_sync_bot админом в канал → /sync."},
		"ok": {Title: "Одноклассники (группа)", Prefix: "ok", Status: "needs_keys", Note: "Ключ приложения OK; GROUP_CONTENT, PHOTO_CONTENT для фото, VIDEO_CONTENT и VALUABLE_ACCESS для видео.", TextLimit: [2]int{4000, 4000}, MediaMax: 10, Kinds: []string{"photo","video"}, MaxBytes: map[string]int64{"photo":20_000_000,"video":200_000_000},
			Docs: "partly", Poll: true, AppKeys: []string{"OK_APP_KEY"}, Connect: okConnect, Publish: okPublish,
			Fields: []NetField{{"access_token", "Постоянный токен приложения", true}, {"session_secret_key", "Секретный ключ сессии", true}, {"gid", "id группы", false}}},
		"youtube": {Title: "YouTube Shorts", Prefix: "yt", Status: "needs_keys", Note: "Проект Google и экран согласия; без аудита ролики приватные. Только видео.",
			TextLimit: [2]int{5000, 5000}, MediaMax: 1, Kinds: []string{"video"}, MaxBytes: map[string]int64{"video": 200_000_000}, Docs: "ok",
			AppKeys: []string{"YOUTUBE_CLIENT_ID", "YOUTUBE_CLIENT_SECRET"}, OAuth: youtubeOAuth, Publish: youtubePublish},
		"pinterest": {Title: "Pinterest", Prefix: "pin", Status: "needs_keys", Note: "Приложение Pinterest; фото или видео с обложкой, одна доска на подключение.", TextLimit: [2]int{800, 800}, MediaMax: 1,
			Kinds: []string{"photo","video"}, MaxBytes: map[string]int64{"photo": 20_000_000,"video":200_000_000}, Docs: "ok", AppKeys: []string{"PINTEREST_CLIENT_ID", "PINTEREST_CLIENT_SECRET"},
			OAuth: pinterestOAuth, Publish: pinterestPublish},
		"tumblr": {Title: "Tumblr", Prefix: "tumblr", Status: "needs_keys", Note: "Приложение Tumblr, OAuth 2; текст, фото, GIF, один загружаемый ролик (обработка может занять время).", TextLimit: [2]int{4096, 4096}, MediaMax: 10, Kinds: []string{"photo","animation","video"}, MaxBytes: map[string]int64{"photo":20_000_000,"animation":5_000_000,"video":500_000_000}, Docs: "ok",
			AppKeys: []string{"TUMBLR_CLIENT_ID", "TUMBLR_CLIENT_SECRET"}, OAuth: tumblrOAuth, Publish: tumblrPublish},
		"linkedin": {Title: "LinkedIn (профиль)", Prefix: "li", Status: "needs_keys", Note: "Приложение LinkedIn с продуктом «Share on LinkedIn»; токен на 60 дней, без обновления.",
			TextLimit: [2]int{3000, 3000}, Docs: "partly", AppKeys: []string{"LINKEDIN_CLIENT_ID", "LINKEDIN_CLIENT_SECRET"}, OAuth: linkedinOAuth, Publish: linkedinPublish},
		"threads": {Title:"Threads",Prefix:"threads",Status:"needs_keys",Note:"OAuth приложения Threads; текст, фото, видео и карусели. Для медиа необходим доступный HTTPS-адрес Posta.",TextLimit:[2]int{500,500},MediaMax:10,Kinds:[]string{"photo","video"},MaxBytes:map[string]int64{"photo":8_000_000,"video":200_000_000},Docs:"partly",Poll:true,AppKeys:[]string{"THREADS_CLIENT_ID","THREADS_CLIENT_SECRET"},OAuth:threadsOAuth,Publish:threadsPublish},
		"instagram": {Title:"Instagram",Prefix:"ig",Status:"needs_keys",Note:"Meta признана экстремистской и запрещена в РФ. OAuth профессионального аккаунта; фотографии, Reels и карусели. Требуется публичный HTTPS-адрес Posta.",TextLimit:[2]int{2200,2200},MediaMax:10,Kinds:[]string{"photo","video"},MaxBytes:map[string]int64{"photo":8_000_000,"video":200_000_000},Docs:"partly",AppKeys:[]string{"INSTAGRAM_CLIENT_ID","INSTAGRAM_CLIENT_SECRET"},OAuth:instagramOAuth,Publish:instagramPublish},
		"facebook": {Title:"Facebook (страница)",Prefix:"fb",Status:"beta",Note:"Meta признана экстремистской и запрещена в РФ. Нужен токен управляемой страницы с pages_manage_posts; текст, фотоальбом или одно видео.",TextLimit:[2]int{63206,63206},MediaMax:10,Kinds:[]string{"photo","video"},MaxBytes:map[string]int64{"photo":10_000_000,"video":200_000_000},Docs:"partly",Fields:[]NetField{{"page_id","ID страницы Facebook",false},{"access_token","Page access token",true}},Connect:facebookConnect,Publish:facebookPublish},
		"x": {Title: "X (Twitter)", Prefix: "x", Status: "needs_keys", Note: "Требуется доступ к API X и право media.write. Текст, до четырёх фото либо одно видео/GIF.", TextLimit: [2]int{280, 280},MediaMax:4,Kinds:[]string{"photo","video","animation"},MaxBytes:map[string]int64{"photo":5_000_000,"video":200_000_000,"animation":15_000_000},
			Docs: "partly", Poll: true, AppKeys: []string{"X_CLIENT_ID", "X_CLIENT_SECRET"}, OAuth: xOAuth, Publish: xPublish},
		"reddit": {Title: "Reddit", Prefix: "reddit", Status: "needs_keys", Note: "Приложение Reddit; постим только в свой профиль, текстом.", TextLimit: [2]int{40000, 40000},
			Docs: "partly", AppKeys: []string{"REDDIT_CLIENT_ID", "REDDIT_CLIENT_SECRET"}, OAuth: redditOAuth, Publish: redditPublish},
		"tiktok":   na("TikTok", "Публикация доступна только после аудита приложения TikTok: без проверки видно «только мне»."),
		"rutube":          na("Rutube", "Нужен подтверждённый способ загрузки через партнёрский API."),
		"viber":           na("Viber", "Требуется поддерживаемый API и подходящий тип аккаунта."),
		"tenchat":         na("TenChat", "Требуется доступ к партнёрской интеграции."),
		"medium":          na("Medium", "Требуется подтверждённый доступ к API публикации."),
		"bitrix":          na("Битрикс24", "Адаптер публикации в ленту ещё не реализован."),
		"google_business": na("Google Business Profile", "Требуется одобрение API и OAuth."),
		"wordpress": {Title: "WordPress", Prefix: "wp", Status: "beta", Note: "Самостоятельный сайт WordPress: REST API и пароль приложения; пока только текст.", TextLimit: [2]int{100000, 100000},
			Docs: "ok", Fields: []NetField{{"site", "HTTPS-адрес сайта WordPress", false}, {"username", "Имя пользователя", false}, {"password", "Пароль приложения WordPress", true}}, Connect: wordpressConnect, Publish: wordpressPublish},
	}
	r["telegram"].Publish = telegramNetworkPublish
	for k, n := range r {
		n.Key = k
	}
	return r
}
