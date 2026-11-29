package posta

import (
	"strings"

	"posta/internal/jx"
)

// NewsSites — проверенные ленты RSS новостных и тематических сайтов (темы — названия новой карты тем).
var NewsSites = []struct {
	ID, Name string
	Topics   []string
}{
	{"https://vc.ru/rss", "vc.ru", []string{"Предпринимательство", "Маркетинг и реклама", "Технологии"}},
	{"https://dtf.ru/rss", "dtf.ru", []string{"ПК и консоли", "Мобильные игры", "Игры"}},
	{"https://habr.com/ru/rss/articles/", "habr.com", []string{"Программирование", "Нейросети", "Технологии"}},
	{"https://rssexport.rbc.ru/rbcnews/news/30/full.rss", "rbc.ru", []string{"Экономика", "Личные финансы и налоги", "Мировые новости"}},
	{"https://lenta.ru/rss", "lenta.ru", []string{"Новости России и городов", "Мировые новости", "Политика"}},
	{"https://ria.ru/export/rss2/archive/index.xml", "ria.ru", []string{"Политика", "Мировые новости"}},
	{"https://tass.ru/rss/v2.xml", "tass.ru", []string{"Мировые новости", "Политика", "Экономика"}},
	{"https://3dnews.ru/news/rss/", "3dnews.ru", []string{"Гаджеты", "Железо и сборки ПК"}},
	{"https://www.sports.ru/rss/main.xml", "sports.ru", []string{"Футбол", "Спорт"}},
	{"https://www.vedomosti.ru/rss/news", "vedomosti.ru", []string{"Экономика", "Инвестиции и трейдинг"}},
	{"https://nplus1.ru/rss", "nplus1.ru", []string{"Космос", "Интересные факты", "Физика и математика"}},
	{"https://forklog.com/feed", "forklog.com", []string{"Криптовалюта"}},
	{"https://lifehacker.ru/feed/", "lifehacker.ru", []string{"Психология", "Медицина"}},
	{"https://realty.ria.ru/export/rss2/index.xml", "realty.ria.ru", []string{"Недвижимость"}},
	{"https://www.kolesa.ru/export/rss.xml", "kolesa.ru", []string{"Автомобили"}},
	{"https://www.zr.ru/rss-news/", "zr.ru", []string{"Автомобили"}},
	{"https://smart-lab.ru/rss/index/", "smart-lab.ru", []string{"Инвестиции и трейдинг"}},
	{"https://www.ixbt.com/export/rss.xml", "ixbt.com", []string{"Гаджеты", "Технологии"}},
	{"https://naked-science.ru/feed", "naked-science.ru", []string{"Космос", "История", "Интересные факты"}},
	{"https://www.kinonews.ru/rss/", "kinonews.ru", []string{"Фильмы", "Сериалы"}},
	{"https://1000.menu/feed/news", "1000.menu", []string{"Еда", "Рецепты"}},
}

// NewsSitesSeed — засев каталога лентами сайтов; повторный запуск ничего не дублирует.
func (a *App) NewsSitesSeed() (jx.M, error) {
	counts := jx.M{"added": 0, "topics": 0, "updated": 0}
	_, err := a.UpdateCatalog(a.ctxOrBg(), func(d *SourceDB) bool {
		for _, s := range NewsSites {
			found := false
			for _, e := range d.RSS {
				if !strings.EqualFold(jx.Str(e, "id"), s.ID) {
					continue
				}
				found = true
				have := jx.Strs(e, "topics")
				var missing []string
				for _, t := range s.Topics {
					if !contains(have, t) {
						missing = append(missing, t)
					}
				}
				e["topics"] = append(have, missing...)
				e["news"], e["max_age_hours"] = true, NewsSiteMaxAgeHours
				counts["topics"] = jx.ToInt(counts["topics"]) + int64(len(missing))
				if len(missing) > 0 {
					counts["updated"] = jx.ToInt(counts["updated"]) + 1
				}
			}
			if !found {
				d.RSS = append(d.RSS, jx.M{"id": s.ID, "name": s.Name, "topics": s.Topics, "news": true, "max_age_hours": NewsSiteMaxAgeHours})
				counts["added"] = jx.ToInt(counts["added"]) + 1
			}
		}
		return true
	})
	return counts, err
}
