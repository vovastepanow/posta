-- Public account numbers are stable, short references, not credentials.
-- Preserve the existing primary key, sessions, foreign keys and media paths.
ALTER TABLE users ADD COLUMN account_number bigint GENERATED ALWAYS AS IDENTITY;
ALTER TABLE users ADD CONSTRAINT users_account_number_unique UNIQUE (account_number);
