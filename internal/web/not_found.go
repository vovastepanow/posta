package web

import (
	"net/http"
	"path"
	"strings"
)

// Only document navigation gets the branded page. Missing API responses and
// assets must retain their normal error bodies and must never become HTML.
func wantsNotFoundPage(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := path.Clean(r.URL.Path)
	top := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 2)[0]
	switch top {
	case "api", "auth", "media", "media_cache", "delivery-media", "js", "css", "img", "fonts", "internal", "deploy", "tools":
		return false
	}
	ext := strings.ToLower(path.Ext(p))
	if ext != "" && ext != ".html" && ext != ".htm" {
		return false
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	if dest != "" && dest != "document" && dest != "iframe" {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return accept == "" || strings.Contains(accept, "text/html") || strings.Contains(accept, "*/*")
}

func siteNotFound(w http.ResponseWriter, r *http.Request) {
	if !wantsNotFoundPage(r) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(postaNotFoundHTML))
	}
}

const postaNotFoundHTML = `<!DOCTYPE html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<meta name="theme-color" content="#101116">
<title>404 — Страница не найдена | Posta</title>
<link rel="icon" href="/img/posta-favicon.svg?v=3" type="image/svg+xml">
<style>
@font-face{font-family:Rubik;src:url('/fonts/Rubik-cyrillic.woff2') format('woff2');font-weight:400 900;font-display:swap;unicode-range:U+0400-045F,U+0490-0491,U+04B0-04B1,U+2116}
@font-face{font-family:Rubik;src:url('/fonts/Rubik-latin.woff2') format('woff2');font-weight:400 900;font-display:swap;unicode-range:U+0000-00FF,U+2000-206F,U+2190-2199}
@font-face{font-family:Jost;src:url('/fonts/Jost-latin.woff2') format('woff2');font-weight:700 900;font-display:swap}
:root{color-scheme:dark;--bg:#101116;--text:#f3f3f5;--muted:#b1b2bc;--line:#383a45;--panel:#1c1d24;--accent:#ffda1a}
@media(prefers-color-scheme:light){:root{color-scheme:light;--bg:#fffdf7;--text:#27251f;--muted:#716c60;--line:#ded5c3;--panel:#f1ecdf}}
*{box-sizing:border-box}
html,body{margin:0;min-height:100%;background:var(--bg);color:var(--text)}
body{font:400 16px/1.55 Rubik,system-ui,sans-serif}
.page{max-width:1160px;margin:auto;padding:32px clamp(22px,6vw,76px) 24px;min-height:100vh;min-height:100svh;display:flex;flex-direction:column}
header{display:flex;align-items:center;justify-content:space-between;gap:12px}
a{color:inherit;text-decoration:none}
a:focus-visible{outline:2px solid currentColor;outline-offset:5px}
.brand{display:inline-flex;align-items:flex-start;background:#ffda1a;color:#111;padding:.1em .22em .12em .2em;font:900 34px/1 Jost,Futura,sans-serif;letter-spacing:-.045em;white-space:nowrap}
.brand sup{position:relative;top:.12em;margin-left:.04em;font-size:.46em;letter-spacing:0}
.label{font-size:12px;letter-spacing:.13em;text-transform:uppercase;color:var(--muted)}
main{flex:1;display:grid;align-content:center;justify-items:center;text-align:center;padding:clamp(38px,8vh,92px) 0}
.art{width:min(100%,560px);margin:0 0 24px}
.art svg{display:block;width:100%;height:auto;overflow:visible}
h1{font-size:clamp(28px,5vw,47px);font-weight:700;line-height:1.13;letter-spacing:-.045em;margin:0 0 16px}
p{margin:0;max-width:480px;color:var(--muted);font-size:clamp(15px,2vw,17px)}
.actions{display:flex;flex-wrap:wrap;justify-content:center;gap:10px;margin-top:30px}
.button{display:inline-flex;align-items:center;justify-content:center;gap:12px;min-height:50px;padding:12px 21px;border:1px solid var(--line);border-radius:11px;font-size:14px;font-weight:600;background:var(--panel)}
.button.primary{background:#ffda1a;border-color:#ffda1a;color:#171717}
.button:hover{text-decoration:underline;text-underline-offset:4px}
footer{display:flex;justify-content:space-between;gap:12px;flex-wrap:wrap;padding-top:20px;border-top:1px solid var(--line);font-size:12px;color:var(--muted)}
@media(max-width:420px){.page{padding:22px 18px}.brand{font-size:29px}.label{letter-spacing:.07em;font-size:10px}.actions{width:100%}.button{width:100%}}
</style>
</head>
<body>
<div class="page">
<header><a class="brand" href="/" aria-label="Posta — главная">posta<sup>,–</sup></a><span class="label">Ошибка 404</span></header>
<main>
<div class="art" aria-hidden="true">
<svg viewBox="0 0 560 240" fill="none" xmlns="http://www.w3.org/2000/svg">
<g stroke="var(--line)" stroke-width="1"><path d="M22 30H538M22 210H538" stroke-dasharray="4 8"/><path d="M40 12V228M520 12V228" stroke-dasharray="4 8"/><circle cx="280" cy="120" r="115" stroke-dasharray="2 7"/></g>
<g fill="currentColor" font-family="Rubik,system-ui,sans-serif" font-weight="800" font-size="192" letter-spacing="-13"><text x="35" y="188">4</text><text x="410" y="188">4</text></g>
<g transform="translate(280 120) rotate(-8)">
<rect x="-84" y="-80" width="168" height="160" rx="19" fill="var(--panel)" stroke="var(--line)" stroke-width="2"/>
<rect x="-68" y="-66" width="136" height="113" rx="11" fill="#ffda1a"/>
<circle cx="0" cy="-12" r="29" stroke="#171717" stroke-width="7"/>
<path d="M21 10L40 29" stroke="#171717" stroke-width="7" stroke-linecap="round"/>
<path d="M-10 -12H10M0 -22V-2" stroke="#171717" stroke-width="3" stroke-linecap="round"/>
<path d="M-65 62H-19M-10 62H13" stroke="var(--muted)" stroke-width="5" stroke-linecap="round"/>
<circle cx="58" cy="62" r="4" fill="#ffda1a"/>
</g>
<g stroke="#ffda1a" stroke-width="3" stroke-linecap="round"><path d="M365 20V38M356 29H374M190 198V214M182 206H198"/><path d="M389 61L397 53M166 64L158 56"/></g>
</svg>
</div>
<h1>Эта страница потерялась.</h1>
<p>Даже Posta не смогла её найти. Возможно, адрес изменился или в ссылке закралась ошибка.</p>
<nav class="actions" aria-label="Куда перейти">
<a class="button primary" href="/">Вернуться в Posta <span aria-hidden="true">→</span></a>
<a class="button" href="/search">О поиске контента</a>
</nav>
</main>
<footer><span>Posta — поиск контента и автопостинг</span><a href="/">posta.rocks</a></footer>
</div>
</body>
</html>
`
