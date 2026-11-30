package proxy

import (
	"bytes"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
)

func TestByteBudgetSharedAcrossConnections(t *testing.T) {
	budget := NewByteBudget(1024)
	var wg sync.WaitGroup
	totals := make(chan int, 8)
	for i := 0; i < cap(totals); i++ {
		a, b := net.Pipe()
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer a.Close()
			n, err := budget.Wrap(a).Write(bytes.Repeat([]byte{1}, 300))
			if err != nil && !errors.Is(err, ErrTrafficLimit) {
				t.Errorf("unexpected write error: %v", err)
			}
			totals <- n
		}()
		go func() {
			defer wg.Done()
			defer b.Close()
			_, _ = io.Copy(io.Discard, b)
		}()
	}
	wg.Wait()
	close(totals)
	total := 0
	for n := range totals {
		total += n
	}
	if total != 1024 || budget.Remaining() != 0 {
		t.Fatalf("total=%d remaining=%d", total, budget.Remaining())
	}
}

func TestByteBudgetReadAndWriteShareLimit(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	budget := NewByteBudget(10)
	c := budget.Wrap(a)
	go func() {
		_, _ = b.Write([]byte("abcd"))
		_, _ = io.Copy(io.Discard, b)
	}()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	n, err := c.Write([]byte("1234567"))
	if n != 6 || !errors.Is(err, ErrTrafficLimit) {
		t.Fatalf("wrote %d, err=%v", n, err)
	}
	if _, err := c.Read(buf); !errors.Is(err, ErrTrafficLimit) {
		t.Fatalf("read after exhaustion: %v", err)
	}
}
