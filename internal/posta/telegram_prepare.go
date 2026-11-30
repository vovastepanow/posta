package posta

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"posta/internal/config"
	"posta/internal/imgx"
	"posta/internal/jx"
)

// ---- Подготовка файлов ----

// Prepared — файл поста, готовый к отправке.
type Prepared struct {
	Kind     string `json:"kind"` // photo | video | animation | audio | document
	Path     string `json:"path"`
	Name     string `json:"name"`
	Src      string `json:"src"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Duration int    `json:"duration"`
 CoverPath string `json:"cover_path,omitempty"`
}

func TelegramWorkDir() (string, error) {
	d, err := os.MkdirTemp("", "posta-publish-")
	if err != nil {
		return "", Bad("Не удалось создать временную папку.")
	}
	return d, nil
}

func (a *App) fetchPublicMedia(src, dest string, maxBytes int64) error {
	r, err := a.FetchPublic(src, FetchOpts{MaxBytes: maxBytes, Dest: dest, Timeout: 180 * time.Second})
	if err != nil {
		return err
	}
	if !r.OK || (!strings.HasPrefix(r.Type, "image/") && !strings.HasPrefix(r.Type, "video/")) {
		os.Remove(dest)
		if r.TooBig {
			return Bad("Файл по ссылке слишком большой.")
		}
		return Bad("Не удалось скачать файл по ссылке (%s).", src)
	}
	return nil
}

// telegramPreparePhoto — JPEG/PNG до 10 МБ, сумма сторон ≤ 10000, пропорции до 20:1; иначе пережимается.
func telegramPreparePhoto(path, dir string, index int) (Prepared, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Prepared{}, Bad("Файл не похож на картинку.")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return Prepared{}, Bad("Файл не похож на картинку.")
	}
	w, h := cfg.Width, cfg.Height
	if (format == "jpeg" || format == "png") && len(b) <= config.TelegramMaxPhotoBytes && w+h <= 10000 && float64(max(w, h))/float64(max(1, min(w, h))) <= 20 {
		return Prepared{Kind: "photo", Path: path, Width: w, Height: h}, nil
	}
	var jpeg []byte
	for q := 90; q >= 60; q -= 10 {
		jpeg = imgx.Shrink(b, 2560, q, true)
		if bytes.Equal(jpeg, b) {
			return Prepared{}, Bad("Не удалось прочитать картинку.")
		}
		if len(jpeg) <= config.TelegramMaxPhotoBytes {
			break
		}
	}
	if len(jpeg) > config.TelegramMaxPhotoBytes {
		return Prepared{}, Bad("Картинка слишком большая даже после сжатия.")
	}
	out := filepath.Join(dir, fmt.Sprintf("photo-%d.jpg", index))
	if err:=os.WriteFile(out, jpeg, 0o644);err!=nil{return Prepared{},Bad("Не удалось сохранить подготовленное изображение.")}
	w, h, _ = imgx.Size(jpeg)
	return Prepared{Kind: "photo", Path: out, Width: w, Height: h}, nil
}

type VideoInfo struct {
	Container, Video, Audio string
	Duration, Width, Height int
 DurationSec, FPS float64
}

var videoInfoCache sync.Map

// TelegramVideoInfo — контейнер, кодеки, размеры (кэш по имени и размеру файла).
func (a *App) TelegramVideoInfo(path string) VideoInfo {
	st, err := os.Stat(path)
	if err != nil {
		return VideoInfo{}
	}
	key := path + ":" + strconv.FormatInt(st.Size(), 10) + ":" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	if v, ok := videoInfoCache.Load(key); ok {
		return v.(VideoInfo)
	}
	var d struct {
		Format struct {
			FormatName string `json:"format_name"`
			Duration   string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
 FPS string `json:"r_frame_rate"`
		} `json:"streams"`
	}
	json.Unmarshal([]byte(a.ffprobe(path, "-show_entries", "format=format_name,duration:stream=codec_type,codec_name,width,height,r_frame_rate", "-of", "json")), &d)
	dur, _ := strconv.ParseFloat(d.Format.Duration, 64)
	info := VideoInfo{Container: d.Format.FormatName, Duration: int(dur + 0.5),DurationSec:dur}
	for _, s := range d.Streams {
		if s.CodecType == "video" && info.Video == "" {
			info.Video, info.Width, info.Height = s.CodecName, s.Width, s.Height
 info.FPS=stickerFrameRate(s.FPS)
		}
		if s.CodecType == "audio" && info.Audio == "" {
			info.Audio = s.CodecName
		}
	}
	if info.Video != "" {
		videoInfoCache.Store(key, info)
	}
	return info
}

func telegramVideoReady(i VideoInfo) bool {
	return strings.Contains(i.Container, "mp4") && i.Video == "h264" && (i.Audio == "" || i.Audio == "aac")
}

func (a *App) telegramPrepareVideo(path, dir string, index int, route string, progress progressFn) (Prepared, error) {
	info := a.TelegramVideoInfo(path)
	if info.Video == "" {
		return Prepared{}, Bad("Файл не похож на видео (или на сервере нет ffprobe).")
	}
	if !telegramVideoReady(info) {
		if !a.HasFFmpeg() {
			return Prepared{}, Bad("Видео нужно перекодировать в MP4, но на сервере нет ffmpeg.")
		}
		out := filepath.Join(dir, fmt.Sprintf("video-%d.mp4", index))
		ok := a.FFmpegRunProgress([]string{"-i", path, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "libx264", "-preset", "veryfast", "-crf", "26", "-pix_fmt", "yuv420p",
			"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "-f", "mp4"}, out, 10*time.Minute, float64(info.Duration),
			func(p *float64) { progress("Перекодирую видео", p) })
		if !ok {
			return Prepared{}, Bad("Не удалось перекодировать видео в MP4.")
		}
		path = out
		info = a.TelegramVideoInfo(out)
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size()<=0 || info.Video=="" {
		return Prepared{},Bad("Не удалось подготовить видео.")
	}
	if route != "network" && a.TelegramVideoVerdict(st.Size(), route) == "blocked" {
		return Prepared{}, Bad("Видео %s.", a.TelegramVideoLimitText(st.Size(), route))
	}
	return Prepared{Kind: "video", Path: path, Width: info.Width, Height: info.Height, Duration: info.Duration}, nil
}

// MediaItem — файл поста из редактора: загруженный файл, кэш сайта или ссылка.
type MediaItem struct {
	Kind, Src, Name string
	Upload          string
 CoverUpload string
}

func sniffMime(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 512)
	n, _ := f.Read(b)
	return http.DetectContentType(b[:n])
}

// TelegramPrepareMedia — файлы поста → готовые к отправке. Гифка в альбоме становится видео.
func (a *App) TelegramPrepareMedia(items []MediaItem, uploads map[string]string, dir, route string, progress progressFn) ([]Prepared, error) {
	return a.DeliveryPrepareMedia("telegram",items,uploads,dir,route,progress)
}

// DeliveryPrepareMedia keeps the original file whenever the selected API
// supports it. Telegram-only limits and album transformations stay in its route.
func (a *App) DeliveryPrepareMedia(platform string, items []MediaItem, uploads map[string]string, dir, route string, progress progressFn, extra ...jx.M) ([]Prepared, error) {
 var extras jx.M;if len(extra)>0{extras=extra[0]}
	if platform==""{platform="telegram"}
	telegram:=platform=="telegram"
	var network *Network
	maxBytes:=int64(config.TelegramUploadMaxBytes)
	if !telegram {
		var err error
		network,err=a.NetworkFor(platform)
		if err!=nil{return nil,err}
		route="network"
		maxBytes=config.PublishUploadMaxBytes
	}
	if len(items) > config.TelegramMaxMedia {
		return nil, Bad("В пост помещается не больше %d файлов.", config.TelegramMaxMedia)
	}
	if progress == nil {
		progress = noProgress
	}
	var out []Prepared
	for i, it := range items {
		name := trimRunes(it.Name, 120)
		if name == "" {
			name = fmt.Sprintf("файл %d", i+1)
		}
		p, err := func() (Prepared, error) {
			path := ""
			cached := false
			if it.Upload != "" {
				path = uploads[it.Upload]
				if path==""{return Prepared{},Bad("Загруженный файл отсутствует.")}
			} else if c := a.MediaPath(it.Src); c != "" && fileExists(c) {
				path = c
				cached = true
			} else if strings.HasPrefix(strings.ToLower(it.Src), "http://") || strings.HasPrefix(strings.ToLower(it.Src), "https://") {
				if it.Kind == "video" {
					progress("Скачиваю видео", nil)
				}
				path = filepath.Join(dir, fmt.Sprintf("source-%d", i))
				if (telegram || platform=="max" || platform=="vk") && (it.Kind == "audio" || it.Kind == "document" || it.Kind=="voice" || it.Kind=="sticker" || it.Kind=="video_note") {
					// Use the same SSRF-protected fetcher; validate bytes below.
					res, err := a.FetchPublic(it.Src, FetchOpts{MaxBytes: min(maxBytes, int64(50_000_000)), Dest: path, Timeout: 180 * time.Second})
					if err != nil {
						return Prepared{}, err
					}
					if !res.OK || res.Status != http.StatusOK {
						return Prepared{}, Bad("Не удалось полностью скачать аудио или PDF по прямой ссылке.")
					}
				} else if err := a.fetchPublicMedia(it.Src, path, maxBytes); err != nil {
					return Prepared{}, err
				}
			} else {
				return Prepared{}, Bad("файл недоступен (ни в кэше сайта, ни по ссылке).")
			}
			info,err:=os.Stat(path)
			if err!=nil||!info.Mode().IsRegular()||info.Size()<=0{return Prepared{},Bad("Файл отсутствует или пуст.")}
			// Cached Telegram media predates the input limit; the actual Telegram route
			// still checks its own upload limit after video preparation.
			if info.Size()>maxBytes && !(telegram&&cached){return Prepared{},Bad("Файл превышает локальный предел загрузки %d МиБ.",maxBytes>>20)}
			mime := sniffMime(path)
			if it.Kind=="sticker"||it.Kind=="video_note" {
				if !telegram||route=="account"{return Prepared{},Bad("Стикер и видеокружок доступны через бота Telegram или очередь Posta.")}
				if it.Kind=="sticker"{return a.prepareTelegramSticker(path,dir,i,mime,info.Size())}
				probe:=a.TelegramVideoInfo(path)
				if err:=telegramVideoNoteCheck(probe,info.Size());err!=nil{return Prepared{},err}
				dst:=filepath.Join(dir,fmt.Sprintf("video-note-%d.mp4",i));if err=copyFile(path,dst);err!=nil{return Prepared{},err}
				return Prepared{Kind:"video_note",Path:dst,Width:probe.Width,Height:probe.Height,Duration:probe.Duration},nil
			}
			if it.Kind == "audio" || it.Kind == "document" || it.Kind=="voice" {
				if (!telegram && platform!="max" && !(platform=="vk"&&it.Kind=="document")) || route == "account" || (it.Kind=="voice"&&!telegram) {
					return Prepared{}, Bad("Этот формат не поддерживается выбранной площадкой или способом публикации.")
				}
				if info.Size() > 50_000_000 {
					return Prepared{}, Bad("Файл превышает лимит 50 МБ.")
				}
				if it.Kind == "document" {
					ext := publishDocumentExtension(name,mime)
					if ext=="" {return Prepared{},Bad("Поддерживаются документы PDF, TXT, CSV, ZIP, DOCX, XLSX, PPTX.")}
					dst := filepath.Join(dir, fmt.Sprintf("document-%d%s", i,ext))
					if err := copyFile(path, dst); err != nil {
						return Prepared{}, err
					}
					return Prepared{Kind: "document", Path: dst}, nil
				}
				// Probe the actual container and audio stream, not the supplied extension or MIME.
				probe := a.TelegramVideoInfo(path)
				ext := ""
				if it.Kind=="voice" {
					if !strings.Contains(probe.Container,"ogg")||probe.Audio!="opus"||probe.Video!="" {return Prepared{},Bad("Голосовое сообщение должно быть OGG/Opus.")}
					dst:=filepath.Join(dir,fmt.Sprintf("voice-%d.ogg",i))
					if err:=copyFile(path,dst);err!=nil{return Prepared{},err}
					return Prepared{Kind:"voice",Path:dst,Duration:probe.Duration},nil
				}
				if platform=="max" && (probe.Duration<=0 || probe.Duration>3600) {return Prepared{},Bad("MAX: длительность аудио должна быть известна и не превышать 60 минут.")}
				switch {
				case strings.Contains(probe.Container, "mp3") && probe.Audio == "mp3":
					ext = ".mp3"
				case strings.Contains(probe.Container, "m4a") && probe.Audio == "aac" && probe.Video == "":
					ext = ".m4a"
				}
				if ext == "" {
					return Prepared{}, Bad("Выберите распознаваемое аудио MP3 или M4A (требуется ffprobe).")
				}
				dst := filepath.Join(dir, fmt.Sprintf("audio-%d%s", i, ext))
				if err := copyFile(path, dst); err != nil {
					return Prepared{}, err
				}
				return Prepared{Kind: "audio", Path: dst, Duration: probe.Duration}, nil
			}
			switch {
			case mime == "image/gif":
				if platform=="vk" {
					if info.Size()>50_000_000{return Prepared{},Bad("GIF превышает локальный лимит 50 МБ.")}
					dst:=filepath.Join(dir,fmt.Sprintf("animation-%d.gif",i))
					if err:=copyFile(path,dst);err!=nil{return Prepared{},err}
					path=dst
				}
				return Prepared{Kind: "animation", Path: path}, nil
			case strings.HasPrefix(mime, "image/"):
				if !telegram {
					if platform=="instagram"&&jx.Bool(extras,"ig_story"){return metaPreparePhoto("instagram_story",path,dir,i)}
 if platform=="instagram" || platform=="threads" || platform=="x" {return metaPreparePhoto(platform,path,dir,i)}
					if p,ok:=networkOriginalPhoto(network,path,mime,info.Size());ok{return p,nil}
				}
				return telegramPreparePhoto(path, dir, i)
			case strings.HasPrefix(mime, "video/") || mime == "application/octet-stream":
				return a.telegramPrepareVideo(path, dir, i, route, progress)
			}
			return Prepared{}, Bad("поддерживаются только картинки и видео")
		}()
		if err != nil {
			return nil, Bad("«%s»: %s", name, err.Error())
		}
		p.Name, p.Src = name, it.Src
 if it.CoverUpload!=""{if route=="account"||!SupportsVideoCover(platform)||p.Kind!="video"{return nil,Bad("Обложка не поддерживается для этого вложения или способа публикации.")};if uploads[it.CoverUpload]==""{return nil,Bad("Файл обложки отсутствует.")};p.CoverPath,err=prepareVideoCover(uploads[it.CoverUpload],dir,i);if err!=nil{return nil,err}}
		out = append(out, p)
	}
	if telegram {
		if err := telegramAttachmentCheck(out); err != nil {
			return nil, err
		}
	}
	if telegram && len(out) > 1 {
		for i, f := range out {
			if f.Kind != "animation" {
				continue
			}
			if !a.HasFFmpeg() {
				return nil, Bad("«%s»: гифку в альбоме нельзя отправить без ffmpeg. Отправьте её отдельным постом.", f.Name)
			}
			dst := filepath.Join(dir, fmt.Sprintf("gif-%d.mp4", i))
			if !a.FFmpegRun([]string{"-i", f.Path, "-movflags", "+faststart", "-pix_fmt", "yuv420p", "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-an", "-f", "mp4"}, dst, 5*time.Minute) {
				return nil, Bad("«%s»: не удалось превратить гифку в видео.", f.Name)
			}
			info := a.TelegramVideoInfo(dst)
			out[i] = Prepared{Kind: "video", Path: dst, Name: f.Name, Src: f.Src, Width: info.Width, Height: info.Height, Duration: info.Duration}
		}
	}
 if err:=CheckVideoCovers(platform,out,extras);err!=nil{return nil,err}
	return out, nil
}

// ---- Предварительная проверка записи («ракета» на карточке) ----

var remoteSizes sync.Map

func (a *App) telegramRemoteSize(u string) *int64 {
	type entry struct {
		size *int64
		at   time.Time
	}
	if v, ok := remoteSizes.Load(u); ok {
		e := v.(entry)
		ttl := 6 * time.Hour
		if e.size == nil {
			ttl = 10 * time.Minute
		}
		if time.Since(e.at) < ttl {
			return e.size
		}
	}
	var size *int64
	if pu, addr, err := publicResolve(u); err == nil {
		_ = addr
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "HEAD", pu.String(), nil)
		req.Header.Set("User-Agent", HTTPUA)
		if resp, err := a.mediaHTTPClient(pu.String()).Do(req); err == nil {
			if resp.StatusCode == 200 && resp.ContentLength > 0 {
				n := resp.ContentLength
				size = &n
			}
			resp.Body.Close()
		}
		cancel()
	}
	remoteSizes.Store(u, entry{size, time.Now()})
	return size
}

// TelegramPreflightItem — можно ли запостить видео записи: status ok | partial | blocked, problems, warnings, bad.
func (u *U) TelegramPreflightItem(item jx.M, remote bool) jx.M {
	if jx.Bool(item, "media_incomplete") || jx.Bool(item, "text_incomplete") || jx.Bool(item, "video_unavailable") {
		return jx.M{"status": "blocked", "problems": []string{"Запись получена не полностью; восстановите её перед публикацией"}, "warnings": []string{}, "bad": []int{}}
	}
	via := jx.Str(item, "video_via")
	if (via == "ytdlp" || via == "tgu") && jx.Str(item, "video") == "" && !jx.Bool(item, "video_unavailable") {
		return jx.M{"status": "blocked", "problems": []string{"Видео ещё загружается, попробуйте через минуту"}, "warnings": []string{}, "bad": []int{0}}
	}
	gallery := jx.Maps(item, "gallery")
	mainIndex := galleryRecordMainIndex(gallery, item)
	type f struct{ video, local string }
	var files []f
	if len(gallery) > 1 {
		for i, g := range gallery {
			local := jx.Str(g, "video_local")
			if i == mainIndex && u.MediaExisting(jx.Str(item, "video_local")) != "" {
				local = jx.Str(item, "video_local")
			}
			files = append(files, f{jx.Str(g, "video"), local})
		}
	} else {
		files = []f{{jx.Str(item, "video"), jx.Str(item, "video_local")}}
	}
	problems, warnings, bad := []string{}, []string{}, []int{}
	for i, x := range files {
		if x.video == "" {
			continue
		}
		label := "Видео: "
		if len(files) > 1 {
			label = fmt.Sprintf("Видео %d: ", i+1)
		}
		problem := ""
		var size *int64
		if p := u.MediaPath(x.local); p != "" && fileExists(p) {
			st, _ := os.Stat(p)
			s := st.Size()
			size = &s
			info := u.TelegramVideoInfo(p)
			if info.Video == "" {
				problem = "файл не распознан как видео (или на сервере нет ffprobe)"
			} else if !telegramVideoReady(info) && !u.HasFFmpeg() {
				problem = "нужно перекодировать в MP4, а ffmpeg на сервере не найден"
			}
		} else if remote {
			size = u.telegramRemoteSize(x.video)
		}
		if problem == "" && size != nil {
			switch u.TelegramVideoVerdict(*size, "bot") {
			case "blocked":
				problem = u.TelegramVideoLimitText(*size, "bot")
			case "risky":
				warnings = append(warnings, label+u.TelegramVideoLimitText(*size, "bot")+" по последним данным; Telegram мог изменить лимит, поэтому попробуем отправить.")
			}
		}
		if problem != "" {
			problems = append(problems, label+problem)
			bad = append(bad, i)
		}
	}
	status := "ok"
	if len(bad) > 0 {
		status = "partial"
		if len(bad) >= len(files) {
			status = "blocked"
		}
	}
	return jx.M{"status": status, "problems": problems, "warnings": warnings, "bad": bad}
}
