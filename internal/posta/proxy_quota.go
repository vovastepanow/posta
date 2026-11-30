package posta

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	proxycore "posta/internal/proxy"

	"github.com/jackc/pgx/v5"
)

var (
	errProxyQuotaExhausted = errors.New("общий лимит прокси исчерпан")
	errProxyQuotaUnavailable = errors.New("не удалось зарезервировать трафик прокси")
	proxyQuotaKeyPattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")
)

const proxyQuotaMinimum = 64 << 10

// ConfigureQuota associates proxies with a cumulative shared budget, preserving
// all prior spending. A proxy cannot silently move to another budget group.
func (m *ProxyManager) ConfigureQuota(ctx context.Context, key string, limit int64, ids []string) error {
	return m.configureQuota(ctx, key, limit, ids, true)
}

// EnsureQuota is used during provisioning. It must not overwrite an owner's
// existing limit on a later restart.
func (m *ProxyManager) EnsureQuota(ctx context.Context, key string, limit int64, ids []string) error {
	return m.configureQuota(ctx, key, limit, ids, false)
}

func (m *ProxyManager) configureQuota(ctx context.Context, key string, limit int64, ids []string, updateLimit bool) error {
	if !proxyQuotaKeyPattern.MatchString(key) || limit < 0 || limit > 1<<50 || len(ids) == 0 || len(ids) > 200 {
		return Bad("Некорректная группа или лимит трафика.")
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	err := m.app.DB.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO proxy_traffic_quotas(quota_key,limit_bytes) VALUES($1,$2) ON CONFLICT DO NOTHING`, key, limit); err != nil {
			return err
		}
		var locked string
		if err := tx.QueryRow(ctx, `SELECT quota_key FROM proxy_traffic_quotas WHERE quota_key=$1 FOR UPDATE`, key).Scan(&locked); err != nil {
			return err
		}
		var initial int64
		for _, id := range ids {
			var current string
			var used int64
			if err := tx.QueryRow(ctx, `SELECT COALESCE(quota_key,''),bytes_used FROM proxies WHERE id=$1 FOR UPDATE`, id).Scan(&current, &used); err != nil {
				return err
			}
			if current != "" && current != key {
				return Bad("Прокси уже принадлежит другой группе трафика.")
			}
			if current == "" {
				initial += used
				if _, err := tx.Exec(ctx, `UPDATE proxies SET quota_key=$2 WHERE id=$1`, id, key); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `UPDATE proxy_traffic_quotas SET charged_bytes=charged_bytes+$2,
			limit_bytes=CASE WHEN $3 THEN $4 ELSE limit_bytes END WHERE quota_key=$1`, key, initial, updateLimit, limit)
		return err
	})
	if err == nil {
		m.invalidate()
	}
	return err
}

// reserveProxyQuota is an atomic PostgreSQL reservation. Concurrent processes
// and connections cannot collectively exceed the group's persisted limit.
func (m *ProxyManager) reserveProxyQuota(ctx context.Context, key string, maximum int64) (*proxycore.ByteBudget, error) {
	var amount int64
	err := m.app.DB.Pool.QueryRow(ctx, `WITH a AS (
		SELECT quota_key, LEAST($2::bigint,GREATEST(limit_bytes-charged_bytes,0)) AS bytes
		FROM proxy_traffic_quotas WHERE quota_key=$1 FOR UPDATE
	)
	UPDATE proxy_traffic_quotas q SET charged_bytes=q.charged_bytes+a.bytes
	FROM a WHERE q.quota_key=a.quota_key AND a.bytes >= $3 RETURNING a.bytes`, key, maximum, int64(proxyQuotaMinimum)).Scan(&amount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errProxyQuotaExhausted
	}
	if err != nil {
		return nil, errProxyQuotaUnavailable
	}
	return proxycore.NewByteBudget(amount), nil
}

func (m *ProxyManager) refundProxyQuota(key string, allowance *proxycore.ByteBudget) {
	if unused := allowance.Seal(); unused > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// If refund fails or the process crashes, retain the reservation. This
		// deliberately overcounts rather than granting unaccounted traffic.
		_, _ = m.app.DB.Pool.Exec(ctx, `UPDATE proxy_traffic_quotas SET charged_bytes=GREATEST(0,charged_bytes-$2) WHERE quota_key=$1`, key, unused)
	}
}

type proxyQuotaConn struct {
	net.Conn
	once sync.Once
	refund func()
}

func (c *proxyQuotaConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.refund)
	return err
}

func proxyQuotaMax(role proxycore.Role) int64 {
	if role == proxycore.Scraper {
		return proxycore.ScraperTunnelLimit
	}
	return 256 << 20
}

func (m *ProxyManager) dialManagedProxy(ctx context.Context, p proxyEntry, address string, maximum int64) (net.Conn, error) {
	var allowance *proxycore.ByteBudget
	if p.QuotaKey != "" {
		var err error
		allowance, err = m.reserveProxyQuota(ctx, p.QuotaKey, maximum)
		if err != nil {
			return nil, err
		}
	}
	conn, err := proxyConnect(ctx, p.address, address)
	if err != nil {
		if allowance != nil {
			m.refundProxyQuota(p.QuotaKey, allowance)
		}
		return nil, err
	}
	conn = proxycore.CountConn(conn, m.count(p))
	if allowance != nil {
		conn = &proxyQuotaConn{Conn: allowance.Wrap(conn), refund: func() { m.refundProxyQuota(p.QuotaKey, allowance) }}
	}
	return conn, nil
}

func (m *ProxyManager) proxyTrafficTransport(p proxyEntry, addresses []string, role proxycore.Role, budget *proxycore.ByteBudget, quotaMax int64) *http.Transport {
	transport := proxyPinnedTransport(p.address, addresses)
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := dialPublicAddresses(ctx, addresses, func(c context.Context, _, address string) (net.Conn, error) {
			return m.dialManagedProxy(c, p, address, quotaMax)
		})
		if err != nil {
			return nil, err
		}
		return budget.Wrap(conn), nil
	}
	if role == proxycore.Scraper || budget != nil {
		transport.MaxResponseHeaderBytes = 128 << 10
	}
	return transport
}
