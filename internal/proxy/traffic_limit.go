package proxy

import (
	"errors"
	"io"
	"net"
	"sync/atomic"
)

const (
	ScraperTunnelLimit = 5 << 20
	ScraperExternalLimit = 12 << 20
)

var ErrTrafficLimit = errors.New("scraper tunnel traffic limit reached")

// ByteBudget limits traffic across concurrent connections and both directions.
// Reservations are returned for unused bytes, so concurrent reads and writes
// cannot collectively exceed the allowance.
type ByteBudget struct {
	remaining atomic.Int64
}

func NewByteBudget(limit int64) *ByteBudget {
	b := &ByteBudget{}
	b.remaining.Store(max(0, limit))
	return b
}

func (b *ByteBudget) Remaining() int64 { return b.remaining.Load() }

func (b *ByteBudget) reserve(wanted int) int {
	for {
		left := b.remaining.Load()
		n := min(int64(wanted), left)
		if n <= 0 {
			return 0
		}
		if b.remaining.CompareAndSwap(left, left-n) {
			return int(n)
		}
	}
}

func (b *ByteBudget) refund(n int) {
	if n > 0 {
		b.remaining.Add(int64(n))
	}
}

type budgetConn struct {
	net.Conn
	budget *ByteBudget
}

func (c *budgetConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := c.budget.reserve(len(p))
	if n == 0 {
		return 0, ErrTrafficLimit
	}
	got, err := c.Conn.Read(p[:n])
	c.budget.refund(n - got)
	return got, err
}

func (c *budgetConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := c.budget.reserve(len(p))
	if n == 0 {
		return 0, ErrTrafficLimit
	}
	wrote, err := c.Conn.Write(p[:n])
	c.budget.refund(n - wrote)
	if err == nil && wrote != len(p) {
		if n < len(p) {
			err = ErrTrafficLimit
		} else {
			err = io.ErrShortWrite
		}
	}
	return wrote, err
}

func (b *ByteBudget) Wrap(c net.Conn) net.Conn {
	if b == nil {
		return c
	}
	return &budgetConn{Conn: c, budget: b}
}
