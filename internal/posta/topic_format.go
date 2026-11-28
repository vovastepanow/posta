package posta

type TopicFormat struct {
	Media   string   `json:"media,omitempty"`    // required | optional — нужна ли картинка или видео
	Text    string   `json:"text,omitempty"`     // required | optional — нужен ли текст
	Judge   string   `json:"judge,omitempty"`    // image | text | both — по чему судить «по теме»
	MinText int      `json:"min_text,omitempty"` // минимум символов текста при text=required
	Kinds   []string `json:"kinds,omitempty"`
}

// FormatHashtags — хэштеги формы поста: подходят к любой теме.
var FormatHashtags = []struct {
	Tag      string
	Synonyms []string
}{
	{"видео", []string{"ролик", "видос"}},
	{"комикс", []string{"комиксы", "comic"}},
	{"переписка", []string{"скрин", "скриншот", "чат"}},
	{"подборка", []string{"сборник", "топ"}},
	{"статья", []string{"лонгрид"}},
	{"гайд", []string{"инструкция", "туториал", "лайфхак"}},
	{"обзор", []string{"распаковка", "review"}},
	{"инфографика", []string{}},
	{"цитата", []string{"цитаты", "афоризм", "афоризмы"}},
}
