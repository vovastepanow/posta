package posta

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/proxy"
)

var proxyPlatforms = []string{"all", "dzen", "ok", "vk", "max", "meta", "x", "telegram", "youtube", "rutube", "tiktok", "reddit", "pinterest", "tumblr", "discord", "bluesky", "web"}

type ProxyInfo struct {
	ID string `json:"id"`
	Name string `json:"name"`
	Endpoint string `json:"endpoint"`
	Enabled bool `json:"enabled"`
	Platforms []string `json:"platforms"`
	Status string `json:"status"`
	LastError string `json:"last_error"`
	LastCheckedAt int64 `json:"last_checked_at"`
	LatencyMS int64 `json:"latency_ms"`
	ExternalIP string `json:"external_ip"`
	Country string `json:"country"`
	CreatedAt int64 `json:"created_at"`
}
type proxyEntry struct {
	ProxyInfo
	address *url.URL
}

// The cache belongs to one App, not to the process or a user's session.
type ProxyManager struct {
	app *App
	mu sync.Mutex
	entries []proxyEntry
	loaded time.Time
	cooldown map[string]time.Time
	next atomic.Uint64
	env *url.URL
	envInvalid bool
}

func newProxyManager(a *App) *ProxyManager {
	m := &ProxyManager{app:a, cooldown:make(map[string]time.Time)}
	if strings.TrimSpace(a.Cfg.RUProxyURL)!="" {
		var err error
		m.env,err=parseProxyURL(a.Cfg.RUProxyURL)
		m.envInvalid=err!=nil
	}
	return m
}

func parseProxyURL(raw string) (*url.URL,error) {
	u,err:=url.Parse(strings.TrimSpace(raw))
	if err!=nil || u==nil || (u.Scheme!="http" && u.Scheme!="https" && u.Scheme!="socks5") ||
		u.Hostname()=="" || u.Port()=="" || (u.Path!="" && u.Path!="/") || u.RawQuery!="" || u.ForceQuery || u.Fragment!="" || u.Opaque!="" {
		return nil,Bad("Укажите http://, https:// или socks5:// с адресом и портом.")
	}
	port,err:=strconv.Atoi(u.Port())
	if err!=nil || port<1 || port>65535 {return nil,Bad("Неверный порт прокси.")}
	if u.User!=nil {
		pass,ok:=u.User.Password()
		if !ok || u.User.Username()=="" || (u.Scheme!="socks5" && strings.Contains(u.User.Username(),":")) || len(u.User.Username())>255 || len(pass)>255 || strings.ContainsAny(u.User.Username()+pass,"\r\n\x00") {
			return nil,Bad("Некорректные данные авторизации прокси.")
		}
	}
	u.Path=""
	return u,nil
}
func proxyScope(scopes []string) ([]string,error) {
	out:=make([]string,0,len(scopes))
	for _,scope:=range scopes {
		scope=strings.ToLower(strings.TrimSpace(scope))
		if !contains(proxyPlatforms,scope){return nil,Bad("Неизвестная площадка прокси.")}
		if !contains(out,scope){out=append(out,scope)}
	}
	if len(out)==0{return nil,Bad("Выберите хотя бы одну площадку.")}
	if contains(out,"all"){return []string{"all"},nil}
	return out,nil
}
func proxyDomain(host,domain string) bool {return host==domain || strings.HasSuffix(host,"."+domain)}
func proxyPlatform(raw *url.URL) string {
	if raw==nil || (raw.Scheme!="http"&&raw.Scheme!="https") || raw.User!=nil {return ""}
	host:=strings.TrimSuffix(strings.ToLower(raw.Hostname()),".")
	if host=="" || net.ParseIP(host)!=nil || !strings.Contains(host,".") {return ""}
	// OAuth, AI and local/system requests must not be sent through the global pool.
	for _,d:=range []string{"openrouter.ai","oauth.telegram.org","id.vk.com","id.vk.ru","accounts.google.com","login.microsoftonline.com","localhost","local","internal","lan"} {
		if proxyDomain(host,d){return ""}
	}
	if strings.Contains(strings.ToLower(raw.Path),"oauth") || strings.Contains(strings.ToLower(raw.Path),"/access_token") {return ""}
	for _,group:=range []struct{scope string;domains []string}{
		{"dzen",[]string{"dzen.ru","zen.yandex.ru","dzeninfra.ru"}},
		{"ok",[]string{"ok.ru","okcdn.ru","mycdn.me","odnoklassniki.ru"}},
		{"vk",[]string{"vk.com","vk.ru","vkvideo.ru","userapi.com","vkcdn.com","vkuserphoto.ru","vkuser.net","vkuservideo.net","vkuseraudio.net","vk-cdn.net"}},
		{"max",[]string{"max.ru","oneme.ru"}},
		{"meta",[]string{"facebook.com","fbcdn.net","instagram.com","cdninstagram.com","threads.net"}},
		{"x",[]string{"x.com","twitter.com","twimg.com"}},
		{"telegram",[]string{"t.me","telegram.me","telegram.org","telesco.pe"}},
		{"youtube",[]string{"youtube.com","youtu.be","googlevideo.com","ytimg.com"}},
		{"rutube",[]string{"rutube.ru","rutube.net"}},
		{"tiktok",[]string{"tiktok.com","tiktokcdn.com","tiktokv.com"}},
		{"reddit",[]string{"reddit.com","redd.it","redditmedia.com"}},
		{"pinterest",[]string{"pinterest.com","pinimg.com"}},
		{"tumblr",[]string{"tumblr.com","tumblr.net"}},
	}{
		for _,d:=range group.domains {if proxyDomain(host,d){return group.scope}}
	}
	if proxyDomain(host,"discord.com")||proxyDomain(host,"discordapp.com")||proxyDomain(host,"discordapp.net"){return "discord"}
	if proxyDomain(host,"bsky.app")||proxyDomain(host,"bsky.social")||proxyDomain(host,"bsky.network"){return "bluesky"}
	if host=="www.googleapis.com" && (strings.HasPrefix(raw.Path,"/youtube/")||strings.HasPrefix(raw.Path,"/upload/youtube/")){return "youtube"}
	return "web"
}

