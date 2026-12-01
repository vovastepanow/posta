package posta

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/llm"
)

const (
	topicParentFallbackMin    = 3
	topicTitleMax             = config.TopicMaxLength
	TopicProfileVersion       = 10 // complete albums and revision-bound editorial verdicts
	topicProfileFallbackRetry = 3600
	TopicComplaintExamples    = 8
)

// TopicProfile — профиль темы от умной модели: критерии, вопрос, план поиска. Идёт во все промпты темы.
type TopicProfile struct {
	OpenIntent string   `json:"open_intent,omitempty"` // exact intent for newly generated criteria
	Criteria   string   `json:"criteria"`
	Exclude    string   `json:"exclude"`
	Question   string   `json:"question"`
	Queries    []string `json:"queries"`
	Telegram   []string `json:"telegram"`
	V          int      `json:"v"`
	Smart      bool     `json:"smart"`
	At         int64    `json:"at"`
	Complaints int      `json:"complaints"`
	Keywords   []string `json:"keywords"`
}

// Topic — тема реестра.
type Topic struct {
	ID         string        `json:"id"`
	Title      string        `json:"title"`
	Scope      string        `json:"scope"` // broad | narrow
	Parent     *string       `json:"parent"`
	Aliases    []string      `json:"aliases"`
	About      string        `json:"about"`
	Classified bool          `json:"classified"`
	Smart      bool          `json:"smart"` // описана умной моделью
	Profile    *TopicProfile `json:"profile"`
	Manual     bool          `json:"manual"` // место темы поправил пользователь
	CreatedAt  int64         `json:"created_at"`
	Key        string        `json:"key"` // ключ из дерева
	Format     *TopicFormat  `json:"format"`
	Seed       bool          `json:"seed"`
	NSFW       bool          `json:"nsfw"`
	Group      string        `json:"group"`
	Hint       string        `json:"hint"`
	Entities   []string      `json:"entities"`
	Queries    []string      `json:"queries"`
}

func (t *Topic) ParentID() string {
	if t.Parent == nil {
		return ""
	}
	return *t.Parent
}

var (
	topicNormRe = regexp.MustCompile(`[^\p{L}\p{N}\s-]+`)
	topicIDRe   = regexp.MustCompile(`^t(?:[0-9a-f]{8}|[0-9a-f]{32})$`)
	topicKeyRe  = regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)?$`)
	quotesRepl  = strings.NewReplacer("«", "", "»", "", `"`, "", "“", "", "”", "")
)

// TopicNorm — нижний регистр, ё → е, без знаков и лишних пробелов.
func TopicNorm(text string) string {
	t := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(text)), "ё", "е")
	return collapseSpaces(topicNormRe.ReplaceAllString(t, " "))
}

func TopicIDFor(title string) string {
	h := sha1.Sum([]byte(TopicNorm(title)))
	return "t" + hex.EncodeToString(h[:])[:8]
}

