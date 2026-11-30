// Package proxy holds transport-independent routing policy and buffered metrics.
package proxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

type Role string
const (
	Scraper Role = "scraper"
	Media Role = "media"
	Both Role = "both"
	Direct Role = "direct"
)
func ValidRole(r Role) bool { return r==Scraper || r==Media || r==Both }
func Matches(configured,requested Role) bool {
	return configured==requested || configured==Both
}

// Manager is the public client contract; the application supplies storage,
// destination validation and its existing request-budget enforcement.
type Manager interface {
	ScraperClient(platform string) (*http.Client,error)
	MediaClient(platform string) (*http.Client,error)
	MediaProxyURL(platform string) string
}
var ErrUnavailable=errors.New("назначенный пул прокси недоступен")

type Delta struct {
	Bytes int64
	Requests int64
	Errors int64
	Status string
	LastError string
}
type Metrics struct {
	mu sync.Mutex
	pending map[string]Delta
}
func (m *Metrics) Add(id string,d Delta){
	m.mu.Lock();defer m.mu.Unlock()
	if m.pending==nil{m.pending=make(map[string]Delta)}
	v:=m.pending[id]
	v.Bytes+=d.Bytes;v.Requests+=d.Requests;v.Errors+=d.Errors
	if d.Status!=""{v.Status=d.Status;v.LastError=d.LastError}
	m.pending[id]=v
}
func(m *Metrics) Drain() map[string]Delta{
	m.mu.Lock();defer m.mu.Unlock()
	old:=m.pending;m.pending=nil;return old
}
// Flush restores unsuccessful batches for a later attempt. One worker owns
// flushing; network goroutines only update in-memory counters.
func(m *Metrics) Flush(ctx context.Context,save func(context.Context,string,Delta)error){
	for id,d:=range m.Drain(){
		if err:=save(ctx,id,d);err!=nil{
			m.mu.Lock()
			if m.pending==nil{m.pending=make(map[string]Delta)}
			v:=m.pending[id];v.Bytes+=d.Bytes;v.Requests+=d.Requests;v.Errors+=d.Errors
			if v.Status==""{v.Status=d.Status;v.LastError=d.LastError}
			m.pending[id]=v;m.mu.Unlock()
		}
	}
}
func(m *Metrics) Run(ctx context.Context,save func(context.Context,string,Delta)error){
	t:=time.NewTicker(5*time.Second);defer t.Stop()
	for{select{
	case <-ctx.Done():return
	case <-t.C:
		c,cancel:=context.WithTimeout(ctx,4*time.Second);m.Flush(c,save);cancel()
	}}
}
// Count at the tunnel, below decompression. Measures transferred bytes in
// both directions (including destination TLS records), not decoded body size.
type countedConn struct{net.Conn; add func(int64)}
func(c *countedConn)Read(p []byte)(int,error){n,e:=c.Conn.Read(p);if n>0{c.add(int64(n))};return n,e}
func(c *countedConn)Write(p []byte)(int,error){n,e:=c.Conn.Write(p);if n>0{c.add(int64(n))};return n,e}
func CountConn(c net.Conn,add func(int64)) net.Conn{return &countedConn{c,add}}
