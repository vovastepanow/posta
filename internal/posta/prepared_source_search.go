package posta

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/jx"
)

// A publisher collection searches publishers. A matching individual post or
// a citation does not establish what the rest of that publisher's feed is for.
func preparedPublisherBackendOrder(topic, query string, enabled []string, turn int64) []string {
	prepared := preparedTopicByTitle(topic)
	if prepared == nil {
		return nil
	}
	topic = prepared.Title
	preferred := []string{"YouTube", "Telegram", "ВКонтакте", "Rutube", "TikTok", "Одноклассники"}
	if topic == "Юмор и развлечения" || query == "обзор ресторана" {
		preferred = []string{"Telegram", "YouTube", "ВКонтакте", "Rutube", "TikTok", "Одноклассники"}
	}
	if query == "домашняя тренировка" {
		// The live directory's home-fitness category returned subscriptions,
		// testimonials and sports jokes. Seek authors of actual workout videos.
		preferred = []string{"YouTube", "Rutube", "ВКонтакте", "TikTok", "Одноклассники"}
	}
	if topic == "Образование и саморазвитие" || topic == "Еда и кулинария" {
		preferred = append(preferred, "Пикабу")
	}
	available := map[string]bool{}
	for _, name := range enabled {
		available[name] = true
	}
	var order []string
	for _, name := range preferred {
		if available[name] {
			order = append(order, name)
		}
	}
	if len(order) > 2 {
		// Keep the content-format route first; explore the other publisher
		// corpora instead of letting one directory supply every review slot.
		offset := int(max(int64(0), turn-1) % int64(len(order)-1))
		tail := append([]string(nil), order[1:]...)
		order = append(order[:1], append(tail[offset:], tail[:offset]...)...)
	}
	// Keep the directory available as a last resort when the video
	// publisher corpora are disabled or unavailable, not as the first choice.
	if query == "домашняя тренировка" && available["Telegram"] {
		order = append(order, "Telegram")
	}
	return order
}

func preparedPublisherQuery(topic, query, backend string) string {
	if !publisherPublicIntent(topic, query) && !IsPreparedTopic(topic) {
		return query
	}
	if query == "распаковка" {
		return "распаковка покупок"
	}
	if query == "мемы" && backend == "Telegram" {
		return "подборка мемов"
	}
	if backend == "YouTube" || backend == "Rutube" {
		switch query {
		case "домашняя тренировка":
			return "тренировка дома"
		case "личный влог":
			return "повседневный влог"
		case "практическая психология":
			return "психология разбор жизненных ситуаций"
		}
	}
	return query
}

const preparedPublisherSearchVersion = 2

// Rebuild the old *unconfirmed automatic* queue once for the publisher plan.
// This is not a negative content verdict. Explicit overrides, manual sources,
// confirmed publishers and prior rejections survive. A publisher found again
// by the new plan becomes reviewable normally. Old decisions remain auditable.
func (a *App) rebuildPreparedPublisherSearch(ctx context.Context, job *autopilotJob) error {
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope {
		return nil
	}
	checkpoint := jx.Unmarshal(job.Checkpoint)
	if jx.Int(checkpoint, "prepared_publisher_search_v") >= preparedPublisherSearchVersion {
		return nil
	}
	protected := []string{}
	for _, kind := range CatalogKinds {
		for _, entry := range *a.Catalog().List(kind.Kind) {
			if !jx.Bool(entry, "autopilot_managed") || jx.Bool(entry, "autopilot_manual") {
				protected = append(protected, SourceIDFor(kind.Platform, jx.Str(entry, "id")))
			}
		}
	}
	if checkpoint == nil {
		checkpoint = jx.M{}
	}
	checkpoint["prepared_publisher_search_v"] = preparedPublisherSearchVersion
	checkpoint["prepared_retrieval_v"], checkpoint["last_search_at"] = 0, 0
	for _, key := range []string{"search_backend_scores", "last_search_source_ids", "last_search_query", "last_search_outcome", "last_source_candidates", "last_direct_sources", "last_new_source_candidates", "last_known_source_candidates", "last_unique_source_candidates"} {
		delete(checkpoint, key)
	}
	next := jx.Marshal(checkpoint)
	err := withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT source_id FROM source_autopilot_sources WHERE scope=$1 AND topic_key=$2 AND state IN ('candidate','probation') ORDER BY source_id`, job.Scope, job.TopicKey)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err = lockAutopilotSource(ctx, tx, job.Scope, job.TopicKey, id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `WITH targets AS (
   SELECT s.source_id,s.state,s.evidence FROM source_autopilot_sources s
   WHERE s.scope=$1 AND s.topic_key=$2 AND s.state IN ('candidate','probation')
   AND s.evidence->>'discovery_origin' IN ('directory','post_nomination','verified_post','indexed_post','citation','post_search','post_corpus')
   AND NOT(s.source_id=ANY($3::text[]))
   AND NOT EXISTS(SELECT 1 FROM source_autopilot_overrides o WHERE o.scope=$1 AND o.topic_key=$2 AND o.source_id=s.source_id)
   AND NOT EXISTS(SELECT 1 FROM source_registry r WHERE r.source_id=s.source_id AND r.status IN ('owner_yes','owner_no'))
   AND NOT EXISTS(SELECT 1 FROM source_autopilot_decisions d WHERE d.scope=$1 AND d.topic_key=$2 AND d.source_id=s.source_id AND d.reason='legacy_pending_import')
   FOR UPDATE OF s
  ), reset AS (
   UPDATE source_autopilot_sources s SET state='candidate',resume_state='',reason='publisher_plan_rebuild',
    next_check_at=4102444800,evidence=jsonb_build_object('discovery_origin',t.evidence->'discovery_origin','publisher_search_v',$4::integer)
   FROM targets t WHERE s.scope=$1 AND s.topic_key=$2 AND s.source_id=t.source_id
   RETURNING s.source_id,t.state AS old_state,t.evidence AS previous_evidence
  ) INSERT INTO source_autopilot_decisions(scope,topic_key,source_id,old_state,new_state,reason,evidence,policy_version,at)
   SELECT $1,$2,source_id,old_state,'candidate','publisher_plan_rebuild',previous_evidence,$5,$6 FROM reset`, job.Scope, job.TopicKey, protected, preparedPublisherSearchVersion, TopicProfileVersion, time.Now().Unix())
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE source_autopilot_jobs SET checkpoint=$4 WHERE scope=$1 AND topic_key=$2 AND kind=$3`, job.Scope, job.TopicKey, job.Kind, next)
		return err
	})
	if err == nil {
		job.Checkpoint = next
	}
	return err
}
