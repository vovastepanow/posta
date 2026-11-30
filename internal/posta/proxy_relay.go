package posta

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	proxycore "posta/internal/proxy"
)

// External downloaders get a disposable loopback HTTP proxy, never upstream
// credentials. Every CONNECT and every plain HTTP target is checked separately.
func (m *ProxyManager) ExternalProxy(parent context.Context, raw string, restrictScope bool, roles ...proxycore.Role) (string,func(),error) {
	role:=proxycore.Media;if len(roles)>0{role=roles[0]}
	noop:=func(){}
	if m==nil{return "",noop,nil}
	u,err:=url.Parse(raw)
	if err!=nil{return "",noop,errors.New("неверный адрес загрузки")}
	scope:=m.scope(u)
	pool,err:=m.pool(parent,scope,role)
	if err!=nil{return "",noop,err}
	if restrictScope {
		// Chromium fetches opaque subresources over HTTPS. Do not send them
		// through metered scraper proxies, or fall back to the server IP.
		if len(pool)>0{return "",noop,errors.New("браузерный сбор недоступен для scraper-прокси; используйте HTTP-парсер")}
		return "",noop,nil
	}
	// Keep the role and original platform across redirects/CDNs, even if the
	// initial destination has no proxy. Direct connections are still validated.
	listener,err:=net.Listen("tcp4","127.0.0.1:0")
	if err!=nil{return "",noop,errors.New("не удалось создать локальный шлюз прокси")}
	ctx,cancel:=context.WithCancel(parent)
	if role == proxycore.Scraper {
		ctx = context.WithValue(ctx, scraperTrafficBudgetKey{}, proxycore.NewByteBudget(proxycore.ScraperExternalLimit))
	}
	// Browser fallback previously restricted DNS to the platform and CDN.
	// Retain the same boundary when a proxy handles name resolution.
	allowed:=func(target *url.URL)bool{
		return !restrictScope || (scope!=""&&scope!="web"&&m.scope(target)==scope)
	}
	server:=&http.Server{
		ReadHeaderTimeout:5*time.Second,IdleTimeout:30*time.Second,MaxHeaderBytes:64<<10,
		BaseContext:func(net.Listener)context.Context{return ctx},
		Handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
			if ctx.Err()!=nil{http.Error(w,"gateway closed",http.StatusServiceUnavailable);return}
			if r.Method==http.MethodConnect{
				m.relayConnect(ctx,w,r,allowed,scope,role);return
			}
			if r.Method!=http.MethodGet&&r.Method!=http.MethodHead {
				http.Error(w,"method not allowed",http.StatusMethodNotAllowed);return
			}
			if !r.URL.IsAbs()||r.URL.Scheme!="http"||!allowed(r.URL){
				http.Error(w,"target not allowed",http.StatusForbidden);return
			}
			_,addresses,err:=publicResolveAddresses(r.URL.String(),lookupPublicHost)
			if err!=nil{http.Error(w,"target not allowed",http.StatusForbidden);return}
			dialer:=&net.Dialer{Timeout:8*time.Second}
			direct:=&http.Transport{DisableKeepAlives:true,ResponseHeaderTimeout:15*time.Second,
				DialContext:func(c context.Context,_,_ string)(net.Conn,error){return dialPublicAddresses(c,addresses,dialer.DialContext)}}
			req:=r.Clone(r.Context());req.RequestURI="";removeRelayHeaders(req.Header)
			resp,err:=m.WrapRole(direct,addresses,role,scope,false).RoundTrip(req)
			if err!=nil{http.Error(w,"upstream unavailable",http.StatusBadGateway);return}
			defer resp.Body.Close()
			removeRelayHeaders(resp.Header)
			for k,values:=range resp.Header{for _,v:=range values{w.Header().Add(k,v)}}
			w.WriteHeader(resp.StatusCode)
			_,_=io.Copy(w,resp.Body)
		}),
	}
	stop:=context.AfterFunc(ctx,func(){_ = server.Close()})
	cleanup:=func(){cancel();stop();_ = server.Close();_ = listener.Close()}
	go func(){_ = server.Serve(listener)}()
	return "http://"+listener.Addr().String(),cleanup,nil
}
func removeRelayHeaders(h http.Header){
	for _,v:=range h.Values("Connection"){
		for _,k:=range strings.Split(v,","){h.Del(strings.TrimSpace(k))}
	}
	for _,k:=range []string{"Connection","Proxy-Connection","Proxy-Authorization","Proxy-Authenticate","Keep-Alive","TE","Trailer","Transfer-Encoding","Upgrade"}{h.Del(k)}
}
func (m *ProxyManager) relayConnect(parent context.Context,w http.ResponseWriter,r *http.Request,allowed func(*url.URL)bool,scope string,role proxycore.Role){
	host,port,err:=net.SplitHostPort(r.Host)
	if err!=nil||port!="443"||host==""||strings.ContainsAny(host,"/@?#"){http.Error(w,"target not allowed",http.StatusForbidden);return}
	target:=&url.URL{Scheme:"https",Host:net.JoinHostPort(host,port)}
	if !allowed(target){http.Error(w,"target not allowed",http.StatusForbidden);return}
	_,addresses,err:=publicResolveAddresses(target.String(),lookupPublicHost)
	if err!=nil{http.Error(w,"target not allowed",http.StatusForbidden);return}
	if m.scope(target)==""{http.Error(w,"target not allowed",http.StatusForbidden);return}
	pool,err:=m.pool(r.Context(),scope,role)
	if err!=nil{http.Error(w,"proxy unavailable",http.StatusBadGateway);return}
	budget, _ := parent.Value(scraperTrafficBudgetKey{}).(*proxycore.ByteBudget)
	if role == proxycore.Scraper && budget != nil && budget.Remaining() == 0 && len(pool) > 0 {
		http.Error(w, "scraper traffic limit reached", http.StatusBadGateway)
		return
	}
	var upstream net.Conn
	if len(pool)==0 {
		upstream,err=dialPublicAddresses(r.Context(),addresses,(&net.Dialer{}).DialContext)
	}else{
		for i:=0;i<3;i++{
			p:=pool[i%len(pool)]
			m.metric(p,proxycore.Delta{Requests:1})
			if p.address==nil{m.failure(r.Context(),p,scope,"не удалось расшифровать адрес",role);continue}
			upstream,err=dialPublicAddresses(r.Context(),addresses,func(c context.Context,_,addr string)(net.Conn,error){return m.dialManagedProxy(c,p,addr,proxyQuotaMax(role))})
			if err==nil{
				if role == proxycore.Scraper && budget != nil {
					upstream = budget.Wrap(upstream)
				}
				m.recovered(r.Context(),p,scope,role)
				break
			}
			if errors.Is(err, errProxyQuotaExhausted) || errors.Is(err, errProxyQuotaUnavailable) {
				continue
			}
			m.failure(r.Context(),p,scope,"сетевая ошибка прокси",role)
		}
	}
	if upstream==nil||err!=nil{if upstream!=nil{upstream.Close()};http.Error(w,"upstream unavailable",http.StatusBadGateway);return}
	defer upstream.Close()
	h,ok:=w.(http.Hijacker)
	if !ok{http.Error(w,"tunnel unavailable",http.StatusBadGateway);return}
	client,buf,err:=h.Hijack()
	if err!=nil{return};defer client.Close()
	// Hijacked connections are not closed by http.Server.Close.
	stop:=context.AfterFunc(parent,func(){_ = client.Close();_ = upstream.Close()});defer stop()
	_,err=buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
	if err!=nil||buf.Flush()!=nil{return}
	done:=make(chan struct{},1)
	go func(){_,_=io.Copy(upstream,buf);_ = upstream.Close();done<-struct{}{}}()
	_,_=io.Copy(client,upstream)
	_ = client.Close();_ = upstream.Close()
	<-done
}