func (m *ProxyManager) scope(raw *url.URL) string {
	scope:=proxyPlatform(raw)
	if scope==""||m==nil||m.app==nil{return scope}
	for _,s:=range []string{m.app.Cfg.PublicURL,m.app.Cfg.OllamaURL,m.app.Cfg.OpenRouterURL}{
		u,err:=url.Parse(s)
		if err==nil&&u.Hostname()!=""&&strings.EqualFold(strings.TrimSuffix(raw.Hostname(),"."),strings.TrimSuffix(u.Hostname(),".")){return ""}
	}
	return scope
}

const proxyColumns = "id,name,endpoint,enabled,platforms,status,last_error,last_checked_at,latency_ms,external_ip,country,created_at"

func (m *ProxyManager) List(ctx context.Context) ([]ProxyInfo,error) {
	rows,err:=m.app.DB.Pool.Query(ctx,"SELECT "+proxyColumns+" FROM proxies ORDER BY created_at,id")
	if err!=nil{return nil,err};defer rows.Close()
	out:=[]ProxyInfo{}
	for rows.Next(){
		var p ProxyInfo
		if err:=rows.Scan(&p.ID,&p.Name,&p.Endpoint,&p.Enabled,&p.Platforms,&p.Status,&p.LastError,&p.LastCheckedAt,&p.LatencyMS,&p.ExternalIP,&p.Country,&p.CreatedAt);err!=nil{return nil,err}
		out=append(out,p)
	}
	return out,rows.Err()
}
func (m *ProxyManager) invalidate(){m.mu.Lock();m.loaded=time.Time{};m.cooldown=make(map[string]time.Time);m.mu.Unlock()}

