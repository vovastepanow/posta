package posta

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Двач ----

// Fetch2chJSON — каталог доски или тред.
func (a *App) Fetch2chJSON(board, thread string) jx.M {
	if !IsValidDvachBoard(board) || (thread != "" && !IsValidDvachID(thread)) {
		return nil
	}
	u := "https://2ch.hk/" + url.PathEscape(board) + "/catalog.json"
	if thread != "" {
		u = "https://2ch.hk/" + url.PathEscape(board) + "/res/" + url.PathEscape(thread) + ".json"
	}
	var m jx.M
	if !a.HTTPGetJSON(u, 8*time.Second, &m) {
		return nil
	}
	return m
}

func DvachThreadPosts(data jx.M) []jx.M {
	threads := jx.Maps(data, "threads")
	if len(threads) == 0 {
		return nil
	}
	return jx.Maps(threads[0], "posts")
}

var (
	dvachImagePathRe = regexp.MustCompile("(?i)^src/[0-9]+/[^/]+\\.(?:jpe?g|png|gif|webp)$")
	dvachVideoPathRe = regexp.MustCompile("(?i)^src/[0-9]+/[^/]+\\.(?:webm|mp4)$")
	dvachThumbPathRe = regexp.MustCompile("(?i)^thumb/[0-9]+/[^/]+\\.(?:jpe?g|png|gif|webp)$")
)

func dvachMediaPathMatch(board, path string, pattern *regexp.Regexp) bool {
	if !strings.HasPrefix(path, "/") {
		return false
	}
	b, rest, ok := strings.Cut(path[1:], "/")
	return ok && strings.EqualFold(b, board) && pattern.MatchString(rest)
}

// DvachPostMedia — медиа поста: у видео image — превью; без превью видео пропускается.
func DvachPostMedia(board string, post jx.M, withVideo bool) []jx.M {
	var media []jx.M
	for _, f := range jx.Maps(post, "files") {
		p, t := jx.Str(f, "path"), jx.Str(f, "thumbnail")
		if dvachMediaPathMatch(board, p, dvachImagePathRe) {
			media = append(media, jx.M{"image": "https://2ch.hk" + p, "video": ""})
		} else if withVideo && dvachMediaPathMatch(board, p, dvachVideoPathRe) && dvachMediaPathMatch(board, t, dvachThumbPathRe) {
			media = append(media, jx.M{"image": "https://2ch.hk" + t, "video": "https://2ch.hk" + p})
		}
	}
	return media
}

var dvachRefRe = regexp.MustCompile(`>>\d+(\s*\((?:OP|You)\))?`)

func DvachPostText(post jx.M) string {
	raw := jx.Str(post, "comment")
	if !jx.Has(post, "comment") {
		raw = jx.Str(post, "subject")
	}
	return collapseSpaces(dvachRefRe.ReplaceAllString(CleanHTMLText(raw), ""))
}

func DvachThreadTitle(subject, thread string) string {
	t := strings.NewReplacer("[", "", "]", "").Replace(CleanHTMLText(subject))
	if t == "" {
		return "#" + thread
	}
	if runeLen(t) > config.DvachThreadTitleMax {
		return strings.TrimRight(trimRunes(t, config.DvachThreadTitleMax-1), " ") + "…"
	}
	return t
}

// DvachThreadState — alive | gone (только 404) | unknown; posts — посты живого треда.
func (a *App) DvachThreadState(board, thread string) (string, []jx.M) {
	if !IsValidDvachBoard(board) || !IsValidDvachID(thread) {
		return "unknown", nil
	}
	body, status, _ := a.HTTPGetStatus("https://2ch.hk/"+url.PathEscape(board)+"/res/"+url.PathEscape(thread)+".json", 20*time.Second, nil)
	if status == 404 {
		return "gone", nil
	}
	if status != 200 {
		return "unknown", nil
	}
	list := DvachThreadPosts(jx.Unmarshal(body))
	if len(list) == 0 {
		return "unknown", nil
	}
	return "alive", list
}

// DvachThreadDeadReason — тред закрыт, пустой или молчит дольше SourceStaleDays.
func DvachThreadDeadReason(t jx.M, at int64) string {
	if at == 0 {
		at = now()
	}
	if jx.Bool(t, "closed") {
		return "тред закрыт"
	}
	if n := jx.Int(t, "posts_count"); n < config.DvachThreadMinPosts {
		return fmt.Sprintf("в треде всего %d постов", n)
	}
	if last := jx.Int(t, "lasthit"); last > 0 {
		if days := (at - last) / config.DaySeconds; days > config.SourceStaleDays {
			return fmt.Sprintf("в тред не писали %d дн", days)
		}
	}
	return ""
}

