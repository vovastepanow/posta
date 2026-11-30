package web

import (
	"context"
	"sync"
	"time"
)

var diagnosticSearchMu sync.Mutex

func init() {
	get("admin_diagnostics", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil {
			return nil, err
		}
		report := c.A.DiagnosticSnapshot(c.R.Context())
		report["server_revision"] = runningBuildRevision()
		return report, nil
	})
	post("admin_search_diagnostics", func(c *Ctx) (any, error) {
		if err := ownerOnly(c); err != nil {
			return nil, err
		}
		if !c.A.Proxies.DirectMode() {
			return nil, fail(403, "Живой поиск диагностики доступен только в локальном режиме.")
		}
		if !diagnosticSearchMu.TryLock() {
			return nil, fail(409, "Проверка уже выполняется.")
		}
		defer diagnosticSearchMu.Unlock()
		ctx, cancel := context.WithTimeout(c.R.Context(), 80*time.Second)
		defer cancel()
		report := c.A.RunPublicSearchDiagnostic(ctx, c.Str("query"))
		report["server_revision"] = runningBuildRevision()
		return report, nil
	})
}
