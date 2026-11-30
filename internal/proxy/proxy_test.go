package proxy
import (
	"context"
	"errors"
	"testing"
)
func TestRoleMatches(t *testing.T){
	if Matches(Scraper,Media)||Matches(Media,Scraper)||!Matches(Both,Scraper)||!Matches(Both,Media){t.Fatal("roles crossed")}
}
func TestMetricsRetainFailedBatch(t *testing.T){
	var m Metrics
	m.Add("a",Delta{Bytes:10,Requests:1})
	m.Add("a",Delta{Bytes:5,Errors:1,Status:"error",LastError:"failed"})
	m.Flush(context.Background(),func(context.Context,string,Delta)error{return errors.New("db down")})
	m.Add("a",Delta{Bytes:7,Status:"ok"})
	m.Flush(context.Background(),func(_ context.Context,id string,d Delta)error{
		if id!="a"||d.Bytes!=22||d.Requests!=1||d.Errors!=1||d.Status!="ok"||d.LastError!=""{t.Fatalf("invalid delta %+v",d)}
		return nil
	})
	if len(m.Drain())!=0{t.Fatal("metrics not drained")}
}