func TopicTitleCase(text string) string {
	t := collapseSpaces(quotesRepl.Replace(text))
	if t == "" {
		return ""
	}
	r := []rune(t)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// shortList — короткие строки без пустых и повторов (первое написание остаётся).
func shortList(list []string, limit int) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range list {
		v = trimRunes(strings.TrimSpace(v), 60)
		if v == "" || seen[TopicNorm(v)] {
			continue
		}
		seen[TopicNorm(v)] = true
		out = append(out, v)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// NormalizeTopicEntry — тема в порядке; пустое название — nil.
func NormalizeTopicEntry(e *Topic) *Topic {
	if e == nil || strings.TrimSpace(e.Title) == "" {
		return nil
	}
	t := *e
	t.Title = trimRunes(TopicTitleCase(e.Title), topicTitleMax)
	if e.Key == "" && e.Manual {
		t.Title = normalizeSearchIntent(e.Title)
	}
	aliases := []string{}
	seen := map[string]bool{TopicNorm(t.Title): true}
	for _, a := range e.Aliases {
		a = strings.TrimSpace(a)
		if a == "" || seen[TopicNorm(a)] {
			continue
		}
		seen[TopicNorm(a)] = true
		aliases = append(aliases, trimRunes(a, 80))
		if len(aliases) >= 30 {
			break
		}
	}
	t.Aliases = aliases
	if t.Scope != "broad" && t.Scope != "narrow" {
		t.Scope = "narrow"
	}
	if !topicIDRe.MatchString(t.ID) {
		t.ID = TopicIDFor(t.Title)
		if t.Key == "" && t.Manual {
			t.ID = openSearchProfileID(t.Title)
		}
	}
	if t.Parent == nil || !topicIDRe.MatchString(*t.Parent) {
		t.Parent = nil
	}
	t.About = trimRunes(strings.TrimSpace(t.About), 200)
	t.Profile = cleanProfile(t.Profile)
	if t.CreatedAt == 0 {
		t.CreatedAt = now()
	}
	if !topicKeyRe.MatchString(t.Key) {
		t.Key = ""
	}
	t.Format = cleanFormat(t.Format)
	t.Group = trimRunes(strings.TrimSpace(t.Group), 60)
	t.Hint = trimRunes(strings.TrimSpace(t.Hint), 120)
	t.Entities = shortList(t.Entities, 30)
	t.Queries = shortList(t.Queries, 20)
	return &t
}

// ---- Формат темы ----

var TopicFormatDefault = TopicFormat{Media: "required", Text: "optional", Judge: "both", MinText: 120, Kinds: []string{}}

func cleanFormat(f *TopicFormat) *TopicFormat {
	if f == nil {
		return nil
	}
	out := TopicFormat{}
	if f.Media == "required" || f.Media == "optional" {
		out.Media = f.Media
	}
	if f.Text == "required" || f.Text == "optional" {
		out.Text = f.Text
	}
	if f.Judge == "image" || f.Judge == "text" || f.Judge == "both" {
		out.Judge = f.Judge
	}
	if f.MinText > 0 {
		out.MinText = min(2000, f.MinText)
	}
	for _, k := range f.Kinds {
		if config.IsContentFormat(k) {
			out.Kinds = append(out.Kinds, k)
		}
	}
	if out.Media == "" && out.Text == "" && out.Judge == "" && out.MinText == 0 && len(out.Kinds) == 0 {
		return nil
	}
	return &out
}

func mergeFormat(base TopicFormat, f *TopicFormat) TopicFormat {
	if f == nil {
		return base
	}
	if f.Media != "" {
		base.Media = f.Media
	}
	if f.Text != "" {
		base.Text = f.Text
	}
	if f.Judge != "" {
		base.Judge = f.Judge
	}
	if f.MinText > 0 {
		base.MinText = f.MinText
	}
	if len(f.Kinds) > 0 {
		base.Kinds = f.Kinds
	}
	return base
}

// treeFormat — формат ветки или листа дерева по ключу.
// Only historical comparison tests install this callback.
var legacyTreeFormat func(string) *TopicFormat

func treeFormat(key string) *TopicFormat {
	if legacyTreeFormat != nil {
		return legacyTreeFormat(key)
	}
	return nil
}

// TopicFormatOf — формат темы: свой, иначе у родителя, иначе умолчание; поверх — правка пользователя.
func (u *U) TopicFormatOf(topic string) TopicFormat {
	base := TopicFormatDefault
	if u.openProfilesEnabled() {
		base.Media = "optional"
		if u.ID != "" {
			if own := u.topicFormatOverride(topic); own != nil {
				return mergeFormat(base, own)
			}
		}
		return base
	}
	parts := TopicParts(topic)
	if len(parts) == 1 {
		topic = parts[0]
	}
	for e := u.TopicLookup(topic); e != nil; e = u.TopicParent(e) {
		f := cleanFormat(e.Format)
		if f == nil {
			f = treeFormat(e.Key)
		}
		if f != nil {
			base = mergeFormat(TopicFormatDefault, f)
			break
		}
	}
	if u != nil && u.ID != "" {
		if own := u.topicFormatOverride(topic); own != nil {
			return mergeFormat(base, own)
		}
	}
	return base
}

// The old normalized keys discarded punctuation and merged independent
// requests (for example C, C++ and C#). Never read that map in open mode.
func (u *U) topicFormatStorage(topic string) (string, string) {
	if u.openProfilesEnabled() {
		return "topic_formats_v2", literalIntentKey(topic)
	}
	return "topic_formats", TopicNorm(topic)
}

func (u *U) topicFormatOverride(topic string) *TopicFormat {
	field, key := u.topicFormatStorage(topic)
	m := jx.Map(jx.Map(u.settingsRaw(u.Ctx, u.ID), field), key)
	if m == nil {
		return nil
	}
	var f TopicFormat
	if err := jsonRoundTrip(m, &f); err != nil {
		return nil
	}
	return cleanFormat(&f)
}

// TopicsAcceptText — подходят ли этим темам посты без картинки.
func (u *U) TopicsAcceptText(topics []string) bool {
	if !config.TextPostsEnabled {
		return false
	}
	for _, t := range topics {
		if u.TopicFormatOf(t).Media == "optional" {
			return true
		}
	}
	return false
}

// ---- Реестр ----

type topicIndex struct {
	byID      map[string]*Topic
	byNorm    map[string]*Topic
	byLiteral map[string]*Topic
	kids      map[string][]*Topic
	order     []*Topic
}

func TopicNames(e *Topic) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range append([]string{e.Title}, e.Aliases...) {
		n = TopicNorm(n)
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// Explicit meanings for historically overlapping seed aliases. Exact titles
// still take precedence; other ambiguous aliases remain unresolved.
var topicAliasOwners = map[string]string{
	"кулинария": "food", "инвестиции": "finance.invest",
	"техника": "tech", "образование": "science.education", "искусство": "culture.art",
	"манга": "culture.comics", "здоровье": "health",
}

func buildTopicIndex(list []*Topic) *topicIndex {
	idx := &topicIndex{byID: map[string]*Topic{}, byNorm: map[string]*Topic{}, byLiteral: map[string]*Topic{}, kids: map[string][]*Topic{}, order: list}
	for _, e := range list {
		idx.byID[e.ID] = e
		key := openSearchProfileKey(e.Title)
		if _, ok := idx.byLiteral[key]; !ok {
			idx.byLiteral[key] = e
		}
	}
	// Exact titles take priority. An alias shared by multiple topics without
	// an exact-title owner is ambiguous and must not depend on registry order.
	for _, e := range list {
		n := TopicNorm(e.Title)
		if _, exists := idx.byNorm[n]; !exists {
			idx.byNorm[n] = e
		}
	}
	aliases := map[string]*Topic{}
	ambiguous := map[string]bool{}
	for _, e := range list {
		for _, alias := range e.Aliases {
			n := TopicNorm(alias)
			if n == "" {
				continue
			}
			if prev, ok := aliases[n]; ok && prev.ID != e.ID {
				ambiguous[n] = true
			} else {
				aliases[n] = e
			}
		}
		if p := e.ParentID(); p != "" {
			idx.kids[p] = append(idx.kids[p], e)
		}
	}
	for n, e := range aliases {
		if _, isTitle := idx.byNorm[n]; isTitle {
			continue
		}
		if !ambiguous[n] {
			idx.byNorm[n] = e
			continue
		}
		if key := topicAliasOwners[n]; key != "" {
			for _, candidate := range list {
				if candidate.Key == key && contains(TopicNames(candidate), n) {
					idx.byNorm[n] = candidate
					break
				}
			}
		}
	}
	return idx
}

// topicRegistryFromDB — тема по умолчанию всегда есть; темы источников и подборов регистрируются как есть.
func topicRegistryFromDB(d *SourceDB) []*Topic {
	var reg []*Topic
	known := map[string]bool{}
	for _, e := range d.Topics {
		if n := NormalizeTopicEntry(e); n != nil {
			reg = append(reg, n)
			known[openSearchProfileKey(n.Title)] = true
		}
	}
	// Source metadata may register a literal query, never an alias or
	// a derived hierarchy. Preserve IDs of previously stored profiles.
	add := func(title string, createdAt int64) {
		title = normalizeSearchIntent(title)
		key := openSearchProfileKey(title)
		if key == "" || known[key] {
			return
		}
		reg = append(reg, NormalizeTopicEntry(&Topic{
			ID: openSearchProfileID(title), Title: title, Scope: "narrow",
			Classified: true, Smart: true, Manual: true, CreatedAt: createdAt,
		}))
		known[key] = true
	}
	add(config.DefaultTopic, 1)
	var used []string
	for t := range d.DvachTopicBoards {
		used = append(used, t)
	}
	for _, suggestion := range d.Suggestions {
		used = append(used, jx.Str(suggestion, "topic"))
	}
	for _, c := range CatalogKinds {
		for _, e := range *d.List(c.Kind) {
			used = append(used, jx.Strs(e, "topics")...)
		}
	}
	sort.Strings(used)
	for _, title := range used {
		add(title, 0)
	}
	return reg
}

func (a *App) topicIdx() *topicIndex {
	a.catalog.mu.Lock()
	defer a.catalog.mu.Unlock()
	return a.catalog.idx
}

// TopicRegistry — темы по порядку.
func (a *App) TopicRegistry() []*Topic { return a.topicIdx().order }

func (a *App) TopicByID(id string) *Topic { return a.topicIdx().byID[id] }

// TopicLookup — тема по названию или синониму, иначе nil.
func (a *App) TopicLookup(text string) *Topic {
	if a == nil || a.catalog == nil {
		return nil
	}
	if exact := a.exactSearchProfile(text); exact != nil || a.openProfilesEnabled() {
		return exact
	}
	n := TopicNorm(text)
	if n == "" {
		return nil
	}
	return a.topicIdx().byNorm[n]
}

// TopicSave — добавить или заменить тему (по id).
func (a *App) TopicSave(ctx context.Context, e *Topic) (*Topic, error) {
	n := NormalizeTopicEntry(e)
	if n == nil {
		return nil, Bad("Пустое название темы.")
	}
	var conflict bool
	_, err := a.UpdateCatalog(ctx, func(d *SourceDB) bool {
		for i, t := range d.Topics {
			if t.ID == n.ID {
				if a.openProfilesEnabled() && openSearchProfileKey(t.Title) != openSearchProfileKey(n.Title) {
					conflict = true
					return false
				}
				d.Topics[i] = n
				return true
			}
			if a.openProfilesEnabled() && openSearchProfileKey(t.Title) == openSearchProfileKey(n.Title) {
				conflict = true
				return false
			}
		}
		d.Topics = append(d.Topics, n)
		return true
	})
	if err != nil {
		return nil, err
	}
	if conflict {
		return nil, Bad("Конфликт идентификаторов поисковых профилей.")
	}
	return a.TopicByID(n.ID), nil
}

// TopicEnsure registers the literal search profile without a model call.
func (a *App) TopicEnsure(ctx context.Context, text string) *Topic {
	e, _ := a.ensureOpenSearchProfile(ctx, text)
	return e
}

func (a *App) TopicChildren(e *Topic) []*Topic { return a.topicIdx().kids[e.ID] }

func (a *App) TopicParent(e *Topic) *Topic {
	if e == nil || e.Parent == nil {
		return nil
	}
	return a.TopicByID(*e.Parent)
}

// TopicOwnSourceCount — каналов и пабликов, привязанных к самой теме.
func (a *App) TopicOwnSourceCount(e *Topic, d *SourceDB) int {
	if d == nil {
		d = a.Catalog()
	}
	if a.openProfilesEnabled() {
		key := literalIntentKey(e.Title)
		count := 0
		for _, c := range CatalogKinds {
			for _, s := range *d.List(c.Kind) {
				for _, t := range jx.Strs(s, "topics") {
					if literalIntentKey(t) == key {
						count++
						break
					}
				}
			}
		}
		return count
	}
	names := map[string]bool{}
	for _, n := range a.topicResolvedNames(e) {
		names[n] = true
	}
	count := 0
	for _, c := range CatalogKinds {
		for _, s := range *d.List(c.Kind) {
			for _, t := range jx.Strs(s, "topics") {
				if names[TopicNorm(t)] {
					count++
					break
				}
			}
		}
	}
	return count
}

// topicResolvedNames excludes aliases that resolve to another topic or are
// ambiguous, so source matching follows the same rules as topic lookup.
func (a *App) topicResolvedNames(e *Topic) []string {
	var names []string
	for _, n := range TopicNames(e) {
		if owner := a.TopicLookup(n); owner != nil && owner.ID == e.ID {
			names = append(names, n)
		}
	}
	return names
}

// TopicRelatedNorms — нормальные формы тем, источники которых годятся для topic.
func (a *App) TopicRelatedNorms(topic string) map[string]bool {
	key := TopicNorm(topic)
	if a.openProfilesEnabled() {
		return map[string]bool{key: true}
	}
	e := a.TopicLookup(topic)
	if e == nil {
		return map[string]bool{key: true}
	}
	norms := map[string]bool{}
	for _, n := range a.topicResolvedNames(e) {
		norms[n] = true
	}
	if e.Scope == "broad" {
		seen := map[string]bool{e.ID: true}
		var visit func(*Topic)
		visit = func(parent *Topic) {
			for _, c := range a.TopicChildren(parent) {
				if seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				for _, n := range a.topicResolvedNames(c) {
					norms[n] = true
				}
				visit(c)
			}
		}
		visit(e)
	} else if p := a.TopicParent(e); p != nil && a.TopicOwnSourceCount(e, nil) < topicParentFallbackMin {
		for _, n := range a.topicResolvedNames(p) {
			norms[n] = true
		}
	}
	return norms
}

func (a *App) TopicsAreEquivalent(entryTopic, topic string) bool {
	if a.openProfilesEnabled() {
		return literalIntentKey(entryTopic) == literalIntentKey(topic)
	}
	return a.TopicRelatedNorms(topic)[TopicNorm(entryTopic)]
}

func (a *App) TopicSame(x, y string) bool {
	if a.openProfilesEnabled() {
		return literalIntentKey(x) == literalIntentKey(y)
	}
	if TopicNorm(x) == TopicNorm(y) {
		return true
	}
	e, other := a.TopicLookup(x), a.TopicLookup(y)
	return e != nil && other != nil && e.ID == other.ID
}

// TopicBase — тема без уточнения: «первая + вторая» из «тема ? запрос».
func TopicBase(key string) string { return strings.TrimSpace(strings.SplitN(key, " ? ", 2)[0]) }

// TopicQueryOf — уточнение из ключа поиска.
func TopicQueryOf(key string) string {
	parts := strings.SplitN(key, " ? ", 2)
	if len(parts) < 2 {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

// TopicParts — части составной темы «первая + вторая».
func TopicParts(topic string) []string {
	var out []string
	for _, p := range strings.Split(TopicBase(topic), " + ") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var queryTranslit = map[rune]string{'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i", 'й': "y",
	'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f", 'х': "kh",
	'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ы': "y", 'э': "e", 'ю': "yu", 'я': "ya", 'ь': "", 'ъ': ""}

var cyrRe = regexp.MustCompile(`\p{Cyrillic}`)

func translit(w string) string {
	var b strings.Builder
	for _, r := range w {
		if t, ok := queryTranslit[r]; ok {
			b.WriteString(t)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// QueryTextHit — каждое слово уточнения найдено в начале слова текста по основе («тюмень» — «тюмени», «Tyumen»).
func QueryTextHit(text, query string) bool {
	text = strings.ReplaceAll(strings.ToLower(text), "ё", "е")
	for _, word := range strings.Fields(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(query)), "ё", "е")) {
		stems := []string{word}
		if cyrRe.MatchString(word) {
			stems = append(stems, translit(word))
		}
		hit := false
		for _, w := range stems {
			stem := trimRunes(w, max(5, runeLen(w)-2))
			re := regexp.MustCompile(`(?:^|[^\p{L}\p{N}])` + regexp.QuoteMeta(stem))
			if re.MatchString(text) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// TopicPromptContext — тема для промптов: название, что в неё входит, общая тема, другие названия, примеры.
func (a *App) TopicPromptContext(topic string) string {
	if prepared := preparedTopicByTitle(topic); prepared != nil {
		return "«" + prepared.Title + "»: " + prepared.Description + " Перечисленные виды контента — допустимые альтернативы, не обязательные признаки одной публикации."
	}
	if a.openProfilesEnabled() {
		return "«" + normalizeSearchIntent(topic) + "»"
	}
	if parts := TopicParts(topic); len(parts) > 1 {
		var out []string
		for _, p := range parts {
			out = append(out, a.TopicPromptContext(p))
		}
		return strings.Join(out, " и ")
	}
	topic = TopicBase(topic)
	e := a.TopicLookup(topic)
	if e == nil {
		return "«" + topic + "»"
	}
	var notes []string
	if s := strings.TrimRight(e.About, "."); s != "" {
		notes = append(notes, s)
	}
	if e.Hint != "" {
		notes = append(notes, "границы темы: "+e.Hint)
	}
	if p := a.TopicParent(e); p != nil {
		var parents []string
		seen := map[string]bool{e.ID: true}
		for ; p != nil && !seen[p.ID]; p = a.TopicParent(p) {
			seen[p.ID] = true
			parents = append([]string{p.Title}, parents...)
		}
		notes = append(notes, "часть темы «"+strings.Join(parents, " › ")+"»")
	}
	if len(e.Aliases) > 0 {
		notes = append(notes, "ещё называют: "+strings.Join(e.Aliases[:min(4, len(e.Aliases))], ", "))
	}
	if len(e.Entities) > 0 {
		notes = append(notes, "например: "+strings.Join(e.Entities[:min(12, len(e.Entities))], ", "))
	}
	if len(notes) == 0 {
		return "«" + e.Title + "»"
	}
	return "«" + e.Title + "» (" + strings.Join(notes, "; ") + ")"
}

// literalTopicSourceCounts counts each source once per exact intent.
func literalTopicSourceCounts(d *SourceDB) map[string]int {
	counts := map[string]int{}
	for _, c := range CatalogKinds {
		for _, source := range *d.List(c.Kind) {
			seen := map[string]bool{}
			for _, topic := range jx.Strs(source, "topics") {
				key := literalIntentKey(topic)
				if key != "" && !seen[key] {
					counts[key]++
					seen[key] = true
				}
			}
		}
	}
	return counts
}

// TopicsPublic builds the list with one catalog scan rather than one scan
// for every independent query displayed in the UI.
func (u *U) TopicsPublic(profiles []*Topic, d *SourceDB) []jx.M {
	out := make([]jx.M, 0, len(profiles))
	if !u.openProfilesEnabled() {
		for _, e := range profiles {
			out = append(out, u.TopicPublic(e, d))
		}
		return out
	}
	if d == nil {
		d = u.Catalog()
	}
	counts := literalTopicSourceCounts(d)
	for _, e := range profiles {
		out = append(out, u.openTopicPublic(e, counts[literalIntentKey(e.Title)]))
	}
	return out
}

func (u *U) openTopicPublic(e *Topic, own int) jx.M {
	out := jx.M{"id": e.ID, "title": e.Title, "path": e.Title, "scope": "narrow", "nsfw": u.TopicIsRestricted(e.Title), "parent": nil,
		"children": []string{}, "aliases": []string{}, "key": "", "hint": "", "about": "", "own_sources": own,
		"uses_parent_sources": false, "hashtags": jx.M{}, "criteria": "", "exclude": "", "question": "", "profile": nil}
	if p := openProfileCriteria(e); p != nil {
		out["criteria"], out["exclude"], out["question"] = p.Criteria, p.Exclude, p.Question
		out["profile"] = jx.M{"smart": p.Smart, "at": p.At}
	}
	return out
}

// TopicPublic — тема для интерфейса.
func (u *U) TopicPublic(e *Topic, d *SourceDB) jx.M {
	if u.openProfilesEnabled() {
		return u.openTopicPublic(e, u.TopicOwnSourceCount(e, d))
	}
	parent := u.TopicParent(e)
	own := u.TopicOwnSourceCount(e, d)
	var parentOut any
	path := e.Title
	if parent != nil {
		parentOut = jx.M{"id": parent.ID, "title": parent.Title}
		seen := map[string]bool{e.ID: true}
		for p := parent; p != nil && !seen[p.ID]; p = u.TopicParent(p) {
			seen[p.ID] = true
			path = p.Title + " › " + path
		}
	}
	children := []string{}
	for _, c := range u.TopicChildren(e) {
		children = append(children, c.Title)
	}
	out := jx.M{"id": e.ID, "key": e.Key, "nsfw": e.NSFW, "title": e.Title, "scope": e.Scope, "parent": parentOut, "path": path, "about": e.About,
		"aliases": e.Aliases, "hashtags": u.TopicHashtagsPublic(e), "own_sources": own, "uses_parent_sources": parent != nil && own < topicParentFallbackMin,
		"children": children, "hint": e.Hint, "criteria": "", "exclude": "", "question": "", "profile": nil}
	if p := e.Profile; p != nil && p.V == TopicProfileVersion {
		out["criteria"], out["exclude"], out["question"] = p.Criteria, p.Exclude, p.Question
		out["profile"] = jx.M{"smart": p.Smart, "at": p.At}
	}
	return out
}

// TopicIsNSFW — тема 18+ или «Жесть»: её флаг или флаг её общей темы.
func (a *App) TopicIsNSFW(text string) bool {
	for _, part := range TopicParts(text) {
		if restrictedIntentName(part) {
			return true
		}
		if a == nil || a.catalog == nil {
			continue
		}
		e := a.TopicLookup(part)
		if e == nil && a.catalog != nil {
			e = a.topicIdx().byNorm[TopicNorm(part)]
		}
		if e == nil {
			continue
		}
		if e.NSFW {
			return true
		}
		if p := a.TopicParent(e); p != nil && p.NSFW {
			return true
		}
	}
	return false
}

type TopicResolution struct {
	Topic                *Topic
	Matched, Created, AI bool
}

// TopicResolve preserves the user's literal intent. The old forceNew API
// argument is accepted but no longer necessary: aliases cannot merge requests.
func (u *U) TopicResolve(text string, _ bool) TopicResolution {
	text = NormalizeTopic(text)
	if e := u.exactSearchProfile(text); e != nil {
		return TopicResolution{Topic: e}
	}
	e, _ := u.ensureOpenSearchProfile(u.Ctx, text)
	return TopicResolution{Topic: e, Created: e != nil}
}

// ---- Профиль темы ----

func cleanProfile(p *TopicProfile) *TopicProfile {
	if p == nil || strings.TrimSpace(p.Criteria) == "" || strings.TrimSpace(p.Question) == "" {
		return nil
	}
	c := *p
	c.Criteria = trimRunes(strings.TrimSpace(p.Criteria), 300)
	c.Exclude = trimRunes(strings.TrimSpace(p.Exclude), 300)
	c.Question = trimRunes(strings.TrimSpace(p.Question), 200)
	c.Queries = nil
	for _, q := range p.Queries {
		c.Queries = append(c.Queries, trimRunes(strings.TrimSpace(q), 60))
	}
	if len(c.Queries) > 12 {
		c.Queries = c.Queries[:12]
	}
	c.Telegram = nil
	for _, t := range p.Telegram {
		if IsValidTelegramChannel(t) && len(c.Telegram) < 20 {
			c.Telegram = append(c.Telegram, t)
		}
	}
	var kw []string
	seen := map[string]bool{}
	for _, k := range p.Keywords {
		k = strings.ToLower(strings.TrimSpace(k))
		if runeLen(k) >= 3 && !seen[k] {
			seen[k] = true
			kw = append(kw, k)
		}
	}
	if len(kw) > 40 {
		kw = kw[:40]
	}
	c.Keywords = kw
	return &c
}

// Общие имена, которые не берём из имён персонажей: «Никита» найдётся в любом тексте, «Литвинков» — нет.
var topicEntityCommonWords = []string{"влад", "даша", "никита", "николай", "олег", "гена", "руки", "vlad", "dasha", "nikita", "nikolay", "nikolai", "oleg", "gena"}

var wordSplitRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// TopicEntityWords — слова имён персонажей темы (от 4 букв, без общих имён).
func TopicEntityWords(entities []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range entities {
		for _, w := range wordSplitRe.Split(strings.ToLower(name), -1) {
			if runeLen(w) >= 4 && !contains(topicEntityCommonWords, w) && !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
	}
	return out
}

func topicProfileKeywords(entities, model []string) []string {
	out := TopicEntityWords(entities)
	for _, k := range model {
		out = append(out, strings.ToLower(k))
	}
	return uniqueStrings(out)
}

var topicWordEndings = func() []string {
	e := []string{"ами", "ями", "ого", "его", "ому", "ему", "ыми", "ими", "ых", "их", "ой", "ей", "ий", "ый", "ая", "яя", "ое", "ее",
		"ую", "юю", "ов", "ев", "ам", "ям", "ах", "ях", "ом", "ем", "а", "я", "о", "е", "и", "ы", "у", "ю", "ь"}
	sort.SliceStable(e, func(i, j int) bool { return runeLen(e[i]) > runeLen(e[j]) })
	return e
}()

// TopicWordStem — основа слова: одно самое длинное окончание; основа не короче 4 букв.
func TopicWordStem(word string) string {
	w := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(word)), "ё", "е")
	if !cyrRe.MatchString(w) {
		return w
	}
	for _, end := range topicWordEndings {
		if strings.HasSuffix(w, end) {
			stem := strings.TrimSuffix(w, end)
			if runeLen(stem) >= 4 {
				return stem
			}
			return w
		}
	}
	return w
}

var nonWordRe = regexp.MustCompile(`[^\p{L}\d]+`)

// TopicWordsHit — есть ли в тексте слово или фраза из списка (основа каждого слова фразы — подстрока текста).
func TopicWordsHit(text string, words []string) bool {
	text = strings.ReplaceAll(strings.ToLower(text), "ё", "е")
	for _, phrase := range words {
		var stems []string
		for _, w := range nonWordRe.Split(phrase, -1) {
			if runeLen(w) >= 4 {
				stems = append(stems, TopicWordStem(w))
			}
		}
		if len(stems) == 0 {
			continue
		}
		hit := true
		for _, s := range stems {
			if !strings.Contains(text, s) {
				hit = false
				break
			}
		}
		if hit {
			return true
		}
	}
	return false
}

// topicNeighborsHint — контекст соседних тем; они могут пересекаться.
func (a *App) topicNeighborsHint(e *Topic) string {
	p := a.TopicParent(e)
	if p == nil {
		return ""
	}
	var list []string
	for _, c := range a.TopicChildren(p) {
		if c.ID != e.ID {
			list = append(list, "«"+c.Title+"» — "+strings.TrimRight(c.About, "."))
		}
	}
	if len(list) == 0 {
		return ""
	}
	return "Родительская тема: «" + p.Title + "» — " + strings.TrimRight(p.About, ".") + ".\nСоседние темы могут пересекаться с выбранной: " + strings.Join(list, "; ") + ". Наличие соседней темы не исключает выбранную.\n"
}

var yearRe = regexp.MustCompile(`\b(19|20)\d{2}\b`)
var tmeRe = regexp.MustCompile(`(?i)^(https?://)?t\.me/(s/)?`)

func (u *U) topicProfileBuild(e *Topic) *TopicProfile {
	// The stored profile is shared; personal format overrides belong to the
	// user's own selection, not to the definition used by everyone.
	format := (&U{App: u.App}).TopicFormatOf(e.Title)
	neighbors := ""
	if !u.openProfilesEnabled() {
		neighbors = u.topicNeighborsHint(e)
	}
	byText := format.Judge == "text"
	formatHint := "картинки и видео"
	if byText {
		formatHint = "в основном текст; картинка может быть стоковой"
	} else if format.Judge == "both" {
		formatHint = "текст, изображения или видео"
	}
	humor := ""
	if u.TopicIsHumor(e.Title) {
		humor = "Подходит законченная самостоятельная шутка с панчлайном, но не пустой шаблон или реакционная картинка."
	}
	if !u.openProfilesEnabled() && TopicNorm(e.Title) == TopicNorm(config.DefaultTopic) {
		humor += " Для видео нужна одна шутка, не компиляция."
	}
	profilePrompt := u.prompt("topic_profile", map[string]string{"topic": u.TopicPromptContext(e.Title), "format": formatHint, "humor": humor, "neighbors": neighbors})
	if u.openProfilesEnabled() {
		profilePrompt += "\nБуквальный запрос пользователя — единственный предмет подбора. Критерии и примеры лишь поясняют его; не придумывай дополнительные обязательные ограничения, не меняй смысл исключений. Поисковые формулировки могут расширять охват, но не меняют условия допуска."
	}
	list := jx.M{"type": "array", "items": jx.M{"type": "string"}}
	str := jx.M{"type": "string"}
	schema := jx.M{"type": "object", "properties": jx.M{"criteria": str, "exclude": str, "question": str, "keywords": list, "queries": list, "queries_en": list, "telegram": list},
		"required": []string{"criteria", "exclude", "question", "keywords", "queries", "queries_en", "telegram"}}
	resp, err := u.LLM.Generate(u.Ctx, &llm.Request{Role: llm.RoleSmart, Prompt: profilePrompt, Schema: schema, MaxTokens: 700, Temperature: 0.3, UserID: u.ID, Private: u.TopicIsRestricted(e.Title)})
	if err != nil {
		return nil
	}
	a := llm.DecodeJSON(resp.Text)
	if a == nil || strings.TrimSpace(jx.Str(a, "criteria")) == "" {
		return nil
	}
	question := strings.TrimSpace(jx.Str(a, "question"))
	var kw []string
	for _, k := range jx.Strs(a, "keywords") {
		if k = strings.ToLower(strings.TrimSpace(k)); runeLen(k) >= 3 {
			kw = append(kw, k)
		}
	}
	entities := e.Entities
	seedQueries := e.Queries
	if u.openProfilesEnabled() {
		entities, seedQueries = nil, nil
	}
	kw = topicProfileKeywords(entities, uniqueStrings(kw))
	queries := []string{}
	seen := map[string]bool{}
	addQ := func(q string) {
		key := ""
		if u.openProfilesEnabled() {
			q = cleanOpenProfileQuery(q)
			key = literalIntentKey(q)
		} else {
			q = DiscoveryCleanQuery(q)
			key = TopicNorm(q)
		}
		if q != "" && !seen[key] {
			seen[key] = true
			queries = append(queries, q)
		}
	}
	for _, q := range seedQueries {
		addQ(q)
	}
	for _, q := range append(jx.Strs(a, "queries"), jx.Strs(a, "queries_en")...) {
		if !u.openProfilesEnabled() && yearRe.MatchString(q) {
			continue
		}
		if !u.openProfilesEnabled() && len(kw) > 0 {
			ok := false
			for _, k := range kw {
				if strings.Contains(strings.ToLower(q), k) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		addQ(q)
	}
	if !strings.Contains(question, "?") {
		question = "Соответствует ли эта публикация всем условиям запроса «" + e.Title + "»?"
	}
	var tg []string
	for _, h := range jx.Strs(a, "telegram") {
		tg = append(tg, tmeRe.ReplaceAllString(strings.TrimLeft(strings.TrimSpace(h), "@"), ""))
	}
	smart := resp.Provider == "openrouter" || !u.LLM.Settings().FastOnly
	intent := ""
	if u.openProfilesEnabled() {
		intent = openSearchProfileKey(e.Title)
	}
	return cleanProfile(&TopicProfile{OpenIntent: intent, Criteria: jx.Str(a, "criteria"), Exclude: jx.Str(a, "exclude"), Keywords: kw, Queries: queries, Question: question,
		Telegram: uniqueStrings(tg), V: TopicProfileVersion, Smart: smart, At: now()})
}

// TopicProfileEnsure — общий профиль темы, без пользовательских жалоб.
func (u *U) TopicProfileEnsure(topic string) *TopicProfile {
	if prepared := preparedTopicProfile(topic); prepared != nil {
		return prepared
	}
	e := u.TopicLookup(topic)
	if e == nil {
		return nil
	}
	p := e.Profile
	if u.openProfilesEnabled() {
		p = openProfileCriteria(e)
	}
	if p != nil && p.V == TopicProfileVersion && (p.Smart || now()-p.At < topicProfileFallbackRetry) {
		return p
	}
	built := u.topicProfileBuild(e)
	if built == nil {
		return p
	}
	if u.openProfilesEnabled() {
		saved, err := u.saveOpenGeneratedProfile(u.Ctx, e, built)
		if err != nil {
			u.Log("Не удалось сохранить критерии поиска: %v", err)
			return p
		}
		built = saved
		if string(jx.Marshal(p)) != string(jx.Marshal(built)) {
			u.DB.Pool.Exec(u.Ctx, `DELETE FROM screened_cache WHERE lower(topic) = $1`, literalIntentKey(e.Title))
		}
	} else {
		if p != nil && p.Question != built.Question {
			u.DB.Pool.Exec(u.Ctx, `DELETE FROM screened_cache WHERE lower(topic) = ANY($1)`, TopicNames(e))
		}
		c := *e
		c.Profile = built
		u.TopicSave(u.Ctx, &c)
	}
	note := ""
	if !built.Smart {
		note = " (быстрой моделью)"
	}
	u.Log("Профиль темы «%s»%s: %s", e.Title, note, built.Criteria)
	return built
}

// TopicProfileForPrompts — профиль без обращения к модели (у составной темы — от первой).
func (a *App) TopicProfileForPrompts(topic string) *TopicProfile {
	if prepared := preparedTopicProfile(topic); prepared != nil {
		return prepared
	}
	if a.openProfilesEnabled() {
		e := a.exactSearchProfile(topic)
		return openProfileCriteria(e)
	}
	first := topic
	if parts := TopicParts(topic); len(parts) > 0 {
		first = parts[0]
	}
	e := a.TopicLookup(first)
	if e != nil && e.Profile != nil && e.Profile.V == TopicProfileVersion {
		return e.Profile
	}
	return nil
}

func (a *App) TopicProfileHint(topic string) string {
	if parts := TopicParts(topic); !a.openProfilesEnabled() && len(parts) > 1 {
		var out string
		for _, p := range parts {
			out += a.TopicProfileHint(p)
		}
		return out
	}
	if prepared := preparedTopicByTitle(topic); prepared != nil {
		return prepared.formatInstruction()
	}
	p := a.TopicProfileForPrompts(topic)
	if p == nil {
		return ""
	}
	s := " Подходит: " + p.Criteria
	if a.openProfilesEnabled() {
		s = " Дополнительные ориентиры (не заменяют буквальный запрос и не добавляют обязательных условий; при противоречии учитывай запрос)." + s
	}
	if p.Exclude != "" {
		s += " Не подходит: " + p.Exclude
	}
	return s + "."
}

// HotTopics — горячие темы: голоса за неделю (лайк 3, «не знаю» 1, не больше 15 с пользователя) и текущие темы активных (2).
func (a *App) HotTopics(ctx context.Context, limit int, fresh bool) []jx.M {
	type cache struct {
		At     int64  `json:"at"`
		Topics []jx.M `json:"topics"`
	}
	if !fresh {
		var c cache
		if a.KVGet(ctx, "hot_topics", &c) && now()-c.At < config.HotTopicsCacheSeconds {
			return c.Topics[:min(limit, len(c.Topics))]
		}
	}
	since := now() - config.HotTopicsWindowDays*config.DaySeconds
	votes := map[string]map[string]int{}
	rows, err := a.DB.Pool.Query(ctx, `SELECT user_id, collection, data->>'topic', COALESCE((data->>'timestamp')::bigint, 0) FROM history_items WHERE collection IN ('liked', 'undecided')`)
	if err == nil {
		for rows.Next() {
			var uid, coll, topic string
			var ts int64
			if rows.Scan(&uid, &coll, &topic, &ts) != nil || ts < since {
				continue
			}
			t := a.TopicLookup(topic)
			if t == nil {
				continue
			}
			if votes[t.ID] == nil {
				votes[t.ID] = map[string]int{}
			}
			w := 1
			if coll == "liked" {
				w = 3
			}
			votes[t.ID][uid] += w
		}
		rows.Close()
	}
	scores := map[string]int{}
	for id, byUser := range votes {
		for _, v := range byUser {
			scores[id] += min(v, 15)
		}
	}
	rows, err = a.DB.Pool.Query(ctx, `SELECT settings->>'topic' FROM users WHERE last_seen >= $1`, since)
	if err == nil {
		for rows.Next() {
			var topic *string
			if rows.Scan(&topic) == nil && topic != nil {
				if t := a.TopicLookup(*topic); t != nil {
					scores[t.ID] += 2
				}
			}
		}
		rows.Close()
	}
	var hot []jx.M
	for id, s := range scores {
		if t := a.TopicByID(id); s >= config.HotTopicsMinScore && t != nil {
			hot = append(hot, jx.M{"id": id, "title": t.Title, "score": s})
		}
	}
	sort.Slice(hot, func(i, j int) bool { return jx.Int(hot[i], "score") > jx.Int(hot[j], "score") })
	if len(hot) > config.HotTopicsLimit {
		hot = hot[:config.HotTopicsLimit]
	}
	a.KVSet(ctx, "hot_topics", cache{now(), hot}, 0)
	return hot[:min(limit, len(hot))]
}

func (a *App) TopicIsHot(ctx context.Context, text string) bool {
	t := a.TopicLookup(text)
	if t == nil {
		return false
	}
	for _, h := range a.HotTopics(ctx, config.HotTopicsLimit, false) {
		if jx.Str(h, "id") == t.ID {
			return true
		}
	}
	return false
}

// ---- Жалобы «ошибка подбора» учат тему ----

// TopicComplaints — жалобы «ошибка подбора» на записи темы (с описанием), старые первыми. h == nil — всех пользователей.
func (a *App) TopicComplaints(topic string, h History) []jx.M {
	var recs []jx.M
	if h != nil {
		recs = h["complaints"]
	} else {
		rows, err := a.DB.Pool.Query(a.ctxOrBg(), `SELECT data FROM history_items WHERE collection = 'complaints' AND data->>'complaint_reason' = 'match_error'`)
		if err == nil {
			recs, _ = decodeRows(rows)
		}
	}
	var out []jx.M
	for _, r := range recs {
		if jx.Str(r, "complaint_reason") == "match_error" && a.TopicSame(jx.Str(r, "topic"), topic) && strings.TrimSpace(jx.Str(r, "description")) != "" {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return jx.Int(out[i], "timestamp") < jx.Int(out[j], "timestamp") })
	return out
}

func TopicComplaintTexts(recs []jx.M, limit int) []string {
	if len(recs) > limit {
		recs = recs[len(recs)-limit:]
	}
	var out []string
	for _, r := range recs {
		if t := trimRunes(strings.TrimSpace(jx.Str(r, "description")), config.ComplaintExampleChars); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ---- Метки записи: темы дерева, которые ставит модель полного анализа ----

type TagInfo struct {
	Title string `json:"title"`
	Path  string `json:"path"`
	NSFW  bool   `json:"nsfw"`
}

// Empty in production. Historical comparison tests initialize these fixtures.
var tagKeys []string
var tagInfo = map[string]TagInfo{}
var legacyTagAliases map[string]string
var legacyTagPromptList string

// ContentTagCatalog — [ключ темы → название, путь, 18+] в порядке дерева. Ключи веток — «общая тема ветки».
func (a *App) ContentTagCatalog() map[string]TagInfo {
	if a.openProfilesEnabled() {
		return map[string]TagInfo{
			"adult":             {Title: "18+", Path: "18+", NSFW: true},
			"shock":             {Title: "Шокирующий контент", Path: "Шокирующий контент", NSFW: true},
			ContentLewdHumorTag: {Title: "Пошлый юмор", Path: "Пошлый юмор", NSFW: true},
		}
	}
	return tagInfo
}

// ContentTagsPromptList — список меток для промпта: строка на ветку. Неизменен — начало промпта остаётся в кэше.
func ContentTagsPromptList() string { return legacyTagPromptList }

// MigrateTagKey — старый ключ метки → новый ("" — метки больше нет).
func MigrateTagKey(k string) string {
	if _, ok := tagInfo[k]; ok {
		return k
	}
	if nk, ok := legacyTagAliases[k]; ok {
		return nk
	}
	return ""
}

// ContentTagsClean — метки из ответа модели: ключи дерева (в том числе «ветка.лист» и старые ключи), без повторов, до ContentTagsMax.
func (a *App) ContentTagsClean(v any) []string {
	if a.openProfilesEnabled() {
		return contentSafetyLabels(v)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range jx.ToStrs(v) {
		k := MigrateTagKey(strings.TrimSpace(raw))
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
		if len(out) >= config.ContentTagsMax {
			break
		}
	}
	return out
}

// ContentTagsPublic — метки для интерфейса.
func (a *App) ContentTagsPublic(v any) []jx.M {
	out := []jx.M{}
	catalog := a.ContentTagCatalog()
	for _, k := range a.ContentTagsClean(v) {
		t := catalog[k]
		out = append(out, jx.M{"key": k, "title": t.Title, "path": t.Path, "nsfw": t.NSFW})
	}
	return out
}

func ContentTagsSchema() jx.M {
	return jx.M{"type": "array", "items": jx.M{"type": "string", "enum": tagKeys}, "minItems": 0, "maxItems": config.ContentTagsMax}
}

// ContentTagsPromptRules — правила меток для промптов анализа.
func ContentTagsPromptRules() string {
	return fmt.Sprintf("tags: 0–%d ключа тем из списка ниже — о чём запись, независимо от темы подборки. Ключ — «ветка.тема» (например animals.cats) или просто ветка, если подходит ветка, но ни одна её тема. Первый — главное содержание. Запись может иметь несколько пересекающихся тем, в том числе соседние: рецепт торта — food.recipes и food.baking; жизненный мем о работе — memes.relatable и people.work. Выбирай только признаки, подтверждённые записью."+
		" Мем — memes или подходящая подтема memes; анекдот, смешное видео, пранк — humor или подходящая подтема humor. Плюс ключ того, над чем шутят (мем про кота: memes и animals.cats). Видно обнажённое тело или секс — обязательно ключ adult."+
		" Не заполняй массив до максимума: одной точной метки достаточно; нет подходящей темы — пустой массив. Не выводи тему из названия источника, темы подборки или случайного упоминания инструмента. Разработка механизма в CAD — инженерия, а не программирование; металлические детали — не комплектующие ПК; использование программы — не нейросети. Предпринимательство требует содержания об открытии или ведении бизнеса, а не просто результата работы специалиста. Только ключи из списка.\nТемы:\n%s\n", config.ContentTagsMax, ContentTagsPromptList())
}

func uniqueStrings(list []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
