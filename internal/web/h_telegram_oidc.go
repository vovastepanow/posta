package web

import (
 "context"
 "crypto"
 "crypto/rsa"
 "crypto/ecdsa"
 "crypto/ed25519"
 "crypto/elliptic"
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
  return nil,fail(401,"Posta не смогла проверить токен Telegram: "+err.Error())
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
type tgKey struct{Kty,Alg,Kid,N,E,Crv,X,Y,Use string}
func verifyTelegramID(ctx context.Context,token,id string)(tgClaims,error){
 var keys struct{Keys []tgKey `json:"keys"`}
 req,err:=http.NewRequestWithContext(ctx,"GET",tgIssuer+"/.well-known/jwks.json",nil)
 if err!=nil{return tgClaims{},err}
 if err=oidcJSON(req,&keys);err!=nil{return tgClaims{},errors.New("сервер не получил открытые ключи Telegram")}
 return verifyTelegramJWT(token,id,keys.Keys,time.Now().Unix())
}
// Telegram's SDK may encode identifiers as either JSON strings or integers.
// Decode without float64 so IDs larger than JavaScript's safe integer remain exact.
func telegramPositiveInt(raw json.RawMessage) (int64, error) {
 var n json.Number
 if err:=json.Unmarshal(raw,&n);err!=nil{return 0,errors.New("ожидался числовой идентификатор")}
 v,err:=n.Int64()
 if err!=nil||v<=0{return 0,errors.New("ожидался положительный целый идентификатор")}
 return v,nil
}

func telegramAudienceMatches(raw json.RawMessage, clientID string) bool {
 var items []json.RawMessage
 if len(raw)>0&&raw[0]=='['{
  if json.Unmarshal(raw,&items)!=nil||len(items)!=1{return false}
 }else{items=[]json.RawMessage{raw}}
 n,err:=telegramPositiveInt(items[0])
 return err==nil&&strconv.FormatInt(n,10)==clientID
}

// Only algorithms backed by Telegram's published, matching public keys are
// accepted. In particular no symmetric or unsigned token is ever accepted.
func telegramSignatureOK(k tgKey,alg string, signingInput, sig []byte) bool {
 if k.Alg!=""&&k.Alg!=alg{return false}
 if k.Use!=""&&k.Use!="sig"{return false}
 decode:=base64.RawURLEncoding.DecodeString
 digest:=sha256.Sum256(signingInput)
 switch alg {
 case "RS256":
  if k.Kty!="RSA"{return false}
  n,e1:=decode(k.N);ex,e2:=decode(k.E)
  if e1!=nil||e2!=nil||len(n)<256||len(n)>1024||len(ex)>4||len(ex)==0{return false}
  exponent:=0;for _,v:=range ex{exponent=exponent*256+int(v)}
  if exponent<3||exponent%2==0{return false}
  return rsa.VerifyPKCS1v15(&rsa.PublicKey{N:new(big.Int).SetBytes(n),E:exponent},crypto.SHA256,digest[:],sig)==nil
 case "ES256":
  if k.Kty!="EC"||k.Crv!="P-256"||len(sig)!=64{return false}
  x,e1:=decode(k.X);y,e2:=decode(k.Y)
  if e1!=nil||e2!=nil||len(x)!=32||len(y)!=32{return false}
  curve:=elliptic.P256()
  X,Y:=new(big.Int).SetBytes(x),new(big.Int).SetBytes(y)
  if !curve.IsOnCurve(X,Y){return false}
  return ecdsa.Verify(&ecdsa.PublicKey{Curve:curve,X:X,Y:Y},digest[:],new(big.Int).SetBytes(sig[:32]),new(big.Int).SetBytes(sig[32:]))
 case "EdDSA":
  if k.Kty!="OKP"||k.Crv!="Ed25519"{return false}
  key,err:=decode(k.X)
  return err==nil&&len(key)==ed25519.PublicKeySize&&len(sig)==ed25519.SignatureSize&&ed25519.Verify(ed25519.PublicKey(key),signingInput,sig)
 default:return false
 }
}

func verifyTelegramJWT(token,id string,keys []tgKey,now int64)(tgClaims,error){
 var claims tgClaims
 parts:=strings.Split(token,".")
 if len(parts)!=3||len(token)>32768{return claims,errors.New("неверная структура JWT")}
 decode:=base64.RawURLEncoding.DecodeString
 head,err:=decode(parts[0]);if err!=nil{return claims,errors.New("неверная кодировка заголовка JWT")}
 var header struct{Alg,Kid string;Crit []string}
 if json.Unmarshal(head,&header)!=nil||len(header.Crit)>0{return claims,errors.New("неверный заголовок JWT")}
 switch header.Alg{case "RS256","ES256","EdDSA":default:return claims,errors.New("неподдерживаемый алгоритм подписи Telegram")}
 sig,err:=decode(parts[2]);if err!=nil{return claims,errors.New("неверная кодировка подписи JWT")}
 verified:=false
 for _,k:=range keys{
  if header.Kid!=""&&k.Kid!=header.Kid{continue}
  if telegramSignatureOK(k,header.Alg,[]byte(parts[0]+"."+parts[1]),sig){verified=true;break}
 }
 if !verified{return claims,errors.New("не совпала криптографическая подпись Telegram")}
 payload,err:=decode(parts[1]);if err!=nil{return claims,errors.New("неверная кодировка данных JWT")}
 // Keep raw numeric claims separate from the normalized identity.
 var wire struct{
  Iss string `json:"iss"`
  Aud json.RawMessage `json:"aud"`
  Sub json.RawMessage `json:"sub"`
  Nonce string `json:"nonce"`
  Exp json.RawMessage `json:"exp"`
  Iat json.RawMessage `json:"iat"`
  ID json.RawMessage `json:"id"`
  Name string `json:"name"`
  Username string `json:"preferred_username"`
 }
 if json.Unmarshal(payload,&wire)!=nil{return claims,errors.New("неверный формат полей JWT")}
 if wire.Iss!=tgIssuer||!telegramAudienceMatches(wire.Aud,id){return claims,errors.New("не совпал издатель или Client ID")}
 var sub string
 if json.Unmarshal(wire.Sub,&sub)!=nil{
  var n json.Number
  if json.Unmarshal(wire.Sub,&n)==nil{sub=n.String()}
 }
 uid,err:=telegramPositiveInt(wire.ID)
 if err!=nil||strings.TrimSpace(sub)==""{return claims,errors.New("нет подтверждённого ID пользователя")}
 exp,e1:=telegramPositiveInt(wire.Exp);iat,e2:=telegramPositiveInt(wire.Iat)
 if e1!=nil||e2!=nil||exp<=now||iat>now+60||iat<now-600||iat>=exp{return claims,errors.New("срок действия токена или время сервера неверны")}
 return tgClaims{Iss:wire.Iss,Aud:wire.Aud,Sub:sub,Nonce:wire.Nonce,Exp:exp,Iat:iat,ID:uid,Name:wire.Name,Username:wire.Username},nil
}