func DvachThreadIsAlive(t jx.M, at int64) bool {
	if at == 0 {
		at = now()
	}
	last := jx.Int(t, "lasthit")
	return DvachThreadDeadReason(t, at) == "" && last > 0 && at-last <= config.DvachThreadAliveHours*3600
}

var dataNumRe = regexp.MustCompile(`data-num="(\d+)"`)

// DvachThreadEngagement — активность постов треда: ответы, позиция, размер и скорость треда против медиан доски.
func DvachThreadEngagement(posts []jx.M, catalogThreads []jx.M) map[string]jx.M {
	if len(posts) == 0 {
		return map[string]jx.M{}
	}
	replies := map[string]int{}
	for _, p := range posts {
		if jx.Bool(p, "op") {
			continue
		}
		seen := map[string]bool{}
		for _, m := range dataNumRe.FindAllStringSubmatch(jx.Str(p, "comment"), -1) {
			if !seen[m[1]] && m[1] != jx.Str(p, "num") {
				seen[m[1]] = true
				replies[m[1]]++
			}
		}
	}
	t := now()
	var vel, counts []float64
	for _, th := range catalogThreads {
		hours := 24.0
		if ts := jx.Int(th, "timestamp"); ts > 0 {
			hours = math.Max(1, float64(t-ts)/3600)
		}
		vel = append(vel, float64(jx.Int(th, "posts_count"))/hours)
		counts = append(counts, float64(jx.Int(th, "posts_count")))
	}
	first, last := jx.Int(posts[0], "timestamp"), jx.Int(posts[len(posts)-1], "timestamp")
	var hours any
	if first > 0 && last > 0 {
		hours = math.Round(math.Max(1, float64(last-first)/3600)*10) / 10
	}
	files := 0
	for _, p := range posts {
		files += len(jx.List(p, "files"))
	}
	var medVel, medPosts any
	if m := Median(vel); m != nil {
		medVel = math.Round(*m*100) / 100
	}
	if m := Median(counts); m != nil {
		medPosts = *m
	}
	out := map[string]jx.M{}
	for i, p := range posts {
		n := jx.Str(p, "num")
		var views any
		if jx.Has(p, "views") {
			views = jx.Int(p, "views")
		}
		out[n] = jx.M{"v": 1, "source": "dvach", "at": t, "is_op": i == 0, "index": i, "posts_after": len(posts) - i - 1, "replies": replies[n],
			"post_views": views, "thread_posts": len(posts), "thread_hours": hours, "thread_files": files,
			"board_median_thread_posts": medPosts, "board_median_velocity": medVel}
	}
	return out
}

// ---- Тематические теги досок Двача ----

const DvachAdultTag = "18+"

