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
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	proxycore "posta/internal/proxy"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/proxy"
)

var proxyPlatforms = []string{"all", "dzen", "ok", "vk", "max", "meta", "instagram", "threads", "x", "telegram", "youtube", "rutube", "tiktok", "reddit", "pinterest", "tumblr", "discord", "bluesky", "web"}

type ProxyInfo struct {
	ID string `json:"id"`
	Name string `json:"name"`
	Role proxycore.Role `json:"role"`
	Priority int `json:"priority"`
	BytesUsed int64 `json:"bytes_used"`
	QuotaKey string `json:"quota_key,omitempty"`
	QuotaLimitBytes int64 `json:"quota_limit_bytes"`
	QuotaChargedBytes int64 `json:"quota_charged_bytes"`
	RequestsCount int64 `json:"requests_count"`
	ErrorsCount int64 `json:"errors_count"`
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
	hasDB bool
	envRoles map[string]proxyEntry
	metrics proxycore.Metrics
}

func newProxyManager(a *App) *ProxyManager {
	m := &ProxyManager{app:a, cooldown:make(map[string]time.Time)}
	if strings.TrimSpace(a.Cfg.RUProxyURL)!="" {
		var err error
		m.env,err=parseProxyURL(a.Cfg.RUProxyURL)
		m.envInvalid=err!=nil
	}
	m.envRoles=make(map[string]proxyEntry)
	for key,raw:=range map[string]string{
		"ru:scraper":a.Cfg.RUScraperProxy,"global:scraper":a.Cfg.GlobalScraperProxy,
		"ru:media":a.Cfg.RUMediaProxy,"global:media":a.Cfg.GlobalMediaProxy,
	}{
		if strings.TrimSpace(raw)==""{continue}
		address,_:=parseProxyURL(raw)
		m.envRoles[key]=proxyEntry{ProxyInfo:ProxyInfo{ID:"env:"+key},address:address}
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
	for _,d:=range []string{"openrouter.ai","api.mymemory.translated.net","oauth.telegram.org","id.vk.com","id.vk.ru","accounts.google.com","login.microsoftonline.com","localhost","local","internal","lan"} {
		if proxyDomain(host,d){return ""}
	}
	if strings.Contains(strings.ToLower(raw.Path),"oauth") || strings.Contains(strings.ToLower(raw.Path),"/access_token") {return ""}
	for _,group:=range []struct{scope string;domains []string}{
		{"dzen",[]string{"dzen.ru","zen.yandex.ru","dzeninfra.ru"}},
		{"ok",[]string{"ok.ru","okcdn.ru","mycdn.me","odnoklassniki.ru"}},
		{"vk",[]string{"vk.com","vk.ru","vkvideo.ru","userapi.com","vkcdn.com","vkuserphoto.ru","vkuser.net","vkuservideo.net","vkuseraudio.net","vk-cdn.net"}},
		{"max",[]string{"max.ru","oneme.ru"}},
		{"instagram",[]string{"instagram.com","cdninstagram.com"}},
		{"threads",[]string{"threads.net","threads.com"}},
		{"meta",[]string{"facebook.com","fbcdn.net"}},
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

const proxyColumns = "id,name,endpoint,enabled,platforms,status,last_error,last_checked_at,latency_ms,external_ip,country,created_at,role,priority,bytes_used,requests_count,errors_count,COALESCE(quota_key,''),COALESCE((SELECT limit_bytes FROM proxy_traffic_quotas q WHERE q.quota_key=proxies.quota_key),0),COALESCE((SELECT charged_bytes FROM proxy_traffic_quotas q WHERE q.quota_key=proxies.quota_key),0)"

func (m *ProxyManager) List(ctx context.Context) ([]ProxyInfo,error) {
	rows,err:=m.app.DB.Pool.Query(ctx,"SELECT "+proxyColumns+" FROM proxies ORDER BY created_at,id")
	if err!=nil{return nil,err};defer rows.Close()
	out:=[]ProxyInfo{}
	for rows.Next(){
		var p ProxyInfo
		if err:=rows.Scan(&p.ID,&p.Name,&p.Endpoint,&p.Enabled,&p.Platforms,&p.Status,&p.LastError,&p.LastCheckedAt,&p.LatencyMS,&p.ExternalIP,&p.Country,&p.CreatedAt,&p.Role,&p.Priority,&p.BytesUsed,&p.RequestsCount,&p.ErrorsCount,&p.QuotaKey,&p.QuotaLimitBytes,&p.QuotaChargedBytes);err!=nil{return nil,err}
		out=append(out,p)
	}
	return out,rows.Err()
}
func (m *ProxyManager) invalidate(){m.mu.Lock();m.loaded=time.Time{};m.cooldown=make(map[string]time.Time);m.mu.Unlock()}

func (m *ProxyManager) Import(ctx context.Context, raw,name string, platforms []string) (int64,error) {
	return m.ImportRole(ctx,raw,name,platforms,proxycore.Scraper,100)
}
func (m *ProxyManager) ImportRole(ctx context.Context, raw,name string, platforms []string, role proxycore.Role,priority int) (int64,error) {
	if !proxycore.ValidRole(role)||priority<0||priority>10000{return 0,Bad("Некорректная роль или приоритет.")}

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
			tag,err:=tx.Exec(ctx,`INSERT INTO proxies(id,name,url_enc,endpoint,fingerprint,platforms,role,priority) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(fingerprint) DO NOTHING`,
				p.ID,p.Name,m.app.Box.Encrypt(raw,"proxy:"+p.ID),p.Endpoint,m.app.Box.MAC(raw),p.Platforms,role,priority)
			if err!=nil{return err};added+=tag.RowsAffected()
		}
		return nil
	})
	if err!=nil{return 0,err};m.invalidate();return added,nil
}
func (m *ProxyManager) Update(ctx context.Context,id,name string, enabled bool, platforms []string) error {
	var role proxycore.Role;var priority int
	if err:=m.app.DB.Pool.QueryRow(ctx,"SELECT role,priority FROM proxies WHERE id=$1",id).Scan(&role,&priority);err!=nil{return Bad("Прокси не найден.")}
	return m.UpdateRole(ctx,id,name,enabled,platforms,role,priority,"")
}
func (m *ProxyManager) UpdateRole(ctx context.Context,id,name string, enabled bool, platforms []string,role proxycore.Role,priority int,raw string) error {
	if !proxycore.ValidRole(role)||priority<0||priority>10000{return Bad("Некорректная роль или приоритет.")}

	scopes,err:=proxyScope(platforms);if err!=nil{return err}
	name=strings.TrimSpace(name)
	if name==""||len(name)>120||strings.ContainsAny(name,"\r\n\x00")||strings.Contains(name,"://"){return Bad("Укажите короткое имя прокси.")}
	var encrypted,endpoint,fingerprint string
	if strings.TrimSpace(raw)!=""{
		u,err:=parseProxyURL(raw);if err!=nil{return err}
		encrypted=m.app.Box.Encrypt(u.String(),"proxy:"+id);endpoint=u.Scheme+"://"+u.Host;fingerprint=m.app.Box.MAC(u.String())
	}
	tag,err:=m.app.DB.Pool.Exec(ctx,`UPDATE proxies SET name=$2,enabled=$3,platforms=$4,role=$5,priority=$6,
		url_enc=CASE WHEN $7='' THEN url_enc ELSE $7 END,
		endpoint=CASE WHEN $7='' THEN endpoint ELSE $8 END,
		fingerprint=CASE WHEN $7='' THEN fingerprint ELSE $9 END,
		status=CASE WHEN $7='' THEN status ELSE 'unchecked' END,
		last_error=CASE WHEN $7='' THEN last_error ELSE '' END
		WHERE id=$1`,id,name,enabled,scopes,role,priority,encrypted,endpoint,fingerprint)
	if err!=nil{return err};if tag.RowsAffected()!=1{return Bad("Прокси не найден.")}
	m.invalidate();return nil
}
func (m *ProxyManager) Delete(ctx context.Context,id string) error {
	_,err:=m.app.DB.Pool.Exec(ctx,"DELETE FROM proxies WHERE id=$1",id)
	if err==nil{m.invalidate()};return err
}
func (m *ProxyManager) pool(ctx context.Context, scope string, roles ...proxycore.Role) ([]proxyEntry,error) {
	role:=proxycore.Scraper
	if len(roles)>0{role=roles[0]}
	if m==nil || scope==""||role==proxycore.Direct{return nil,nil}
	m.mu.Lock();defer m.mu.Unlock()
	if time.Since(m.loaded)>30*time.Second {
		rows,err:=m.app.DB.Pool.Query(ctx,`SELECT id,url_enc,platforms,role,priority,COALESCE(quota_key,'') FROM proxies WHERE enabled ORDER BY priority,id`)
		if err!=nil{return nil,errors.New("не удалось загрузить настройки прокси")}
		var next []proxyEntry
		for rows.Next(){
			var p proxyEntry;var enc string
			if err=rows.Scan(&p.ID,&enc,&p.Platforms,&p.Role,&p.Priority,&p.QuotaKey);err!=nil{rows.Close();return nil,errors.New("не удалось прочитать настройки прокси")}
			raw,ok:=m.app.Box.Decrypt(enc,"proxy:"+p.ID)
			if ok{p.address,_=parseProxyURL(raw)}
			next=append(next,p)
		}
		err=rows.Err();rows.Close();if err!=nil{return nil,errors.New("не удалось загрузить настройки прокси")}
		if err=m.app.DB.Pool.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM proxies)").Scan(&m.hasDB);err!=nil{return nil,errors.New("не удалось загрузить настройки прокси")}
		m.entries=next;m.loaded=time.Now()
	}
	var exact,global []proxyEntry
	for _,p:=range m.entries{
		configured:=p.Role;if configured==""{configured=proxycore.Scraper}
		if !proxycore.Matches(configured,role){continue}
		if contains(p.Platforms,scope)||(contains([]string{"instagram","threads"},scope)&&contains(p.Platforms,"meta")){exact=append(exact,p)} else if contains(p.Platforms,"all"){global=append(global,p)}
	}
	if len(exact)==0{exact=global}
	ru:=contains([]string{"dzen","ok","vk","max"},scope)
	if !m.hasDB&&len(m.entries)==0 {
		region:="global";if ru{region="ru"}
		if p,ok:=m.envRoles[region+":"+string(role)];ok{exact=append(exact,p)}else if ru&&role==proxycore.Scraper&&(m.env!=nil||m.envInvalid){
			exact=append(exact,proxyEntry{ProxyInfo:ProxyInfo{ID:"env"},address:m.env})
		}
	}
	sort.SliceStable(exact,func(i,j int)bool{return exact[i].Priority<exact[j].Priority})
	// Round robin only within each equal-priority tier.
	for start:=0;start<len(exact);{
		end:=start+1
		for end<len(exact)&&exact[end].Priority==exact[start].Priority{end++}
		if end-start>1{
			n:=int((m.next.Add(1)-1)%uint64(end-start))
			group:=append([]proxyEntry(nil),exact[start:end]...)
			copy(exact[start:end],append(group[n:],group[:n]...))
		}
		start=end
	}
	var ready []proxyEntry
	for _,p:=range exact{
		if !time.Now().Before(m.cooldown[p.ID+":"+scope+":"+string(role)]){ready=append(ready,p)}
	}
	if len(ready)==0&&len(exact)>0{return nil,proxycore.ErrUnavailable}
	return ready,nil
}

