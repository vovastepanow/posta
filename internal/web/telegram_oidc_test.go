package web

import (
 "crypto"
 "crypto/rand"
 "crypto/rsa"
 "crypto/sha256"
 "context"
 "fmt"
 "net/http"
 "net/http/httptest"
 "os"
 "path/filepath"
 "strings"

 "posta/internal/config"
 "posta/internal/db"
 "posta/internal/jx"
 "posta/internal/posta"
 "encoding/json"
 "testing"
)

func TestTelegramOIDCJWT(t *testing.T){
 key,err:=rsa.GenerateKey(rand.Reader,2048)
 if err!=nil{t.Fatal(err)}
 keys:=[]tgKey{{Kty:"RSA",Alg:"RS256",Kid:"test",N:b64url(key.N.Bytes()),E:b64url([]byte{1,0,1})}}
 const n int64=1800000000
 signed:=func(iss,aud string,exp int64,alg string)string{
  h,_:=json.Marshal(map[string]string{"alg":alg,"kid":"test"})
  p,_:=json.Marshal(map[string]any{"iss":iss,"aud":aud,"sub":"123","iat":n-10,"exp":exp,"id":int64(987)})
  body:=b64url(h)+"."+b64url(p)
  digest:=sha256.Sum256([]byte(body))
  sig,err:=rsa.SignPKCS1v15(rand.Reader,key,crypto.SHA256,digest[:])
  if err!=nil{t.Fatal(err)}
  return body+"."+b64url(sig)
 }
 good:=signed(tgIssuer,"12345",n+60,"RS256")
 if c,err:=verifyTelegramJWT(good,"12345",keys,n);err!=nil||c.ID!=987{t.Fatalf("valid JWT: %v",err)}
 for _,token:=range []string{signed("https://example.org","12345",n+60,"RS256"),signed(tgIssuer,"wrong",n+60,"RS256"),signed(tgIssuer,"12345",n-1,"RS256"),signed(tgIssuer,"12345",n+60,"none"),good+"x"}{
  if _,err:=verifyTelegramJWT(token,"12345",keys,n);err==nil{t.Fatal("invalid JWT accepted")}
 }
 if _,err:=verifyTelegramJWT(good,"12345",nil,n);err==nil{t.Fatal("unsigned trust accepted")}
}

func TestTelegramWidgetCompletesVerifiedSessionPostgres(t *testing.T) {
 dsn:=os.Getenv("POSTA_TEST_PG")
 if dsn=="" {t.Skip("POSTA_TEST_PG not set")}
 ctx:=context.Background()
 d,err:=db.Open(ctx,dsn);if err!=nil{t.Fatal(err)}
 if _,err=d.Migrate(ctx);err!=nil{d.Close();t.Fatal(err)};d.Close()
 dir:=t.TempDir()
 a,err:=posta.New(ctx,config.Server{PostgresDSN:dsn,DataDir:dir,MediaDir:filepath.Join(dir,"media"),SecretKeyFile:filepath.Join(dir,"secret.key"),PublicURL:"https://posta.rocks",Dev:true})
 if err!=nil{t.Fatal(err)};defer a.Close()
 t.Setenv("POSTA_TELEGRAM_LOGIN_CLIENT_ID","123456789")
 sid,err:=a.SessionCreate(ctx,randUID());if err!=nil{t.Fatal(err)}
 uid:=a.SessionUser(ctx,sid)
 defer a.DB.Pool.Exec(ctx,"DELETE FROM users WHERE id=$1",uid)
 h:=New(a)
 prepared:=httptest.NewRecorder()
 r:=httptest.NewRequest("POST","https://posta.rocks/index.php?action=telegram_widget_prepare",nil)
 r.Header.Set("X-Posta","1");r.AddCookie(&http.Cookie{Name:config.SessionCookie,Value:sid})
 h.api(prepared,r)
 if prepared.Code!=200{t.Fatalf("prepare: %d %s",prepared.Code,prepared.Body.String())}
 var cfg struct{ClientID string `json:"client_id"`;Nonce string `json:"nonce"`}
 if err=json.Unmarshal(prepared.Body.Bytes(),&cfg);err!=nil||len(cfg.Nonce)!=64{t.Fatal("missing nonce",err)}
 defer a.DB.Pool.Exec(ctx,"DELETE FROM kv WHERE key=$1","tg_widget:"+cfg.Nonce)
 key,err:=rsa.GenerateKey(rand.Reader,2048);if err!=nil{t.Fatal(err)}
 keys:=[]tgKey{{Kty:"RSA",Alg:"RS256",Kid:"test",N:b64url(key.N.Bytes()),E:b64url([]byte{1,0,1})}}
 timestamp:=now()
 header,_:=json.Marshal(map[string]string{"alg":"RS256","kid":"test"})
 payload,_:=json.Marshal(map[string]any{"iss":tgIssuer,"aud":cfg.ClientID,"sub":"12345","id":timestamp*1000000+123,"iat":timestamp,"exp":timestamp+300,"nonce":cfg.Nonce,"name":"Test Telegram"})
 unsigned:=b64url(header)+"."+b64url(payload);digest:=sha256.Sum256([]byte(unsigned))
 signature,err:=rsa.SignPKCS1v15(rand.Reader,key,crypto.SHA256,digest[:]);if err!=nil{t.Fatal(err)}
 token:=unsigned+"."+b64url(signature)
 result:=httptest.NewRecorder()
 req:=httptest.NewRequest("POST","https://posta.rocks/index.php?action=telegram_widget_finish",nil)
 req.AddCookie(&http.Cookie{Name:config.SessionCookie,Value:sid})
 c:=&Ctx{W:result,R:req,A:a,Action:"telegram_widget_finish",In:jx.M{"nonce":cfg.Nonce,"id_token":token}}
 if err=h.bindUser(c);err!=nil{t.Fatal(err)}
 h.finish(c,func()(any,error){return telegramWidgetFinishWithVerifier(c,func(_ context.Context,tok,id string)(tgClaims,error){return verifyTelegramJWT(tok,id,keys,timestamp)})})
 if result.Code!=200||!strings.Contains(result.Body.String(),`"status":"done"`){t.Fatalf("finish: %d %s",result.Code,result.Body.String())}
 cookies:=result.Result().Cookies();if len(cookies)!=1||!cookies[0].Secure||!cookies[0].HttpOnly{t.Fatal("missing secure login cookie")}
 if a.SessionUser(ctx,sid)!=""||a.SessionUser(ctx,cookies[0].Value)!=uid||!a.UserHasIdentity(ctx,uid){t.Fatal("session did not rotate")}
 status:=httptest.NewRecorder()
 req=httptest.NewRequest("GET","https://posta.rocks/index.php?action=auth_status",nil)
 req.AddCookie(cookies[0]);h.api(status,req)
 if status.Code!=200||!strings.Contains(status.Body.String(),`"logged_in":true`)||!strings.Contains(status.Body.String(),`"telegram":true`){t.Fatal(fmt.Sprintf("auth status after success: %d %s",status.Code,status.Body.String()))}
}
