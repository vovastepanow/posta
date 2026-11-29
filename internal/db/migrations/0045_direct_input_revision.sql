-- Store the original post revision separately from the verified display
-- snapshot. Albums can add nested local paths without changing their public
-- input. Existing text and singleton image proofs have identical revisions.
ALTER TABLE source_autopilot_direct_results ADD COLUMN input_revision text NOT NULL DEFAULT '';
UPDATE source_autopilot_direct_results
SET input_revision=posta_autopilot_input_revision(post)
WHERE input_revision='';
