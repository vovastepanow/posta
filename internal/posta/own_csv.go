package posta

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"posta/internal/jx"
)

type csvRow struct {
	Line              int
	Text, Image, Date string
}

// ownCSVRows — строки таблицы (text, image, date); разделитель ; или , по первой строке, UTF-8 или Windows-1251.
func ownCSVRows(data []byte) ([]csvRow, error) {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	if !utf8.Valid(data) {
		if d, err := charmap.Windows1251.NewDecoder().Bytes(data); err == nil {
			data = d
		}
	}
	first, _, _ := bytes.Cut(data, []byte("\n"))
	delim := ','
	if bytes.Count(first, []byte(";")) >= bytes.Count(first, []byte(",")) {
		delim = ';'
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma, r.FieldsPerRecord, r.LazyQuotes = delim, -1, true
	aliases := map[string]string{"text": "text", "текст": "text", "image": "image", "картинка": "image", "image_url": "image", "картинки": "image", "date": "date", "дата": "date"}
	var cols []string
	var rows []csvRow
	for line := 1; ; line++ {
		cells, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, Bad("Таблица не читается: строка %d.", line)
		}
		if len(cells) == 1 && strings.TrimSpace(cells[0]) == "" {
			continue
		}
		if cols == nil {
			for _, h := range cells {
				cols = append(cols, aliases[strings.ToLower(strings.TrimSpace(h))])
			}
			if !contains(cols, "image") {
				return nil, Bad("В таблице нет колонки с картинками: назовите её image, картинка или image_url.")
			}
			continue
		}
		row := map[string]string{}
		for i, name := range cols {
			if name != "" && i < len(cells) {
				if _, set := row[name]; !set {
					row[name] = strings.TrimSpace(cells[i])
				}
			}
		}
		rows = append(rows, csvRow{line, row["text"], row["image"], row["date"]})
	}
	return rows, nil
}

var csvURLSplitRe = regexp.MustCompile(`[\s|]+`)

func parseLooseDate(s string) int64 {
	for _, f := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "02.01.2006 15:04", "02.01.2006"} {
		if t, err := time.ParseInLocation(f, strings.TrimSpace(s), time.Local); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// OwnImportCSV — строка — пост, в колонке картинок одна или несколько ссылок (через пробел или |).
func (u *U) OwnImportCSV(data []byte) (jx.M, error) {
	if len(data) > ownCSVMaxBytes {
		return nil, Bad("CSV больше 1 МБ.")
	}
	rows, err := ownCSVRows(data)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, Bad("В таблице нет строк с данными.")
	}
	if len(rows) > ownCSVMaxRows {
		return nil, Bad("В таблице больше %d строк: загрузите её частями.", ownCSVMaxRows)
	}
	if err := u.ownQuotaTake(len(rows)); err != nil {
		return nil, err
	}
	var items []jx.M
	errs := []string{}
	failed := 0
	for _, row := range rows {
		err := func() error {
			var urls []string
			for _, s := range csvURLSplitRe.Split(row.Image, -1) {
				if s != "" {
					urls = append(urls, s)
				}
			}
			if len(urls) == 0 {
				return Bad("нет ссылки на картинку")
			}
			var media []string
			for _, s := range urls[:min(len(urls), OwnMaxFiles)] {
				if !strings.HasPrefix(strings.ToLower(s), "http://") && !strings.HasPrefix(strings.ToLower(s), "https://") {
					return Bad("«%s» — не ссылка http(s)", s)
				}
				b, err := u.FetchPublicImage(s)
				if err != nil {
					return err
				}
				p, err := u.OwnStoreImage(b)
				if err != nil {
					return err
				}
				media = append(media, p)
			}
			it, err := u.OwnPostItem(media, row.Text, "CSV", parseLooseDate(row.Date))
			if err == nil {
				items = append(items, it)
			}
			return err
		}()
		if err != nil {
			failed++
			if len(errs) < ownCSVMaxErrors {
				errs = append(errs, fmt.Sprintf("Строка %d: %s", row.Line, err))
			}
		}
	}
	added := u.OwnAddToPool(items)
	return jx.M{"added": added, "skipped": failed + len(items) - added, "errors": errs}, nil
}
