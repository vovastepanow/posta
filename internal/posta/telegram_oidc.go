package posta

import (
 "context"
 "regexp"
 "strings"
 "posta/internal/jx"
)

func (a *App) TelegramOIDC(ctx context.Context)(string,string){
 d:=KV(a,ctx,"telegram_oidc",jx.M(nil))
 id:=jx.Str(d,"client_id")
 secret,ok:=a.decryptAny(jx.Str(d,"secret_enc"),"telegram_oidc")
 if !ok || id=="" || secret=="" {return "",""}
 return id,secret
}
func (a *App) TelegramOIDCConfigured(ctx context.Context)bool{
 id,_:=a.TelegramOIDC(ctx)
 return id!="" && strings.HasPrefix(a.Cfg.PublicURL,"https://")
}
func (a *App) TelegramOIDCSave(ctx context.Context,id,secret string)error{
 id,secret=strings.TrimSpace(id),strings.TrimSpace(secret)
 if !regexp.MustCompile(`^[0-9]{1,20}$`).MatchString(id)||len(secret)<16||len(secret)>512||strings.ContainsAny(secret,"\r\n"){return Bad("Укажите Client ID и Client Secret из BotFather → Login Widget.")}
 return a.KVSet(ctx,"telegram_oidc",jx.M{"client_id":id,"secret_enc":a.Box.Encrypt(secret,"telegram_oidc")},0)
}