func (m *ProxyManager) Import(ctx context.Context, raw,name string, platforms []string) (int64,error) {
	scopes,err:=proxyScope(platforms);if err!=nil{return 0,err}
	name=strings.TrimSpace(name)
	if len(name)>120 || strings.ContainsAny(name,"\r\n\x00") || strings.Contains(name,"://"){return 0,Bad("Некорректное имя прокси.")}
	lines:=strings.Split(raw,"\n")
	if len(lines)>200 || len(raw)>128*1024{return 0,Bad("За один раз можно добавить до 200 прокси.")}
	var entries []proxyEntry
	for _,line:=range lines {
		if strings.TrimSpace(line)==""{continue}
		u,err:=parseProxyURL(line);if err!=nil{return 0,Bad("Один из адресов прокси имеет неверный формат.")}
		endpoint:=u.Scheme+"://"+u.Host
		label:=name;if label==""||len(lines)>1{label=endpoint}
		entries=append(entries,proxyEntry{ProxyInfo:ProxyInfo{ID:randHex(16),Name:label,Endpoint:endpoint,Platforms:scopes},address:u})
	}
	if len(entries)==0{return 0,Bad("Добавьте хотя бы один адрес прокси.")}
	var added int64
	err=m.app.DB.Tx(ctx,func(tx pgx.Tx)error{
		for _,p:=range entries{
			raw:=p.address.String()
			tag,err:=tx.Exec(ctx,`INSERT INTO proxies(id,name,url_enc,endpoint,fingerprint,platforms) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(fingerprint) DO NOTHING`,
				p.ID,p.Name,m.app.Box.Encrypt(raw,"proxy:"+p.ID),p.Endpoint,m.app.Box.MAC(raw),p.Platforms)
			if err!=nil{return err};added+=tag.RowsAffected()
		}
		return nil
	})
	if err!=nil{return 0,err};m.invalidate();return added,nil
}
func (m *ProxyManager) Update(ctx context.Context,id,name string, enabled bool, platforms []string) error {
	scopes,err:=proxyScope(platforms);if err!=nil{return err}
	name=strings.TrimSpace(name)
	if name==""||len(name)>120||strings.ContainsAny(name,"\r\n\x00")||strings.Contains(name,"://"){return Bad("Укажите короткое имя прокси.")}
	tag,err:=m.app.DB.Pool.Exec(ctx,`UPDATE proxies SET name=$2,enabled=$3,platforms=$4 WHERE id=$1`,id,name,enabled,scopes)
	if err!=nil{return err};if tag.RowsAffected()!=1{return Bad("Прокси не найден.")}
	m.invalidate();return nil
}
func (m *ProxyManager) Delete(ctx context.Context,id string) error {
	_,err:=m.app.DB.Pool.Exec(ctx,"DELETE FROM proxies WHERE id=$1",id)
	if err==nil{m.invalidate()};return err
}
func (m *ProxyManager) pool(ctx context.Context, scope string) ([]proxyEntry,error) {
	if m==nil || scope==""{return nil,nil}
	m.mu.Lock();defer m.mu.Unlock()
	if time.Since(m.loaded)>30*time.Second {
		rows,err:=m.app.DB.Pool.Query(ctx,`SELECT id,url_enc,platforms FROM proxies WHERE enabled ORDER BY id`)
		if err!=nil{return nil,errors.New("не удалось загрузить настройки прокси")}
		var next []proxyEntry
		for rows.Next(){
			var p proxyEntry;var enc string
			if err=rows.Scan(&p.ID,&enc,&p.Platforms);err!=nil{rows.Close();return nil,errors.New("не удалось прочитать настройки прокси")}
			raw,ok:=m.app.Box.Decrypt(enc,"proxy:"+p.ID)
			if ok{p.address,_=parseProxyURL(raw)}
			next=append(next,p)
		}
		err=rows.Err();rows.Close();if err!=nil{return nil,errors.New("не удалось загрузить настройки прокси")}
		m.entries=next;m.loaded=time.Now()
	}
	var exact,global []proxyEntry
	for _,p:=range m.entries{
		if contains(p.Platforms,scope){exact=append(exact,p)} else if contains(p.Platforms,"all"){global=append(global,p)}
	}
	if len(exact)==0{exact=global}
	// Explicit platform rules take precedence; the environment gateway is last.
	if len(exact)>1{
		n:=int((m.next.Add(1)-1)%uint64(len(exact)))
		exact=append(append([]proxyEntry{},exact[n:]...),exact[:n]...)
	}
	var ready,paused []proxyEntry
	for _,p:=range exact {
		if time.Now().Before(m.cooldown[p.ID+":"+scope]){paused=append(paused,p)}else{ready=append(ready,p)}
	}
	if contains([]string{"dzen","ok","vk","max"},scope){
		if m.env!=nil{
			entry:=proxyEntry{ProxyInfo:ProxyInfo{ID:"env"},address:m.env}
			if time.Now().Before(m.cooldown["env:"+scope]){paused=append(paused,entry)}else{ready=append(ready,entry)}
		}
		if m.envInvalid&&len(ready)==0&&len(paused)==0{return nil,errors.New("POSTA_RU_PROXY_URL: неверная настройка")}
	}
	if len(ready)==0 && len(paused)>0{return nil,errors.New("пул прокси временно недоступен")}
	return ready,nil
}

func (m *ProxyManager) failure(ctx context.Context,p proxyEntry,scope,reason string) {
	if errors.Is(ctx.Err(),context.Canceled){return}
	m.mu.Lock();if m.cooldown==nil{m.cooldown=make(map[string]time.Time)};m.cooldown[p.ID+":"+scope]=time.Now().Add(30*time.Second);m.mu.Unlock()
	if p.ID=="env"||m.app==nil||m.app.DB==nil{return}
	c,cancel:=context.WithTimeout(context.WithoutCancel(ctx),2*time.Second);defer cancel()
	_,_=m.app.DB.Pool.Exec(c,`UPDATE proxies SET status='error',last_error=$2 WHERE id=$1`,p.ID,reason)
}

