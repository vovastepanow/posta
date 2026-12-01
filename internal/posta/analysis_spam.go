package posta

import (
	"net/url"
	"regexp"
	"strings"

	"posta/internal/jx"
)

// IsSpamContent rejects empty material and explicit advertising labels. Topic
// words and a screenshot format are not evidence of spam: the mandatory
// advertising verdict handles promotion in context.
func IsSpamContent(caption, description string) bool {
	return strings.TrimSpace(caption+" "+description) == "" || explicitAdText(caption)
}

// Hard rejection is reserved for actual disclosure and unmistakable standalone
// offers. The same words in a case study, news story or quotation are not proof.
var (
	adHashtagRe      = regexp.MustCompile(`(?im)(?:^|[ \t])#реклама(?:[ \t]+#[\p{L}\p{N}_]+)*[ \t]*$`)
	adDisclosureRe   = regexp.MustCompile(`(?im)^[ \t]*(?:на правах рекламы|партн[её]рский материал|спонсорский материал|рекламная интеграция|реклама)[ \t]*[.!]?[ \t]*$`)
	adLabeledOfferRe = regexp.MustCompile(`(?im)^[ \t]*реклама[ \t]*:[^\n]*(?:подписывайтесь|купите|закажите|оформите|переходите)[^\n]*$`)
	adAdvertiserRe   = regexp.MustCompile(`(?im)^[ \t]*(?:#?реклама|рекламодатель)[.!: \t|—–-]+(?:ооо|ао|пао|ип)[ \t]+[^\n]{1,180}(?:инн|erid)[ \t:=№]+[0-9a-z]{6,}\b`)
	adEridRe         = regexp.MustCompile(`(?im)^[ \t]*erid[ \t]*[:=][ \t]*[a-z0-9]{3,}[ \t]*[.;]?[ \t]*$`)
	adOfferRe        = regexp.MustCompile(`(?i)^[ \t]*(?:скидка[ \t]+[0-9]{1,3}[ \t]*%[ \t]+по[ \t]+промокоду(?:[ \t]+[a-z0-9_-]+)?|подписывайтесь[ \t]+на[ \t]+наш[ \t]+канал|казино[ \t]+бесплатно|остав(?:ьте|или)[ \t]+заявку[ \t]+на[ \t]+получение[ \t]+(?:бесплатной[ \t]+)?карты|оформите[ \t]+(?:бесплатную[ \t]+)?(?:карту|кредит|займ))[ \t]*[.!?]?[ \t]*$`)
	adServiceOfferRe = regexp.MustCompile(`(?im)^[ \t]*(?:ну[ \t]+а[ \t]+)?если[ \t]+хотите[^\n]{0,100}(?:реклам|продвижен)[^\n]{0,100}[ \t]+(?:то[ \t]+)?пишите[ \t]+мне(?:[[:space:][:punct:]]|$)`)
)

func explicitAdText(text string) bool {
	text = strings.TrimSpace(text)
	return adHashtagRe.MatchString(text) || adDisclosureRe.MatchString(text) ||
		adEridRe.MatchString(text) || adAdvertiserRe.MatchString(text) || adLabeledOfferRe.MatchString(text) || adOfferRe.MatchString(text) || adServiceOfferRe.MatchString(text)
}

// PostIsAdvertisement checks original material and platform metadata, not
// the model's generated description, which may simply mention advertising.
func PostIsAdvertisement(item jx.M) bool {
	if item["advertising"] == true {
		return true
	}
	for _, field := range []string{"text", "title"} {
		if explicitAdText(jx.Str(item, field)) {
			return true
		}
	}
	for _, field := range []string{"url", "source_url"} {
		parsed, err := url.Parse(jx.Str(item, field))
		if err == nil && (parsed.Hostname() == "pikabu.ru" || strings.HasSuffix(parsed.Hostname(), ".pikabu.ru")) && (parsed.Query().Get("from") == "cpm" || parsed.Query().Has("cpm_token")) {
			return true
		}
	}
	return false
}
