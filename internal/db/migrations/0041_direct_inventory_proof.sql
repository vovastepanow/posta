-- Look up a recent direct proof for one exact public post, independent of the query that discovered it.
CREATE INDEX IF NOT EXISTS source_autopilot_direct_inventory_proof_idx
ON source_autopilot_direct_results (scope,source_id,post_hash,policy_version,assessed_at DESC);