// CONNECT to a locally validated destination IP, then net/http verifies the
// destination's original hostname. Do not let a proxy re-resolve user URLs.
type proxyBufferedConn struct{net.Conn;reader *bufio.Reader}
func(c *proxyBufferedConn)Read(p []byte)(int,error){return c.reader.Read(p)}
func proxyConnect(ctx context.Context,p *url.URL,address string)(net.Conn,error){
	dialer:=&net.Dialer{Timeout:6*time.Second}
	ctx,cancel:=context.WithTimeout(ctx,6*time.Second);defer cancel()
	if p.Scheme=="socks5"{
		var auth *proxy.Auth
		if p.User!=nil{pw,_:=p.User.Password();auth=&proxy.Auth{User:p.User.Username(),Password:pw}}
		d,err:=proxy.SOCKS5("tcp",p.Host,auth,dialer);if err!=nil{return nil,errors.New("SOCKS5 initialization failed")}
		cd,ok:=d.(proxy.ContextDialer);if !ok{return nil,errors.New("SOCKS5 context unavailable")}
		return cd.DialContext(ctx,"tcp",address)
	}
	conn,err:=dialer.DialContext(ctx,"tcp",p.Host);if err!=nil{return nil,errors.New("proxy connection failed")}
	raw:=conn
	stop:=context.AfterFunc(ctx,func(){raw.Close()})
	success:=false
	defer func(){stop();if !success{raw.Close()}}()
	deadline,_:=ctx.Deadline();_ = conn.SetDeadline(deadline)
	if p.Scheme=="https"{
		t:=tls.Client(conn,&tls.Config{ServerName:p.Hostname(),MinVersion:tls.VersionTLS12})
		if err=t.HandshakeContext(ctx);err!=nil{return nil,errors.New("proxy TLS failed")}
		conn=t
	}
	req:=&http.Request{Method:http.MethodConnect,URL:&url.URL{Opaque:address},Host:address,Header:make(http.Header)}
	if p.User!=nil{pw,_:=p.User.Password();req.Header.Set("Proxy-Authorization","Basic "+base64.StdEncoding.EncodeToString([]byte(p.User.Username()+":"+pw)))}
	if err=req.Write(conn);err!=nil{return nil,errors.New("proxy CONNECT failed")}
	r:=bufio.NewReader(conn)
	resp,err:=http.ReadResponse(r,req)
	if err!=nil||resp.StatusCode!=200{return nil,errors.New("proxy CONNECT rejected")}
	if !stop()||ctx.Err()!=nil{return nil,errors.New("proxy connection timeout")}
	_ = conn.SetDeadline(time.Time{})
	success=true
	return &proxyBufferedConn{Conn:conn,reader:r},nil
}

func (m *ProxyManager) recovered(ctx context.Context,p proxyEntry,scope string) {
	m.mu.Lock()
	_,failed:=m.cooldown[p.ID+":"+scope]
	delete(m.cooldown,p.ID+":"+scope)
	m.mu.Unlock()
	if !failed||p.ID=="env"||m.app==nil||m.app.DB==nil{return}
	c,cancel:=context.WithTimeout(context.WithoutCancel(ctx),2*time.Second);defer cancel()
	_,_=m.app.DB.Pool.Exec(c,`UPDATE proxies SET status='ok',last_error='' WHERE id=$1 AND status='error'`,p.ID)
}

