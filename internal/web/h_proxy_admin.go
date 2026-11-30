package web

import (
	"net/http"
	"strings"
	"posta/internal/jx"
	proxycore "posta/internal/proxy"
)

func proxyAdmin(fn func(*Ctx)(any,error)) func(*Ctx)(any,error) {
	return func(c *Ctx)(any,error){
		if err:=ownerOnly(c);err!=nil{return nil,err}
		if c.A.Proxies==nil{return nil,fail(503,"Менеджер прокси недоступен.")}
		return fn(c)
	}
}
func proxyAdminID(c *Ctx)string{if id:=c.R.PathValue("proxy_id");id!=""{return id};return c.Str("id")}
func proxyAdminPriority(c *Ctx)int{if _,ok:=c.In["priority"];!ok{return 100};return int(jx.Int(c.In,"priority"))}

func init(){
	get("admin_proxies",proxyAdmin(func(c *Ctx)(any,error){
		list,err:=c.A.Proxies.List(c.R.Context())
		if err!=nil{return nil,err}
		return jx.M{"proxies":list,"env_configured":c.A.Cfg.RUProxyURL!=""||c.A.Cfg.RUScraperProxy!=""||c.A.Cfg.GlobalScraperProxy!=""||c.A.Cfg.RUMediaProxy!=""||c.A.Cfg.GlobalMediaProxy!=""},nil
	}))
	post("admin_proxy_import",proxyAdmin(func(c *Ctx)(any,error){
		role:=proxycore.Role(c.Str("role"));if role==""{role=proxycore.Scraper}
		raw:=c.Str("urls");if raw==""{raw=c.Str("url")}
		n,err:=c.A.Proxies.ImportRole(c.R.Context(),raw,c.Str("name"),jx.Strs(c.In,"platforms"),role,proxyAdminPriority(c))
		if err!=nil{return nil,err}
		return jx.M{"added":n},nil
	}))
	post("admin_proxy_update",proxyAdmin(func(c *Ctx)(any,error){
		var err error
		if c.Str("role")=="" {
			err=c.A.Proxies.Update(c.R.Context(),proxyAdminID(c),c.Str("name"),jx.Bool(c.In,"enabled"),jx.Strs(c.In,"platforms"))
		}else{
			err=c.A.Proxies.UpdateRole(c.R.Context(),proxyAdminID(c),c.Str("name"),jx.Bool(c.In,"enabled"),jx.Strs(c.In,"platforms"),proxycore.Role(c.Str("role")),proxyAdminPriority(c),c.Str("url"))
		}
		if err!=nil{return nil,err}
		return ok(nil),nil
	}))
	post("admin_proxy_quota",proxyAdmin(func(c *Ctx)(any,error){
		if _,ok:=c.In["limit_bytes"];!ok{return nil,fail(400,"Укажите лимит трафика.")}
		if err:=c.A.Proxies.ConfigureQuota(c.R.Context(),c.Str("quota_key"),jx.Int(c.In,"limit_bytes"),[]string{proxyAdminID(c)});err!=nil{return nil,err}
		return ok(nil),nil
	}))
	post("admin_proxy_delete",proxyAdmin(func(c *Ctx)(any,error){
		if err:=c.A.Proxies.Delete(c.R.Context(),proxyAdminID(c));err!=nil{return nil,err}
		return ok(nil),nil
	}))
	post("admin_proxy_check",proxyAdmin(func(c *Ctx)(any,error){
		if err:=c.A.Proxies.Check(c.R.Context(),proxyAdminID(c));err!=nil{return nil,err}
		return ok(nil),nil
	}))
}

 // REST aliases share the existing authenticated dispatcher, owner guard and
 // X-Posta mutation protection. IDs are read from the URL, never from a competing body.
func(s *Server) proxyREST(w http.ResponseWriter,r *http.Request){
	const base="/api/admin/proxies"
	path:=strings.TrimPrefix(r.URL.Path,base)
	if path==""||path=="/"{
		switch r.Method{case http.MethodGet:s.dispatchAPI(w,r,"admin_proxies");case http.MethodPost:s.dispatchAPI(w,r,"admin_proxy_import");default:writeError(w,405,"Метод не поддерживается.")}
		return
	}
	parts:=strings.Split(strings.TrimPrefix(path,"/"),"/")
	if len(parts)<1||len(parts)>2||len(parts[0])!=32||strings.Trim(parts[0],"0123456789abcdef")!=""{writeError(w,404,"Прокси не найден.");return}
	q:=r.Clone(r.Context());q.SetPathValue("proxy_id",parts[0])
	if len(parts)==2&&parts[1]=="check"&&r.Method==http.MethodPost{s.dispatchAPI(w,q,"admin_proxy_check");return}
	if len(parts)==1{
		switch r.Method{
		case http.MethodPut,http.MethodPatch:q.Method=http.MethodPost;s.dispatchAPI(w,q,"admin_proxy_update");return
		case http.MethodDelete:q.Method=http.MethodPost;s.dispatchAPI(w,q,"admin_proxy_delete");return
		}
	}
	writeError(w,405,"Метод не поддерживается.")
}
