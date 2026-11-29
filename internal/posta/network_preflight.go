package posta

import (
	"fmt"
	"os"
	"strings"
)

func (n *Network) textLimit(withMedia bool) int {
	l := n.TextLimit[1]
	if withMedia {
		l = n.TextLimit[0]
	}
	if l == 0 {
		return 4096
	}
	return l
}

func kindName(kind string) string {
	switch kind {
	case "video":
		return "видео"
	case "animation":
		return "GIF"
	case "audio":
		return "аудио"
	case "document":
		return "документ"
	case "voice":
		return "голосовое сообщение"
	}
	return "картинка"
}

// NetworkPreflight — до скачивания: текст по лимиту ресурса, виды файлов по реестру.
func (a *App) NetworkPreflight(platform, text string, kinds []string) (int, []string, error) {
	n := a.network(platform)
	if n == nil {
		return 0, nil, Bad("Неизвестная соцсеть: %s.", platform)
	}
	return networkPreflight(n, text, kinds)
}

func networkPreflight(n *Network, text string, kinds []string) (int, []string, error) {
	platform := n.Key
	if limit := n.textLimit(len(kinds) > 0); runeLen(text) > limit {
		return 0, nil, Bad("%s: текст длиннее %d символов — сократите его.", n.Title, limit)
	}
	kept, videos := 0,0
	skipped := []string{}
	for _, k := range kinds {
		if k == "image" {
			k = "photo"
		}
		switch {
		case !contains(n.Kinds, k):
			skipped = append(skipped, kindName(k)+": "+n.Title+" такой вид не принимает")
		case platform == "tumblr" && k == "video" && videos >= 1:
			skipped = append(skipped,"Tumblr: в одном посте допускается только одно загружаемое видео")
		case kept >= max(n.MediaMax, 0):
			skipped = append(skipped, fmt.Sprintf("%s: больше %d файлов для %s", kindName(k), n.MediaMax, n.Title))
		default:
			kept++
			if k=="video"{videos++}
		}
	}
	if platform=="max" { if err:=maxAttachmentKindsCheck(kinds);err!=nil{return 0,nil,err} }
	if platform=="facebook" && len(kinds)>1 {for _,kind:=range kinds{if kind=="video"{return 0,nil,Bad("Facebook: допустим фотоальбом либо одно видео, без смешивания.")}}}
	if platform=="x" && len(kinds)>1 {for _,kind:=range kinds{if kind!="photo"&&kind!="image"{return 0,nil,Bad("X: допустимы до четырёх фотографий либо одно видео/GIF, без смешивания.")}}}
	if (platform == "youtube" || platform == "pinterest" || platform == "instagram") && kept == 0 {
		return 0, nil, Bad("%s: необходим поддерживаемый медиафайл.", n.Title)
	}
	if platform == "youtube" || platform == "pinterest" {
		title, _ := titleAndBody(text)
		if runeLen(title) > 100 {
			return 0, nil, Bad("%s: первая строка (заголовок) длиннее 100 символов.", n.Title)
		}
	}
	if kept == 0 && strings.TrimSpace(text) == "" {
		return 0, nil, Bad("%s: в посте нет ни подходящих файлов, ни текста.", n.Title)
	}
	return kept, skipped, nil
}

func networkFitMedia(n *Network, media []Prepared) ([]Prepared, []string) {
	var kept []Prepared
	skipped := []string{}
	for _, f := range media {
		st, err := os.Stat(f.Path)
		var size int64
		if err == nil {
			size = st.Size()
		}
		switch {
		case err != nil || !st.Mode().IsRegular() || size <= 0:
			skipped = append(skipped, kindName(f.Kind)+": файл отсутствует или пуст")
		case !contains(n.Kinds, f.Kind):
			skipped = append(skipped, kindName(f.Kind)+": "+n.Title+" такой вид не принимает")
		case n.MaxBytes[f.Kind] > 0 && size > n.MaxBytes[f.Kind]:
			skipped = append(skipped, kindName(f.Kind)+": больше лимита "+n.Title)
		case len(kept) >= n.MediaMax:
			skipped = append(skipped, fmt.Sprintf("%s: больше %d файлов для %s", kindName(f.Kind), n.MediaMax, n.Title))
		default:
			kept = append(kept, f)
		}
	}
	return kept, skipped
}

// NetworkDeliveryPreflight rejects an incompatible target variant instead of
// silently deleting attachments. The user may explicitly edit the variant.
func (a *App) NetworkDeliveryPreflight(platform, text string, kinds []string) error {
	n := a.network(platform)
	if n == nil {
		return Bad("Неизвестная соцсеть: %s.", platform)
	}
	return networkDeliveryPreflight(n, text, kinds)
}

func networkDeliveryPreflight(n *Network, text string, kinds []string) error {
	_, skipped, err := networkPreflight(n, text, kinds)
	if err != nil {
		return err
	}
	if len(skipped) > 0 {
		return Bad("Не все вложения поддерживаются: %s. Измените состав поста для этой площадки.", strings.Join(skipped, "; "))
	}
	return nil
}

func (a *App) NetworkPreparedPreflight(platform, text string, media []Prepared) error {
	n, err := a.NetworkFor(platform)
	if err != nil {
		return err
	}
	if err := networkDeliveryPreflight(n, text, PreparedKinds(media)); err != nil {
		return err
	}
	if platform=="tumblr" {
		for _,f:=range media{if f.Kind=="video" && (f.Duration<=0 || f.Duration>600){return Bad("Tumblr: длительность видео должна быть известна и не превышать 10 минут.")}}
	}
	_, skipped := networkFitMedia(n, media)
	if len(skipped) > 0 {
		return Bad("Не все вложения можно отправить: %s.", strings.Join(skipped, "; "))
	}
	return nil
}

func titleAndBody(text string) (string, string) {
	t, b, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(t), strings.TrimSpace(b)
}
