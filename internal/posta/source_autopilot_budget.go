package posta

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/db"
	"posta/internal/llm"
)

var errAutopilotBudgetExhausted = errors.New("source autopilot budget exhausted")
var errAutopilotReservationExists = errors.New("source autopilot reservation already charged")

type autopilotNetworkGateKey struct{}
type autopilotBudgetTrackerKey struct{}
type autopilotBudgetTracker struct {
	mu  sync.Mutex
	err error
}

func autopilotBudgetTopicScope(job *autopilotJob) string {
	scope := job.Scope
	if scope == autopilotShadowScope {
		scope = autopilotAutoScope
	}
	return scope + ":" + job.TopicKey
}

func withAutopilotBudgetTracker(ctx context.Context) context.Context {
	return context.WithValue(ctx, autopilotBudgetTrackerKey{}, &autopilotBudgetTracker{})
}

func noteAutopilotBudgetError(ctx context.Context, err error) error {
	// A cancelled discovery subtask is not an exhausted cycle-wide quota.
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	if err != nil {
		if tracker, ok := ctx.Value(autopilotBudgetTrackerKey{}).(*autopilotBudgetTracker); ok {
			tracker.mu.Lock()
			if tracker.err == nil {
				tracker.err = err
			}
			tracker.mu.Unlock()
		}
	}
	return err
}

func autopilotBudgetError(ctx context.Context) error {
	if tracker, ok := ctx.Value(autopilotBudgetTrackerKey{}).(*autopilotBudgetTracker); ok {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		return tracker.err
	}
	return nil
}

// Warm-only reservations are a subset of the shared server/topic ledger.
// Use an additional scope, never replace the global limit with the smaller
// warm limit: otherwise ordinary users' calls consume all warm capacity.
type autopilotWarmBudgetKey struct{}
type autopilotWarmLimits struct {
	modelServer, modelTopic, fetchServer, fetchTopic int64
}

func withAutopilotWarmBudget(ctx context.Context, sm, tm, sf, tf int) context.Context {
	return context.WithValue(ctx, autopilotWarmBudgetKey{}, autopilotWarmLimits{int64(sm), int64(tm), int64(sf), int64(tf)})
}

func reserveAutopilotCycleBudgetTx(ctx context.Context, tx pgx.Tx, job *autopilotJob, id, resource string, at time.Time, serverLimit, topicLimit int64) error {
	if err := reserveAutopilotBudgetTx(ctx, tx, id+":server", "server", resource, at, 1, serverLimit); err != nil {
		return err
	}
	topicScope := autopilotBudgetTopicScope(job)
	if err := reserveAutopilotBudgetTx(ctx, tx, id+":topic", topicScope, resource, at, 1, topicLimit); err != nil {
		return err
	}
	if warm, ok := ctx.Value(autopilotWarmBudgetKey{}).(autopilotWarmLimits); ok {
		sm, tm := warm.fetchServer, warm.fetchTopic
		if resource == "llm_attempt" {
			sm, tm = warm.modelServer, warm.modelTopic
		}
		if err := reserveAutopilotBudgetTx(ctx, tx, id+":warm-server", "warm:server", resource, at, 1, sm); err != nil {
			return err
		}
		return reserveAutopilotBudgetTx(ctx, tx, id+":warm-topic", "warm:"+topicScope, resource, at, 1, tm)
	}
	return nil
}

// The gate is invoked before every fetch, including each redirect hop.
func autopilotNetworkBudget(ctx context.Context, database *db.DB, job *autopilotJob, serverLimit, topicLimit int64) context.Context {
	return context.WithValue(ctx, autopilotNetworkGateKey{}, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return noteAutopilotBudgetError(ctx, err)
		}
		id := hex.EncodeToString(nonce[:])
		err := withAutopilotLease(ctx, database, job, func(tx pgx.Tx) error {
			if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
				return err
			}
			var at time.Time
			if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
				return err
			}
			return reserveAutopilotCycleBudgetTx(ctx, tx, job, id, "public_fetch", at, serverLimit, topicLimit)
		})
		return noteAutopilotBudgetError(ctx, err)
	})
}