var dvachBoardTags = map[string][]string{
	"b": {"юмор", "мемы", "приколы", "бред", "треш"}, "a": {"аниме", "японская культура", "манга"}, "bi": {"велосипеды", "спорт", "транспорт"},
	"biz": {"бизнес", "деньги", "финансы", "предпринимательство"}, "bo": {"книги", "литература", "чтение"}, "c": {"комиксы", "мультфильмы", "мультики", "анимация"},
	"dev": {"девушки", "общение", "отношения"}, "em": {"путешествия", "эмиграция", "другие страны"}, "ew": {"апокалипсис", "конец света", "выживание"},
	"fa": {"мода", "стиль", "одежда", "красота"}, "fiz": {"спорт", "фитнес", "тренировки", "бодибилдинг", "здоровье"}, "fl": {"языки", "иностранные языки", "образование"},
	"ftb": {"футбол", "спорт"}, "hh": {"хип-хоп", "рэп", "музыка"}, "hi": {"история", "наука"}, "hw": {"железо", "компьютеры", "техника", "гаджеты"},
	"me": {"медицина", "здоровье"}, "mg": {"магия", "эзотерика", "мистика"}, "mlp": {"my little pony", "пони", "мультфильмы", "фэндом"},
	"mo": {"мотоциклы", "байки", "транспорт"}, "ne": {"животные", "природа", "кошки", "собаки", "питомцы", "котики"}, "ph": {"философия"},
	"po": {"политика", "новости"}, "pr": {"программирование", "it", "айти", "разработка"}, "psy": {"психология", "психиатрия", "психическое здоровье"},
	"ra": {"радиотехника", "электроника", "техника"}, "re": {"религия"}, "s": {"программы", "софт", "компьютеры", "it"},
	"sf": {"фантастика", "научная фантастика", "книги", "кино"}, "sci": {"наука", "научпоп"}, "sn": {"паранормальное", "мистика", "крипота", "ужасы"},
	"sp": {"спорт"}, "spc": {"космос", "астрономия", "наука"}, "tr": {"транспорт", "авиация", "самолёты", "поезда"}, "tv": {"сериалы", "кино", "тв"},
	"un": {"образование", "учёба", "университет"}, "w": {"оружие"}, "wh": {"warhammer", "настольные игры", "миниатюры"},
	"wm": {"военная техника", "армия", "оружие", "война"}, "di": {"еда", "кулинария", "готовка"}, "de": {"дизайн", "графика"},
	"diy": {"хобби", "рукоделие", "своими руками", "мастерская"}, "dom": {"дом", "ремонт", "строительство", "интерьер"}, "izd": {"творчество", "литература", "графомания"},
	"mus": {"музыка", "музыканты", "музыкальные инструменты"}, "pa": {"живопись", "рисование", "искусство", "арт"}, "p": {"фотография", "фото"},
	"wp": {"обои", "красивые картинки", "пейзажи", "арт"}, "td": {"3d", "трёхмерная графика", "графика"}, "bg": {"настольные игры", "игры"},
	"cg": {"консоли", "видеоигры", "игры"}, "mc": {"minecraft", "майнкрафт", "видеоигры", "игры"}, "mmo": {"mmo", "онлайн-игры", "видеоигры", "игры"},
	"tes": {"the elder scrolls", "skyrim", "видеоигры", "игры"}, "vg": {"видеоигры", "игры", "гейминг"}, "wr": {"ролевые игры", "текстовые игры", "игры"},
	"aa": {"аниме", "арт", "аниме-арт"}, "fd": {"фэндом", "аниме"}, "ja": {"японская культура", "япония", "аниме"}, "ma": {"манга", "аниме", "комиксы"},
	"to": {"touhou", "аниме", "видеоигры"}, "d": {"обсуждение двача"}, "fag": {"18+", "лгбт"}, "soc": {"общение", "знакомства"}, "r": {"просьбы"},
	"gg": {"18+", "девушки", "эротика", "фап"}, "sex": {"18+", "секс", "отношения", "фап", "эротика"}, "web": {"веб-разработка", "сайты", "it"},
	"gd": {"геймдев", "разработка игр", "видеоигры"}, "mov": {"кино", "фильмы"}, "rf": {"общение"}, "br": {"барахолка", "покупки"}, "wrk": {"работа", "карьера"},
	"mu": {"музыка"}, "trv": {"путешествия", "туризм", "отдых"}, "au": {"автомобили", "машины", "авто", "транспорт"}, "asylum": {"общение"},
	"fs": {"фэнтези", "книги"}, "hc": {"18+", "порно"}, "mobi": {"смартфоны", "мобильные приложения", "гаджеты"}, "out": {"активный отдых", "туризм", "походы", "природа"},
	"cc": {"криптовалюта", "биткоин", "финансы"}, "media": {"анимация", "видео", "медиа"}, "zog": {"теории заговора", "конспирология"},
	"jsf": {"японская мода", "мода", "стиль"}, "sw": {"звёздные войны", "star wars", "кино", "фантастика"}, "law": {"право", "закон", "юриспруденция"},
	"m": {"меха", "роботы", "аниме"}, "wow": {"world of warcraft", "видеоигры", "игры"}, "cute": {"милое", "милота", "котики", "животные"},
	"se": {"самообразование", "образование", "саморазвитие"}, "alco": {"18+", "алкоголь", "напитки"}, "brg": {"браузерные игры", "игры"}, "asmr": {"asmr", "релакс"},
	"dr": {"дневники", "личное"}, "socionics": {"соционика", "психология"}, "fi": {"рыбалка", "хобби", "природа"}, "vape": {"18+", "вейп", "курение"},
	"gsg": {"стратегии", "grand strategy", "видеоигры"}, "kpop": {"k-pop", "кпоп", "музыка", "корея"}, "news": {"новости", "политика"}, "v": {"видеоигры", "игры", "гейминг"},
	"o": {"рисование", "арт", "творчество"}, "2d": {"аниме", "общение"}, "ch": {"чаты", "общение"}, "int": {"международное общение", "иностранцы"},
	"math": {"математика", "наука"}, "es": {"бесконечное лето", "визуальные новеллы", "аниме"}, "hry": {"ютуб", "блогеры", "интернет-культура"},
	"whn": {"warhammer", "настольные игры"}, "ai": {"искусственный интеллект", "нейросети", "it", "технологии"}, "gacha": {"гача-игры", "мобильные игры", "видеоигры", "аниме"},
	"man": {"мужское", "саморазвитие", "отношения"},
}

func DvachBoardTags(board string) []string { return dvachBoardTags[board] }

// DvachBoardTagMap — все теги досок (для подбора досок по теме).
func DvachBoardTagMap() map[string][]string { return dvachBoardTags }
