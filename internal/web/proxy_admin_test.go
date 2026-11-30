package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/posta"
)

func TestProxyAdminPostgres(t *testing.T){
	dsn:=os.Getenv("POSTA_TEST_PG")
	if dsn==""{t.Skip("POSTA_TEST_PG not set")}
	ctx:=context.Background()
	d,err:=db.Open(ctx,dsn);if err!=nil{t.Fatal(err)}
	if _,err=d.Migrate(ctx);err!=nil{d.Close();t.Fatal(err)};d.Close()
	dir:=t.TempDir()
	a,err:=posta.New(ctx,config.Server{PostgresDSN:dsn,DataDir:dir,MediaDir:filepath.Join(dir,"media"),SecretKeyFile:filepath.Join(dir,"secret.key"),PublicURL:"https://posta.rocks",Dev:true})
	if err!=nil{t.Fatal(err)};defer a.Close()
	login:="proxy-test-"+randUID()[:12]
	if _,_,err=a.OwnerCreate(ctx,login);err!=nil{t.Fatal(err)}
	var uid string
	if err=a.DB.Pool.QueryRow(ctx,"SELECT id FROM users WHERE login=$1",login).Scan(&uid);err!=nil{t.Fatal(err)}
	defer a.DB.Pool.Exec(ctx,"DELETE FROM users WHERE id=$1",uid)
	defer a.DB.Pool.Exec(ctx,`UPDATE kv SET value=value-$1::text WHERE key='admin:owners'`,uid)
	sid,err:=a.SessionCreate(ctx,uid);if err!=nil{t.Fatal(err)}
	server:=New(a)
	call:=func(method,action,body string)*httptest.ResponseRecorder{
		r:=httptest.NewRequest(method,"https://posta.rocks/index.php?action="+action,strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name:config.SessionCookie,Value:sid})
		if method=="POST"{r.Header.Set("X-Posta","1");r.Header.Set("Content-Type","application/json")}
		w:=httptest.NewRecorder();server.api(w,r);return w
	}
	host:="proxy-"+randUID()[:12]+".example:8080"
	raw:="http://test-user:test-proxy-password@"+host
	defer a.DB.Pool.Exec(ctx,"DELETE FROM proxies WHERE endpoint=$1","http://"+host)
	in,_:=json.Marshal(map[string]any{"name":"test","urls":raw+"\n"+raw,"platforms":[]string{"dzen","ok"},"role":"scraper","priority":20})
	w:=call("POST","admin_proxy_import",string(in))
	if w.Code!=200||!strings.Contains(w.Body.String(),`"added":1`){t.Fatalf("import status %d %s",w.Code,w.Body.String())}
	var id,enc string
	if err=a.DB.Pool.QueryRow(ctx,"SELECT id,url_enc FROM proxies WHERE endpoint=$1","http://"+host).Scan(&id,&enc);err!=nil{t.Fatal(err)}
	if strings.Contains(enc,"test-proxy-password"){t.Fatal("proxy password stored as plaintext")}
	if plain,ok:=a.Box.Decrypt(enc,"proxy:"+id);!ok||plain!=raw{t.Fatal("encrypted address cannot be restored")}
	w=call("GET","admin_proxies","")
	if w.Code!=200||!strings.Contains(w.Body.String(),host)||strings.Contains(w.Body.String(),"test-proxy-password")||strings.Contains(w.Body.String(),"url_enc"){t.Fatalf("unsafe list or status %d",w.Code)}
	updated,_:=json.Marshal(map[string]any{"id":id,"name":"renamed","enabled":false,"platforms":[]string{"vk"},"role":"media","priority":10})
	if w=call("POST","admin_proxy_update",string(updated));w.Code!=200{t.Fatalf("update %d %s",w.Code,w.Body.String())}
	var enabled bool
	var name string
	var platforms []string
	var role string;var priority int
	if err=a.DB.Pool.QueryRow(ctx,"SELECT name,enabled,platforms,role,priority FROM proxies WHERE id=$1",id).Scan(&name,&enabled,&platforms,&role,&priority);err!=nil||name!="renamed"||enabled||len(platforms)!=1||platforms[0]!="vk"||role!="media"||priority!=10{t.Fatal("update not persisted",err)}
	del,_:=json.Marshal(map[string]string{"id":id})
	_ = del
	r:=httptest.NewRequest(http.MethodDelete,"https://posta.rocks/api/admin/proxies/"+id,nil)
	r.AddCookie(&http.Cookie{Name:config.SessionCookie,Value:sid});r.Header.Set("X-Posta","1")
	w=httptest.NewRecorder();server.proxyREST(w,r)
	if w.Code!=200{t.Fatalf("REST delete %d %s",w.Code,w.Body.String())}
	var count int
	if err=a.DB.Pool.QueryRow(ctx,"SELECT count(*) FROM proxies WHERE id=$1",id).Scan(&count);err!=nil||count!=0{t.Fatal("proxy not deleted")}
}