// withAutopilotSearchFetchCap limits discovery requests within one cycle, leaving
// the remaining daily fetch budget for candidate verification and collection.
// Exhausting this local cap is a normal search boundary, not a job failure.
type autopilotSearchFetchCap struct {
	mu sync.Mutex
	used int
	max int
	reached bool
}

var errAutopilotSearchFetchCap = errors.New("autopilot search fetch cap reached")

func withAutopilotSearchFetchCap(ctx context.Context, maxFetches int) context.Context {
	parentGate, ok := ctx.Value(autopilotNetworkGateKey{}).(func(context.Context) error)
	if !ok || parentGate == nil || maxFetches <= 0 {
		return ctx
	}
	cap := &autopilotSearchFetchCap{max: maxFetches}
	capped := context.WithValue(ctx, autopilotSearchFetchCapKey{}, cap)
	return context.WithValue(capped, autopilotNetworkGateKey{}, func(callCtx context.Context) error {
		cap.mu.Lock()
		defer cap.mu.Unlock()
		if err := callCtx.Err(); err != nil {
			return err
		}
		if cap.used >= cap.max {
			cap.reached = true
			return errAutopilotSearchFetchCap
		}
		if err := parentGate(callCtx); err != nil {
			return err
		}
		cap.used++
		return nil
	})
}

type autopilotSearchFetchCapKey struct{}

func autopilotSearchFetchCapReached(ctx context.Context) bool {
	cap, ok := ctx.Value(autopilotSearchFetchCapKey{}).(*autopilotSearchFetchCap)
	if !ok {
		return false
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	return cap.reached
}

// Paid OpenRouter calls use a separate server-wide autopilot spend counter.
// Provider prices are reported only after a call, so this is a circuit
// breaker at the observed daily cost, not a guaranteed prepaid dollar cap.
// In-flight calls can overshoot, and provider errors may have unknown cost.
type autopilotPaidLimitKey struct{}

func withAutopilotPaidLimit(ctx context.Context, usd float64) context.Context {
	return context.WithValue(ctx, autopilotPaidLimitKey{}, usd)
}

func autopilotPaidLimitMicro(ctx context.Context) int64 {
	usd, ok := ctx.Value(autopilotPaidLimitKey{}).(float64)
	if !ok || usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return -1 // legacy callers without a configured paid limit
	}
	return int64(math.Round(usd * 1e6))
}

func autopilotPaidUsageTx(ctx context.Context, tx pgx.Tx, at time.Time) (int64, error) {
	var spent int64
	err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT used FROM source_autopilot_budget
		WHERE scope='autopilot_paid' AND resource='usd_micro' AND day=$1),0)`,
		at.UTC().Format("2006-01-02")).Scan(&spent)
	return spent, err
}

func autopilotReportModelCost(ctx context.Context, database *db.DB, job *autopilotJob, target llm.Target, resp *llm.Response, _ error) error {
	if target.Free() || resp == nil || resp.CostUSD <= 0 {
		return nil
	}
	if math.IsNaN(resp.CostUSD) || math.IsInf(resp.CostUSD, 0) {
		return errors.New("invalid model cost")
	}
	amount := int64(math.Ceil(resp.CostUSD * 1e6))
	if amount < 1 {
		amount = 1
	}
	return withAutopilotLease(ctx, database, job, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO source_autopilot_budget(scope,resource,day,used)
			VALUES('autopilot_paid','usd_micro',(clock_timestamp() AT TIME ZONE 'UTC')::date,$1)
			ON CONFLICT(scope,resource,day) DO UPDATE SET used=source_autopilot_budget.used+EXCLUDED.used`, amount)
		return err
	})
}

