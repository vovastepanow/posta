package web

import (
	"posta/internal/jx"
)

func proxyAdmin(fn func(*Ctx)(any,error)) func(*Ctx)(any,error) {
	return func(c *Ctx)(any,error){
		if err:=ownerOnly(c);err!=nil{return nil,err}
		if c.A.Proxies==nil{return nil,fail(503,"Менеджер прокси недоступен.")}
		return fn(c)
	}
}
func init(){
	get("admin_proxies",proxyAdmin(func(c *Ctx)(any,error){
		list,err:=c.A.Proxies.List(c.R.Context())
		if err!=nil{return nil,err}
		return jx.M{"proxies":list,"env_configured":c.A.Cfg.RUProxyURL!=""},nil
	}))
	post("admin_proxy_import",proxyAdmin(func(c *Ctx)(any,error){
		n,err:=c.A.Proxies.Import(c.R.Context(),c.Str("urls"),c.Str("name"),jx.Strs(c.In,"platforms"))
		if err!=nil{return nil,err}
		return jx.M{"added":n},nil
	}))
	post("admin_proxy_update",proxyAdmin(func(c *Ctx)(any,error){
		if err:=c.A.Proxies.Update(c.R.Context(),c.Str("id"),c.Str("name"),jx.Bool(c.In,"enabled"),jx.Strs(c.In,"platforms"));err!=nil{return nil,err}
		return ok(nil),nil
	}))
	post("admin_proxy_delete",proxyAdmin(func(c *Ctx)(any,error){
		if err:=c.A.Proxies.Delete(c.R.Context(),c.Str("id"));err!=nil{return nil,err}
		return ok(nil),nil
	}))
	post("admin_proxy_check",proxyAdmin(func(c *Ctx)(any,error){
		if err:=c.A.Proxies.Check(c.R.Context(),c.Str("id"));err!=nil{return nil,err}
		return ok(nil),nil
	}))
}