func (m *ProxyManager) metric(p proxyEntry,d proxycore.Delta){
	if m==nil||p.ID==""||strings.HasPrefix(p.ID,"env")||m.app==nil||m.app.DB==nil{return}
	m.metrics.Add(p.ID,d)
}
func (m *ProxyManager) saveMetric(ctx context.Context,id string,d proxycore.Delta)error{
	_,err:=m.app.DB.Pool.Exec(ctx,`UPDATE proxies SET bytes_used=bytes_used+$2,requests_count=requests_count+$3,errors_count=errors_count+$4,
	status=CASE WHEN $5='' THEN status ELSE $5 END,last_error=CASE WHEN $5='' THEN last_error ELSE $6 END WHERE id=$1`,id,d.Bytes,d.Requests,d.Errors,d.Status,d.LastError)
	return err
}
func (m *ProxyManager) count(p proxyEntry)func(int64){
	return func(n int64){m.metric(p,proxycore.Delta{Bytes:n})}
}
func (m *ProxyManager) failure(ctx context.Context,p proxyEntry,scope,reason string,roles ...proxycore.Role) {
	if errors.Is(ctx.Err(),context.Canceled){return}
	role:=proxycore.Scraper;if len(roles)>0{role=roles[0]}
	m.mu.Lock();if m.cooldown==nil{m.cooldown=make(map[string]time.Time)};m.cooldown[p.ID+":"+scope+":"+string(role)]=time.Now().Add(30*time.Second);m.mu.Unlock()
	m.metric(p,proxycore.Delta{Errors:1,Status:"error",LastError:reason})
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

func (m *ProxyManager) recovered(ctx context.Context,p proxyEntry,scope string,roles ...proxycore.Role) {
	role:=proxycore.Scraper;if len(roles)>0{role=roles[0]}
	m.mu.Lock();delete(m.cooldown,p.ID+":"+scope+":"+string(role));m.mu.Unlock()
	m.metric(p,proxycore.Delta{Status:"ok"})
}

type scraperTrafficBudgetKey struct{}

type proxyRoundTripper struct{manager *ProxyManager;direct http.RoundTripper;addresses []string;role proxycore.Role;platform string;strict bool}
func (t proxyRoundTripper) CloseIdleConnections() {
	if c,ok:=t.direct.(interface{CloseIdleConnections()});ok{c.CloseIdleConnections()}
}
func (t proxyRoundTripper) RoundTrip(req *http.Request)(*http.Response,error){
	m:=t.manager
	delegated:=false
	defer func(){if !delegated&&req.Body!=nil{_ = req.Body.Close()}}()
	scope:=m.scope(req.URL)
	if t.platform!="" {
		if scope==""{return nil,errors.New("защищённый адрес не разрешён в этом контуре")}
		scope=t.platform
	}
	pool,err:=m.pool(req.Context(),scope,t.role)
	if err!=nil{return nil,err}
	if len(pool)>0&&t.role==proxycore.Scraper&&proxyMediaURL(req.URL){return nil,errors.New("медиа отклонено в контуре парсинга")}
	if len(pool)==0{if t.strict{return nil,proxycore.ErrUnavailable};delegated=true;return t.direct.RoundTrip(req)}
	addresses:=t.addresses
	if len(addresses)==0{
		_,addresses,err=publicResolveAddresses(req.URL.String(),lookupPublicHost)
		if err!=nil{return nil,err}
	}
	retry:=req.Method==http.MethodGet||req.Method==http.MethodHead
	if req.Body!=nil && req.Body!=http.NoBody{retry=false}
	limit:=1;if retry{limit=3}
	var budget *proxycore.ByteBudget
	limits := proxycore.ScraperResponseLimits(req.Context())
	if t.role == proxycore.Scraper {
		budget, _ = req.Context().Value(scraperTrafficBudgetKey{}).(*proxycore.ByteBudget)
		if budget == nil {
			budget = proxycore.NewByteBudget(limits.Tunnel)
		}
	}
	var quotaErr error
	blockedQuotas := make(map[string]bool)
	for i:=0;i<limit;i++{
		if budget != nil && budget.Remaining() == 0 {
			return nil, proxycore.ErrTrafficLimit
		}
		p:=pool[i%len(pool)]
		if p.QuotaKey != "" && blockedQuotas[p.QuotaKey] {
			continue
		}
		if i>0 {
			if _,leased:=req.Context().Value(autopilotLeaseContextKey{}).(*autopilotJob);leased {
				gate,ok:=req.Context().Value(autopilotNetworkGateKey{}).(func(context.Context)error)
				if !ok||gate==nil{return nil,errors.New("autopilot proxy retry budget unavailable")}
				if err:=gate(req.Context());err!=nil{return nil,err}
			}
		}
		if err:=req.Context().Err();err!=nil{return nil,err}
		m.metric(p,proxycore.Delta{Requests:1})
		if p.address==nil{m.failure(req.Context(),p,scope,"не удалось расшифровать адрес",t.role);continue}
		quotaMax := proxyQuotaMax(t.role)
		if budget != nil {
			quotaMax = min(quotaMax, budget.Remaining())
		}
		transport:=m.proxyTrafficTransport(p,addresses,t.role,budget,quotaMax)
		if !retry{transport.ResponseHeaderTimeout=0}
		delegated=true
		outgoing := req
		if t.role == proxycore.Scraper {
			outgoing = proxycore.ScraperRequest(req)
		}
		resp,e:=transport.RoundTrip(outgoing)
		if e!=nil{
			if errors.Is(e, errProxyQuotaExhausted) || errors.Is(e, errProxyQuotaUnavailable) {
				quotaErr = e
				blockedQuotas[p.QuotaKey] = true
				continue
			}
			if budget != nil && (errors.Is(e, proxycore.ErrTrafficLimit) || budget.Remaining() == 0) {
				return nil, proxycore.ErrTrafficLimit
			}
			m.failure(req.Context(),p,scope,"сетевая ошибка прокси",t.role)
			if i+1==limit{return nil,errors.New("нет связи через прокси")}
			continue
		}
		if resp.StatusCode==403 || resp.StatusCode==429 || resp.StatusCode==407 {
			m.failure(req.Context(),p,scope,fmt.Sprintf("HTTP %d",resp.StatusCode),t.role)
			if i+1<limit && !(resp.StatusCode==429 && resp.Header.Get("Retry-After")!="") {
				resp.Body.Close();continue
			}
		}else if resp.StatusCode>=200&&resp.StatusCode<400{m.recovered(req.Context(),p,scope,t.role)}
		if t.role==proxycore.Scraper && proxyMediaResponse(resp){resp.Body.Close();return nil,errors.New("медиа отклонено в контуре парсинга")}
		if t.strict&&(resp.StatusCode==403||resp.StatusCode==429||resp.StatusCode==407){resp.Body.Close();return nil,proxycore.ErrUnavailable}
		if t.role == proxycore.Scraper {
			if err := proxycore.BoundScraperResponse(resp, limits); err != nil {
				return nil, err
			}
		}
		return resp,nil
	}
	if quotaErr != nil {
		return nil, quotaErr
	}
	return nil,errors.New("нет доступного прокси")
}
func proxyPinnedTransport(p *url.URL,addresses []string,count ...func(int64))*http.Transport{
	return &http.Transport{
		DisableKeepAlives:true, DisableCompression:false, TLSHandshakeTimeout:6*time.Second, ResponseHeaderTimeout:8*time.Second,
		DialContext:func(ctx context.Context,_,_ string)(net.Conn,error){
			return dialPublicAddresses(ctx,addresses,func(c context.Context,_,addr string)(net.Conn,error){
				conn,err:=proxyConnect(c,p,addr);if err==nil&&len(count)>0{return proxycore.CountConn(conn,count[0]),nil};return conn,err
			})
		},
	}
}
func (m *ProxyManager) Wrap(direct http.RoundTripper, addresses []string) http.RoundTripper {
	if direct==nil{direct=http.DefaultTransport}
	if m==nil{return direct}
	return m.WrapRole(direct,addresses,proxycore.Scraper,"",false)
}

func (m *ProxyManager) WrapRole(direct http.RoundTripper,addresses []string,role proxycore.Role,platform string,strict bool)http.RoundTripper{
	if direct==nil{direct=http.DefaultTransport}
	if m==nil||role==proxycore.Direct{return direct}
	return proxyRoundTripper{manager:m,direct:direct,addresses:addresses,role:role,platform:platform,strict:strict}
}
func proxyMediaResponse(r *http.Response)bool{
	ct:=strings.ToLower(r.Header.Get("Content-Type"))
	return strings.HasPrefix(ct,"image/")||strings.HasPrefix(ct,"video/")||strings.HasPrefix(ct,"audio/")||
		strings.Contains(ct,"application/octet-stream")||strings.Contains(ct,"application/vnd.apple.mpegurl")||strings.Contains(ct,"application/dash+xml")||
		strings.Contains(strings.ToLower(r.Header.Get("Content-Disposition")),"attachment")
}
func (m *ProxyManager) roleClient(platform string,role proxycore.Role,strict bool)(*http.Client,error){
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
	if platform==""||!contains(proxyPlatforms,platform){return nil,Bad("Неизвестная площадка прокси.")}
	pool,err:=m.pool(ctx,platform,role);if err!=nil{return nil,err}
	if strict&&len(pool)==0{return nil,proxycore.ErrUnavailable}
	direct:=proxyPublicTransport()
	return &http.Client{Timeout:30*time.Second,Transport:m.WrapRole(direct,nil,role,platform,strict),CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}},nil
}

