package posta

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	proxycore "posta/internal/proxy"
)

func testProxyAddress(t *testing.T, raw string) *url.URL {
	t.Helper()
	u,err:=parseProxyURL(raw)
	if err!=nil{t.Fatal(err)}
	return u
}
func TestProxyRoutingAndURLValidation(t *testing.T) {
	for raw,want:=range map[string]string{
		"https://dzen.ru/a/1":"dzen","https://m.ok.ru/group/1":"ok",
		"https://vd1.okcdn.ru/video":"ok","https://api.vk.com/method/wall.get":"vk",
		"https://platform-api2.max.ru/chats":"max","https://api.telegram.org/bot123/getMe":"telegram",
		"https://graph.facebook.com/v1/posts":"meta","https://api.x.com/2/users/me":"x",
		"https://www.googleapis.com/upload/youtube/v3/videos":"youtube",
		"https://vk.com.evil.example/x":"web","https://openrouter.ai/api/v1/chat/completions":"",
		"https://id.vk.com/oauth2/auth":"","https://oauth.telegram.org/js/telegram-login.js":"",
		"http://localhost:11434/api/chat":"","http://127.0.0.1/":"",
	}{
		u,err:=url.Parse(raw)
		if err!=nil||proxyPlatform(u)!=want{t.Errorf("%s: got %q want %q (%v)",raw,proxyPlatform(u),want,err)}
	}
	for _,raw:=range []string{"http://user:pass@proxy.example:8080","https://proxy.example:443","socks5://u:p@proxy.example:1080"}{
		testProxyAddress(t,raw)
	}
	for _,raw:=range []string{"ftp://proxy.example:21","http://proxy.example","http://proxy.example:0","http://proxy.example:8080/path","socks5://proxy.example:1080?x=1","http://user@proxy.example:80"}{
		if _,err:=parseProxyURL(raw);err==nil{t.Errorf("accepted invalid proxy URL: %s",raw)}
	}
	if _,err:=proxyScope([]string{"unknown"});err==nil{t.Fatal("unknown scope accepted")}
}
func testProxyManager(entries ...proxyEntry) *ProxyManager{
	return &ProxyManager{entries:entries,loaded:time.Now(),cooldown:make(map[string]time.Time)}
}
func TestProxyPoolScopeAndFailClosed(t *testing.T){
	p:=testProxyAddress(t,"http://proxy.example:8080")
	m:=testProxyManager(
		proxyEntry{ProxyInfo:ProxyInfo{ID:"global",Platforms:[]string{"all"}},address:p},
		proxyEntry{ProxyInfo:ProxyInfo{ID:"specific",Platforms:[]string{"vk"}},address:p},
	)
	m.env=testProxyAddress(t,"socks5://fallback.example:1080")
	ctx:=context.Background()
	pool,err:=m.pool(ctx,"vk")
	if err!=nil||len(pool)!=1||pool[0].ID!="specific"{t.Fatalf("VK priority: %v",err)}
	pool,err=m.pool(ctx,"dzen")
	if err!=nil||len(pool)!=1||pool[0].ID!="global"{t.Fatalf("global fallback: %v",err)}
	pool,err=m.pool(ctx,"")
	if err!=nil||len(pool)!=0{t.Fatal("protected scope routed")}
	m.failure(ctx,proxyEntry{ProxyInfo:ProxyInfo{ID:"specific"}},"vk","failed")
	m.failure(ctx,proxyEntry{ProxyInfo:ProxyInfo{ID:"env"}},"vk","failed")
	if _,err=m.pool(ctx,"vk");err==nil{t.Fatal("configured but unavailable pool must fail closed")}
}

type proxyTestRoundTripper func(*http.Request)(*http.Response,error)
func (f proxyTestRoundTripper) RoundTrip(r *http.Request)(*http.Response,error){return f(r)}

