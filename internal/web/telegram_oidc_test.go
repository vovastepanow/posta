package web

import (
 "crypto"
 "crypto/rand"
 "crypto/rsa"
 "crypto/sha256"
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