func proxyPublicTransport()*http.Transport{
	return &http.Transport{DisableKeepAlives:true,DisableCompression:false,TLSHandshakeTimeout:8*time.Second,DialContext:func(ctx context.Context,_,addr string)(net.Conn,error){
		host,port,err:=net.SplitHostPort(addr);if err!=nil{return nil,err}
		scheme:="https";if port=="80"{scheme="http"}
		_,addresses,err:=publicResolveAddresses(scheme+"://"+net.JoinHostPort(host,port),lookupPublicHost);if err!=nil{return nil,err}
		return dialPublicAddresses(ctx,addresses,(&net.Dialer{Timeout:8*time.Second}).DialContext)
	}}
}
func(m *ProxyManager) ScraperClient(platform string)(*http.Client,error){return m.roleClient(platform,proxycore.Scraper,true)}
func(m *ProxyManager) MediaClient(platform string)(*http.Client,error){return m.roleClient(platform,proxycore.Media,false)}
// Internal use only: callers must not log or return this value to the browser.
// yt-dlp uses the loopback relay instead so credentials stay out of argv.
func(m *ProxyManager) MediaProxyURL(platform string)string{
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
	pool,err:=m.pool(ctx,platform,proxycore.Media)
	if err==nil&&len(pool)>0&&pool[0].address!=nil{return pool[0].address.String()}
	return ""
}
var _ proxycore.Manager=(*ProxyManager)(nil)