// The fake proxy receives a pinned IP, then answers the origin HTTP request.
// No external DNS or network is needed for the test.
func proxyTestServer(t *testing.T, code int, retryAfter bool, calls *atomic.Int64) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		calls.Add(1)
		if r.Method!="CONNECT"||r.Host!="203.0.113.11:80"{t.Errorf("unexpected CONNECT %s %s",r.Method,r.Host);w.WriteHeader(400);return}
		if r.Header.Get("Proxy-Authorization")!="Basic "+base64.StdEncoding.EncodeToString([]byte("user:pass")){t.Error("proxy auth missing")}
		conn,buf,err:=w.(http.Hijacker).Hijack()
		if err!=nil{t.Error(err);return};defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(4*time.Second))
		_,_=buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n");if err=buf.Flush();err!=nil{return}
		origin,err:=http.ReadRequest(buf.Reader);if err!=nil{t.Error(err);return}
		if origin.Host!="vk.com"||origin.Header.Get("Proxy-Authorization")!=""{t.Error("origin hostname or credentials incorrect")}
		if origin.Body!=nil{_,_=io.Copy(io.Discard,origin.Body);origin.Body.Close()}
		header:="";if retryAfter{header="Retry-After: 120\r\n"}
		_,_=fmt.Fprintf(buf,"HTTP/1.1 %d %s\r\n%sContent-Length: 2\r\nConnection: close\r\n\r\nok",code,http.StatusText(code),header)
		_=buf.Flush()
	}))
}
func TestProxyHTTPFailoverAndNoDuplicatePost(t *testing.T){
	var aCalls,bCalls atomic.Int64
	first:=proxyTestServer(t,403,false,&aCalls);defer first.Close()
	second:=proxyTestServer(t,200,false,&bCalls);defer second.Close()
	makeManager:=func(firstURL string)*ProxyManager{return testProxyManager(
		proxyEntry{ProxyInfo:ProxyInfo{ID:"first",Platforms:[]string{"vk"}},address:testProxyAddress(t,strings.Replace(firstURL,"://","://user:pass@",1))},
		proxyEntry{ProxyInfo:ProxyInfo{ID:"second",Platforms:[]string{"vk"}},address:testProxyAddress(t,strings.Replace(second.URL,"://","://user:pass@",1))},
	)}
	direct:=proxyTestRoundTripper(func(*http.Request)(*http.Response,error){return nil,errors.New("unexpected direct request")})
	call:=func(m *ProxyManager,method string,body io.Reader,want int){
		t.Helper()
		req,err:=http.NewRequest(method,"http://vk.com/test",body);if err!=nil{t.Fatal(err)}
		res,err:=m.Wrap(direct,[]string{"203.0.113.11:80"}).RoundTrip(req)
		if err!=nil{t.Fatal(err)};defer res.Body.Close()
		if res.StatusCode!=want{t.Fatalf("status %d want %d",res.StatusCode,want)}
	}
	call(makeManager(first.URL),"GET",nil,200)
	if aCalls.Load()!=1||bCalls.Load()!=1{t.Fatal("GET did not fail over")}
	call(makeManager(first.URL),"POST",strings.NewReader("post"),403)
	if aCalls.Load()!=2||bCalls.Load()!=1{t.Fatal("POST was retried")}
	var limitedCalls atomic.Int64
	limited:=proxyTestServer(t,429,true,&limitedCalls);defer limited.Close()
	call(makeManager(limited.URL),"GET",nil,429)
	if limitedCalls.Load()!=1||bCalls.Load()!=1{t.Fatal("Retry-After was ignored")}
}
func TestProxySOCKS5AuthenticatedTunnel(t *testing.T){
	ln,err:=net.Listen("tcp4","127.0.0.1:0");if err!=nil{t.Fatal(err)};defer ln.Close()
	result:=make(chan error,1)
	go func(){
		c,err:=ln.Accept();if err!=nil{result<-err;return};defer c.Close()
		_ = c.SetDeadline(time.Now().Add(4*time.Second))
		read:=func(n int)([]byte,error){p:=make([]byte,n);_,e:=io.ReadFull(c,p);return p,e}
		run:=func()error{
			h,e:=read(2);if e!=nil{return e};if h[0]!=5{return errors.New("bad greeting")}
			if _,e=read(int(h[1]));e!=nil{return e}
			if _,e=c.Write([]byte{5,2});e!=nil{return e}
			h,e=read(2);if e!=nil{return e};if h[0]!=1{return errors.New("bad auth")}
			user,e:=read(int(h[1]));if e!=nil{return e}
			n,e:=read(1);if e!=nil{return e};pass,e:=read(int(n[0]));if e!=nil{return e}
			if string(user)!="user"||string(pass)!="pass"{return errors.New("credentials missing")}
			if _,e=c.Write([]byte{1,0});e!=nil{return e}
			h,e=read(4);if e!=nil{return e};if h[0]!=5||h[1]!=1||h[3]!=1{return errors.New("destination not pinned IPv4")}
			addr,e:=read(6);if e!=nil{return e}
			if addr[0]!=203||addr[1]!=0||addr[2]!=113||addr[3]!=11||addr[4]!=1||addr[5]!=187{return errors.New("wrong destination")}
			if _,e=c.Write([]byte{5,0,0,1,0,0,0,0,0,0});e!=nil{return e}
			p,e:=read(2);if e!=nil{return e};_,e=c.Write(p);return e
		}
		result<-run()
	}()
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
	c,err:=proxyConnect(ctx,testProxyAddress(t,"socks5://user:pass@"+ln.Addr().String()),"203.0.113.11:443")
	if err!=nil{t.Fatal(err)};defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3*time.Second))
	if _,err=c.Write([]byte("ok"));err!=nil{t.Fatal(err)}
	var buf [2]byte
	if _,err=io.ReadFull(c,buf[:]);err!=nil||string(buf[:])!="ok"{t.Fatalf("tunnel %q %v",buf,err)}
	if err=<-result;err!=nil{t.Fatal(err)}
}

