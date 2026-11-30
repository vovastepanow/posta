package posta

import (
 "context"
 "os"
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
// The official browser SDK returns a signed ID token; no client secret is needed.
func (a *App) TelegramLoginClientID(ctx context.Context)string{
 id:=strings.TrimSpace(os.Getenv("POSTA_TELEGRAM_LOGIN_CLIENT_ID"))
 if id=="" {id=jx.Str(KV(a,ctx,"telegram_oidc",jx.M(nil)),"client_id")}
 if !regexp.MustCompile(`^[1-9][0-9]{0,15}$`).MatchString(id){return ""}
 return id
}
func (a *App) TelegramOIDCConfigured(ctx context.Context)bool{
 return a.TelegramLoginClientID(ctx)!="" && strings.HasPrefix(a.Cfg.PublicURL,"https://")
}
func (a *App) TelegramOIDCSave(ctx context.Context,id,secret string)error{
 id,secret=strings.TrimSpace(id),strings.TrimSpace(secret)
 if !regexp.MustCompile(`^[1-9][0-9]{0,15}$`).MatchString(id)||(secret!=""&&len(secret)<16)||len(secret)>512||strings.ContainsAny(secret,"\r\n"){return Bad("Укажите Client ID из BotFather → Login Widget.")}
 existing:=KV(a,ctx,"telegram_oidc",jx.M(nil))
 enc:=""
 if secret!=""{enc=a.Box.Encrypt(secret,"telegram_oidc")}else if jx.Str(existing,"client_id")==id{enc=jx.Str(existing,"secret_enc")}
 return a.KVSet(ctx,"telegram_oidc",jx.M{"client_id":id,"secret_enc":enc},0)
}
