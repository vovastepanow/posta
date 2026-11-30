package web

import (
 "context"
 "crypto"
 "crypto/rsa"
 "crypto/sha256"
 "encoding/base64"
 "encoding/json"
 "errors"
 "io"
 "log"
 "math/big"
 "net/http"
 "net/url"
 "strconv"
 "strings"
 "time"

 "posta/internal/jx"
 "posta/internal/posta"
)
const tgIssuer="https://oauth.telegram.org"
func telegramCallbackURL(c *Ctx)string{return strings.TrimRight(c.A.Cfg.PublicURL,"/")+"/index.php?action=telegram_oidc_callback"}
func init(){
 post("telegram_widget_prepare",telegramWidgetPrepare)
 post("telegram_widget_finish",telegramWidgetFinish)
 post("telegram_oidc_start",telegramOIDCStart)
 get("telegram_oidc_callback",telegramOIDCCallback)
}
func telegramWidgetPrepare(c *Ctx)(any,error){
 ctx:=c.R.Context()
 id:=c.A.TelegramLoginClientID(ctx)
 if !c.A.TelegramOIDCConfigured(ctx)||c.U==nil||c.SID==""{return nil,fail(400,"Telegram Login не настроен.")}
 nonce:=randUID()+randUID()
 hash:=sha256.Sum256([]byte(c.SID))
 if err:=c.A.KVSet(ctx,"tg_widget:"+nonce,jx.M{"uid":c.U.ID,"session":b64url(hash[:]),"client_id":id},10*time.Minute);err!=nil{return nil,err}
 return jx.M{"client_id":id,"nonce":nonce},nil
}
func telegramWidgetFinish(c *Ctx)(any,error){
 return telegramWidgetFinishWithVerifier(c,verifyTelegramID)
}

type telegramTokenVerifier func(context.Context,string,string)(tgClaims,error)