func TestProxyRoleIsolationAndPriority(t *testing.T){
	p:=testProxyAddress(t,"http://proxy.example:8080")
	m:=testProxyManager(
		proxyEntry{ProxyInfo:ProxyInfo{ID:"paid",Role:proxycore.Scraper,Platforms:[]string{"all"},Priority:1},address:p},
		proxyEntry{ProxyInfo:ProxyInfo{ID:"media-later",Role:proxycore.Media,Platforms:[]string{"vk"},Priority:100},address:p},
		proxyEntry{ProxyInfo:ProxyInfo{ID:"media-first",Role:proxycore.Media,Platforms:[]string{"vk"},Priority:10},address:p},
	)
	ctx:=context.Background()
	media,err:=m.pool(ctx,"vk",proxycore.Media)
	if err!=nil||len(media)!=2||media[0].ID!="media-first"{t.Fatalf("bad media pool: %v",err)}
	scraper,err:=m.pool(ctx,"vk",proxycore.Scraper)
	if err!=nil||len(scraper)!=1||scraper[0].ID!="paid"{t.Fatalf("bad scraper pool: %v",err)}
	if pool,err:=m.pool(ctx,"ok",proxycore.Media);err!=nil||len(pool)!=0{t.Fatal("media borrowed paid scraper")}
	m.failure(ctx,scraper[0],"vk","failed",proxycore.Scraper)
	if _,err:=m.pool(ctx,"vk",proxycore.Scraper);err==nil{t.Fatal("failed scraper pool went direct")}
	if pool,err:=m.pool(ctx,"vk",proxycore.Media);err!=nil||len(pool)!=2{t.Fatal("scraper error affected media")}
	if _,err:=m.ScraperClient("vk");err==nil{t.Fatal("strict client accepted failed pool")}
	if _,err:=m.MediaClient("ok");err!=nil{t.Fatal(err)}
	empty:=testProxyManager()
	empty.envRoles=map[string]proxyEntry{"ru:scraper":{ProxyInfo:ProxyInfo{ID:"env:ru:scraper"},address:p}}
	if pool,err:=empty.pool(ctx,"vk",proxycore.Scraper);err!=nil||len(pool)!=1{t.Fatal("environment fallback missing")}
	if pool,err:=empty.pool(ctx,"vk",proxycore.Media);err!=nil||len(pool)!=0{t.Fatal("environment role leaked")}
	empty.hasDB=true
	if pool,err:=empty.pool(ctx,"vk",proxycore.Scraper);err!=nil||len(pool)!=0{t.Fatal("environment used with nonempty table")}
}

func TestProxySingleGatewayRetries(t *testing.T){
	var calls atomic.Int64
	srv:=proxyTestServer(t,403,false,&calls);defer srv.Close()
	m:=testProxyManager(proxyEntry{ProxyInfo:ProxyInfo{ID:"gateway",Role:proxycore.Scraper,Platforms:[]string{"vk"}},address:testProxyAddress(t,strings.Replace(srv.URL,"://","://user:pass@",1))})
	direct:=proxyTestRoundTripper(func(*http.Request)(*http.Response,error){t.Error("direct fallback");return nil,errors.New("direct fallback")})
	req,_:=http.NewRequest("GET","http://vk.com/test",nil)
	r,err:=m.WrapRole(direct,[]string{"203.0.113.11:80"},proxycore.Scraper,"vk",true).RoundTrip(req)
	if r!=nil{r.Body.Close()}
	if err==nil||calls.Load()!=3{t.Fatalf("want three attempts and error, got %d %v",calls.Load(),err)}
}