func (m *ProxyManager) Check(ctx context.Context,id string) error {
	var enc string
	var entry proxyEntry
	entry.ID = id
	if err:=m.app.DB.Pool.QueryRow(ctx,"SELECT url_enc,role,COALESCE(quota_key,'') FROM proxies WHERE id=$1",id).Scan(&enc,&entry.Role,&entry.QuotaKey);err!=nil{return Bad("Прокси не найден.")}
	raw,ok:=m.app.Box.Decrypt(enc,"proxy:"+id)
	if !ok{return Bad("Не удалось расшифровать прокси.")}
	p,err:=parseProxyURL(raw);if err!=nil{return err}
	entry.address = p
	ctx,cancel:=context.WithTimeout(ctx,15*time.Second);defer cancel()
	start:=time.Now()
	status,reason,ip,country:="error","проверка прокси не удалась","",""
	const target="https://ipinfo.io/json"
	_,addresses,e:=publicResolveAddresses(target,lookupPublicHost)
	if e==nil{
		m.metric(proxyEntry{ProxyInfo:ProxyInfo{ID:id}},proxycore.Delta{Requests:1})
		client:=&http.Client{Transport:m.proxyTrafficTransport(entry,addresses,entry.Role,proxycore.NewByteBudget(256<<10),256<<10),CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
		req,_:=http.NewRequestWithContext(ctx,http.MethodGet,target,nil)
		if resp,e:=client.Do(req);e==nil{
			var result struct{IP string;CountryCode string `json:"country"`}
			if resp.StatusCode==200 && json.NewDecoder(io.LimitReader(resp.Body,65536)).Decode(&result)==nil && net.ParseIP(result.IP)!=nil && len(result.CountryCode)==2 {
				status,reason,ip,country="ok","",result.IP,result.CountryCode
			}
			resp.Body.Close()
		} else if errors.Is(e, errProxyQuotaExhausted) || errors.Is(e, errProxyQuotaUnavailable) {
			reason = "лимит трафика недоступен"
		}
	}
	// Persist even if the request's network timeout expired.
	saveCtx,done:=context.WithTimeout(context.WithoutCancel(ctx),3*time.Second);defer done()
	_,err=m.app.DB.Pool.Exec(saveCtx,`UPDATE proxies SET status=$2,last_error=$3,external_ip=$4,country=$5,last_checked_at=$6,latency_ms=$7 WHERE id=$1`,
		id,status,reason,ip,country,time.Now().Unix(),time.Since(start).Milliseconds())
	if status=="error"{m.metric(proxyEntry{ProxyInfo:ProxyInfo{ID:id}},proxycore.Delta{Errors:1})}
	if err==nil&&status=="ok"{
		m.mu.Lock();for key:=range m.cooldown{if strings.HasPrefix(key,id+":"){delete(m.cooldown,key)}};m.mu.Unlock()
	}
	return err
}