// Keep the production verifier fixed while exercising the entire session
// completion path with locally signed JWTs in integration tests.
func telegramWidgetFinishWithVerifier(c *Ctx,verify telegramTokenVerifier)(any,error){
 ctx:=c.R.Context()
 id:=c.A.TelegramLoginClientID(ctx)
 nonce,token:=c.Str("nonce"),c.Str("id_token")
 if c.U==nil||c.SID==""{return nil,fail(401,"Браузер потерял сессию входа Posta. Разрешите cookies и повторите вход.")}
 if id==""||len(nonce)!=64||token==""||len(token)>32768{return nil,fail(400,"Некорректные данные входа Telegram.")}
 hash:=sha256.Sum256([]byte(c.SID))
 var raw []byte
 err:=c.A.DB.Pool.QueryRow(ctx,`DELETE FROM kv WHERE key=$1 AND expires_at>$2 AND value->>'uid'=$3 AND value->>'session'=$4 AND value->>'client_id'=$5 RETURNING value`,"tg_widget:"+nonce,now(),c.U.ID,b64url(hash[:]),id).Scan(&raw)
 if err!=nil{return nil,fail(401,"Сессия входа истекла. Откройте окно заново.")}
 if strings.Count(token,".")!=2{return nil,fail(400,"Некорректный токен Telegram.")}
 claims,err:=verify(ctx,token,id)
 if err!=nil{
  log.Printf("Telegram widget: token verification failed: %v",err)
  return nil,fail(401,"Posta не смогла проверить токен Telegram: %s",err.Error())
 }
 if claims.Nonce!=nonce{
  log.Print("Telegram widget: nonce mismatch")
  return nil,fail(401,"Telegram вернул неверный или отсутствующий nonce. Повторите вход.")
 }
 sid,err:=c.A.CompleteSocialLogin(ctx,c.U.ID,c.SID,"telegram",strconv.FormatInt(claims.ID,10),claims.Name,claims.Username)
 if err!=nil{return nil,err}
 c.setSessionCookie(sid)
 return jx.M{"status":"done"},nil
}
func telegramOIDCStart(c *Ctx)(any,error){
 ctx:=c.R.Context()
 id,_:=c.A.TelegramOIDC(ctx)
 if !c.A.TelegramOIDCConfigured(ctx)||c.U==nil||c.SID==""{return nil,fail(400,"Вход через Telegram не настроен.")}
 state,verifier:=randUID()+randUID(),posta.PKCEVerifier()
 h:=sha256.Sum256([]byte(c.SID))
 if err:=c.A.KVSet(ctx,"tg_oidc:"+state,jx.M{"uid":c.U.ID,"session":b64url(h[:]),"verifier":verifier,"client_id":id},10*time.Minute);err!=nil{return nil,err}
 challenge:=sha256.Sum256([]byte(verifier))
 q:=url.Values{"client_id":{id},"redirect_uri":{telegramCallbackURL(c)},"response_type":{"code"},"scope":{"openid profile"},"state":{state},"code_challenge":{b64url(challenge[:])},"code_challenge_method":{"S256"}}
 return jx.M{"url":tgIssuer+"/auth?"+q.Encode()},nil
}
func telegramRedirect(c *Ctx,success bool)(any,error){
 result:="error";if success{result="signed_in"}
 c.redirect(strings.TrimRight(c.A.Cfg.PublicURL,"/")+"/?telegram="+result)
 return nil,nil
}
func telegramOIDCCallback(c *Ctx)(any,error){
 ctx:=c.R.Context()
 if c.U==nil||c.SID==""||len(c.Q("state"))!=64||c.Q("code")==""{return telegramRedirect(c,false)}
 h:=sha256.Sum256([]byte(c.SID))
 var raw []byte
 err:=c.A.DB.Pool.QueryRow(ctx,`DELETE FROM kv WHERE key=$1 AND expires_at>$2 AND value->>'uid'=$3 AND value->>'session'=$4 RETURNING value`,"tg_oidc:"+c.Q("state"),now(),c.U.ID,b64url(h[:])).Scan(&raw)
 if err!=nil{return telegramRedirect(c,false)}
 saved:=jx.Unmarshal(raw)
 id,secret:=c.A.TelegramOIDC(ctx)
 if id==""||secret==""||id!=jx.Str(saved,"client_id"){return telegramRedirect(c,false)}
 form:=url.Values{"grant_type":{"authorization_code"},"code":{c.Q("code")},"client_id":{id},"redirect_uri":{telegramCallbackURL(c)},"code_verifier":{jx.Str(saved,"verifier")}}
 req,err:=http.NewRequestWithContext(ctx,"POST",tgIssuer+"/token",strings.NewReader(form.Encode()))
 if err!=nil{return telegramRedirect(c,false)}
 req.SetBasicAuth(id,secret);req.Header.Set("Content-Type","application/x-www-form-urlencoded")
 var tokens struct{IDToken string `json:"id_token"`}
 if oidcJSON(req,&tokens)!=nil{return telegramRedirect(c,false)}
 claims,err:=verifyTelegramID(ctx,tokens.IDToken,id)
 if err!=nil{return telegramRedirect(c,false)}
 sid,err:=c.A.CompleteSocialLogin(ctx,c.U.ID,c.SID,"telegram",strconv.FormatInt(claims.ID,10),claims.Name,claims.Username)
 if err!=nil{return telegramRedirect(c,false)}
 c.setSessionCookie(sid)
 return telegramRedirect(c,true)
}
func oidcJSON(req *http.Request,target any)error{
 client:=http.Client{Timeout:12*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
 res,err:=client.Do(req);if err!=nil{return err};defer res.Body.Close()
 if res.StatusCode!=200{return errors.New("OIDC HTTP failure")}
 return json.NewDecoder(io.LimitReader(res.Body,1<<20)).Decode(target)
}
type tgClaims struct{
 Iss string `json:"iss"`
 Aud json.RawMessage `json:"aud"`
 Sub string `json:"sub"`
 Nonce string `json:"nonce"`
 Exp int64 `json:"exp"`
 Iat int64 `json:"iat"`
 ID int64 `json:"id"`
 Name string `json:"name"`
 Username string `json:"preferred_username"`
}
type tgKey struct{Kty,Alg,Kid,N,E string}
func verifyTelegramID(ctx context.Context,token,id string)(tgClaims,error){
 var keys struct{Keys []tgKey `json:"keys"`}
 req,err:=http.NewRequestWithContext(ctx,"GET",tgIssuer+"/.well-known/jwks.json",nil)
 if err!=nil{return tgClaims{},err}
 if err=oidcJSON(req,&keys);err!=nil{return tgClaims{},errors.New("сервер не получил открытые ключи Telegram")}
 return verifyTelegramJWT(token,id,keys.Keys,time.Now().Unix())
}
func verifyTelegramJWT(token,id string,keys []tgKey,now int64)(tgClaims,error){
 var claims tgClaims
 bad:=errors.New("некорректный JWT")
 parts:=strings.Split(token,".")
 if len(parts)!=3||len(token)>32768{return claims,bad}
 decode:=base64.RawURLEncoding.DecodeString
 head,err:=decode(parts[0]);if err!=nil{return claims,bad}
 var header struct{Alg,Kid string}
 if json.Unmarshal(head,&header)!=nil||header.Alg!="RS256"||header.Kid==""{return claims,bad}
 sig,err:=decode(parts[2]);if err!=nil{return claims,bad}
 digest:=sha256.Sum256([]byte(parts[0]+"."+parts[1]))
 verified:=false
 for _,k:=range keys{
  if k.Kid!=header.Kid||k.Kty!="RSA"||k.Alg!="RS256"{continue}
  n,e1:=decode(k.N);ex,e2:=decode(k.E)
  if e1!=nil||e2!=nil||len(n)<256||len(n)>1024||len(ex)>4||len(ex)==0{continue}
  exponent:=0;for _,v:=range ex{exponent=exponent*256+int(v)}
  if exponent<3||exponent%2==0{continue}
  if rsa.VerifyPKCS1v15(&rsa.PublicKey{N:new(big.Int).SetBytes(n),E:exponent},crypto.SHA256,digest[:],sig)==nil{verified=true;break}
 }
 if !verified{return claims,errors.New("не совпала подпись RS256")}
 payload,err:=decode(parts[1]);if err!=nil||json.Unmarshal(payload,&claims)!=nil{return claims,bad}
 var aud string
 if json.Unmarshal(claims.Aud,&aud)!=nil{var a []string;if json.Unmarshal(claims.Aud,&a)!=nil||len(a)!=1{return claims,bad};aud=a[0]}
 if claims.Iss!=tgIssuer||aud!=id{return claims,errors.New("не совпал издатель или Client ID")}
 if claims.Sub==""||claims.ID<=0{return claims,errors.New("нет подтверждённого ID пользователя")}
 if claims.Exp<=now||claims.Iat<=0||claims.Iat>now+60||claims.Iat<now-600{return claims,errors.New("срок действия токена или время сервера неверны")}
 return claims,nil
}