// autopilotModelBudget gates every actual router attempt, including fallback.
// Server and topic limits are reserved atomically under the same lease.
func autopilotModelBudget(ctx context.Context, database *db.DB, job *autopilotJob, serverLimit, topicLimit int64) context.Context {
	ctx = llm.WithCallReport(ctx, func(ctx context.Context, target llm.Target, response *llm.Response, err error) error {
		return noteAutopilotBudgetError(ctx, autopilotReportModelCost(ctx, database, job, target, response, err))
	})
	return llm.WithCallGate(ctx, func(ctx context.Context, target llm.Target) error {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return noteAutopilotBudgetError(ctx, err)
		}
		id := hex.EncodeToString(nonce[:])
		err := withAutopilotLease(ctx, database, job, func(tx pgx.Tx) error {
			if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
				return err
			}
			var at time.Time
			if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
				return err
			}
			if !target.Free() {
				limitMicro := autopilotPaidLimitMicro(ctx)
				if limitMicro >= 0 {
					spent, spentErr := autopilotPaidUsageTx(ctx, tx, at)
					if spentErr != nil {
						return spentErr
					}
					if spent >= limitMicro {
						return errAutopilotBudgetExhausted
					}
				}
			}
			return reserveAutopilotCycleBudgetTx(ctx, tx, job, id, "llm_attempt", at, serverLimit, topicLimit)
		})
		return noteAutopilotBudgetError(ctx, err)
	})
}

// reserveAutopilotBudget charges a UTC calendar day before the external call.
// IDs must identify a single logical call and are never reused for retries.
func reserveAutopilotBudget(ctx context.Context, database *db.DB, id, scope, resource string, at time.Time, amount, limit int64) error {
	return database.Tx(ctx, func(tx pgx.Tx) error {
		return reserveAutopilotBudgetTx(ctx, tx, id, scope, resource, at, amount, limit)
	})
}

// A worker must reserve using the same fenced transaction that verifies its
// lease, otherwise a stale worker could consume budget after ownership changed.
func reserveAutopilotJobBudget(ctx context.Context, database *db.DB, job *autopilotJob, id, scope, resource string, at time.Time, amount, limit int64) error {
	return withAutopilotLease(ctx, database, job, func(tx pgx.Tx) error {
		return reserveAutopilotBudgetTx(ctx, tx, id, scope, resource, at, amount, limit)
	})
}

func reserveAutopilotBudgetTx(ctx context.Context, tx pgx.Tx, id, scope, resource string, at time.Time, amount, limit int64) error {
	if id == "" || scope == "" || resource == "" || amount <= 0 || limit < amount {
		return errAutopilotBudgetExhausted
	}
	day := at.UTC().Format("2006-01-02")
	tag, err := tx.Exec(ctx, `INSERT INTO source_autopilot_reservations(reservation_id,scope,resource,day,amount)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, id, scope, resource, day, amount)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var same bool
		err = tx.QueryRow(ctx, `SELECT scope=$2 AND resource=$3 AND day=$4::date AND amount=$5
				FROM source_autopilot_reservations WHERE reservation_id=$1`, id, scope, resource, day, amount).Scan(&same)
		if err != nil {
			return err
		}
		if !same {
			return errors.New("reservation ID reused for a different call")
		}
		// The prior process may have made the external call before crashing.
		// Success here would authorize an uncharged second call.
		return errAutopilotReservationExists
	}
	tag, err = tx.Exec(ctx, `INSERT INTO source_autopilot_budget(scope,resource,day,used) VALUES($1,$2,$3,$4)
			ON CONFLICT(scope,resource,day) DO UPDATE SET used=source_autopilot_budget.used+EXCLUDED.used
			WHERE source_autopilot_budget.used <= $5-EXCLUDED.used`, scope, resource, day, amount, limit)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errAutopilotBudgetExhausted
	}
	return nil
}