type proxyRoundTripper struct{manager *ProxyManager;direct http.RoundTripper;addresses []string}
func (t proxyRoundTripper) CloseIdleConnections() {
	if c,ok:=t.direct.(interface{CloseIdleConnections()});ok{c.CloseIdleConnections()}
}
func (t proxyRoundTripper) RoundTrip(req *http.Request)(*http.Response,error){
	m:=t.manager
	delegated:=false
	defer func(){if !delegated&&req.Body!=nil{_ = req.Body.Close()}}()
	scope:=m.scope(req.URL)
	pool,err:=m.pool(req.Context(),scope)
	if err!=nil{return nil,err}
	if len(pool)==0{delegated=true;return t.direct.RoundTrip(req)}
	addresses:=t.addresses
	if len(addresses)==0{
		_,addresses,err=publicResolveAddresses(req.URL.String(),lookupPublicHost)
		if err!=nil{return nil,err}
	}
	retry:=req.Method==http.MethodGet||req.Method==http.MethodHead
	if req.Body!=nil && req.Body!=http.NoBody{retry=false}
	limit:=1;if retry{limit=min(len(pool),3)}
	for i,p:=range pool[:limit]{
		if i>0 {
			if _,leased:=req.Context().Value(autopilotLeaseContextKey{}).(*autopilotJob);leased {
				gate,ok:=req.Context().Value(autopilotNetworkGateKey{}).(func(context.Context)error)
				if !ok||gate==nil{return nil,errors.New("autopilot proxy retry budget unavailable")}
				if err:=gate(req.Context());err!=nil{return nil,err}
			}
		}
		if err:=req.Context().Err();err!=nil{return nil,err}
		if p.address==nil{m.failure(req.Context(),p,scope,"не удалось расшифровать адрес");continue}
		transport:=proxyPinnedTransport(p.address,addresses)
		if !retry{transport.ResponseHeaderTimeout=0}
		delegated=true
		resp,e:=transport.RoundTrip(req)
		if e!=nil{
			m.failure(req.Context(),p,scope,"сетевая ошибка прокси")
			if i+1==limit{return nil,errors.New("нет связи через прокси")}
			continue
		}
		if resp.StatusCode==403 || resp.StatusCode==429 || resp.StatusCode==407 {
			m.failure(req.Context(),p,scope,fmt.Sprintf("HTTP %d",resp.StatusCode))
			if i+1<limit && !(resp.StatusCode==429 && resp.Header.Get("Retry-After")!="") {
				resp.Body.Close();continue
			}
		}else if resp.StatusCode>=200&&resp.StatusCode<400{m.recovered(req.Context(),p,scope)}
		return resp,nil
	}
	return nil,errors.New("нет доступного прокси")
}
func proxyPinnedTransport(p *url.URL,addresses []string)*http.Transport{
	return &http.Transport{
		DisableKeepAlives:true, TLSHandshakeTimeout:6*time.Second, ResponseHeaderTimeout:8*time.Second,
		DialContext:func(ctx context.Context,_,_ string)(net.Conn,error){
			return dialPublicAddresses(ctx,addresses,func(c context.Context,_,addr string)(net.Conn,error){return proxyConnect(c,p,addr)})
		},
	}
}
func (m *ProxyManager) Wrap(direct http.RoundTripper, addresses []string) http.RoundTripper {
	if direct==nil{direct=http.DefaultTransport}
	if m==nil{return direct}
	return proxyRoundTripper{m,direct,addresses}
}

func (m *ProxyManager) Check(ctx context.Context,id string) error {
	var enc string
	if err:=m.app.DB.Pool.QueryRow(ctx,"SELECT url_enc FROM proxies WHERE id=$1",id).Scan(&enc);err!=nil{return Bad("Прокси не найден.")}
	raw,ok:=m.app.Box.Decrypt(enc,"proxy:"+id)
	if !ok{return Bad("Не удалось расшифровать прокси.")}
	p,err:=parseProxyURL(raw);if err!=nil{return err}
	ctx,cancel:=context.WithTimeout(ctx,15*time.Second);defer cancel()
	start:=time.Now()
	status,reason,ip,country:="error","проверка прокси не удалась","",""
	const target="https://ipwho.is/"
	_,addresses,e:=publicResolveAddresses(target,lookupPublicHost)
	if e==nil{
		client:=&http.Client{Transport:proxyPinnedTransport(p,addresses),CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
		req,_:=http.NewRequestWithContext(ctx,http.MethodGet,target,nil)
		if resp,e:=client.Do(req);e==nil{
			var result struct{Success bool;IP string;CountryCode string `json:"country_code"`}
			if resp.StatusCode==200 && json.NewDecoder(io.LimitReader(resp.Body,65536)).Decode(&result)==nil && result.Success && net.ParseIP(result.IP)!=nil && len(result.CountryCode)==2 {
				status,reason,ip,country="ok","",result.IP,result.CountryCode
			}
			resp.Body.Close()
		}
	}
	// Persist even if the request's network timeout expired.
	saveCtx,done:=context.WithTimeout(context.WithoutCancel(ctx),3*time.Second);defer done()
	_,err=m.app.DB.Pool.Exec(saveCtx,`UPDATE proxies SET status=$2,last_error=$3,external_ip=$4,country=$5,last_checked_at=$6,latency_ms=$7 WHERE id=$1`,
		id,status,reason,ip,country,time.Now().Unix(),time.Since(start).Milliseconds())
	if err==nil{m.invalidate()};return err
}
