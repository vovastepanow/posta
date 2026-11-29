package posta

import (
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
)

// Guardian publishes the same public photograph in several widths. The
// signature is a public CDN rendition signature, not a user session token.
// Accept only the observed transformation schema on the exact image host;
// never synthesize a signed URL or remove its parameters.
func guardianImageVariant(raw string) (key string, width int, ok bool) {
	u,err:=url.Parse(raw)
	if err!=nil || u.Scheme!="https" || u.Host!="i.guim.co.uk" || u.User!=nil || u.Fragment!="" ||
		!strings.HasPrefix(u.Path,"/img/media/") || !imageExtRe.MatchString(u.Path) {
		return "",0,false
	}
	q,err:=url.ParseQuery(u.RawQuery)
	if err!=nil || len(q)!=5 {return "",0,false}
	for _,k:=range []string{"auto","fit","quality","s","width"} {
		if len(q[k])!=1 {return "",0,false}
	}
	if q.Get("auto")!="format" || q.Get("fit")!="max" {return "",0,false}
	quality,e:=strconv.Atoi(q.Get("quality"))
	if e!=nil || quality<1 || quality>100 {return "",0,false}
	width,e=strconv.Atoi(q.Get("width"))
	if e!=nil || width<1 || width>4096 {return "",0,false}
	sig:=q.Get("s")
	if len(sig)!=32 && len(sig)!=64 {return "",0,false}
	if _,e=hex.DecodeString(sig);e!=nil {return "",0,false}
	return u.EscapedPath(),width,true
}

// Apply only within the verified publisher format, retaining distinct images
// and their order. The largest declared rendition replaces smaller copies.
func rssGuardianRenditions(files []rssFile, feedURL string) []rssFile {
	u,err:=url.Parse(feedURL)
	if err!=nil || u.Scheme!="https" || u.User!=nil || u.Host!="www.theguardian.com" {return files}
	type selected struct{index,width int}
	seen:=map[string]selected{}
	out:=make([]rssFile,0,len(files))
	for _,f:=range files {
		key,width,ok:=guardianImageVariant(f.URL)
		if f.Medium=="thumbnail" || !rssIsImage(f) || !ok {
			out=append(out,f)
			continue
		}
		if prev,found:=seen[key];found {
			if width>prev.width {out[prev.index]=f;seen[key]=selected{prev.index,width}}
			continue
		}
		seen[key]=selected{len(out),width}
		out=append(out,f)
	}
	return out
}
