CREATE TABLE identity_local_passwords (
 user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 password_hash text NOT NULL CHECK(octet_length(password_hash) = 60)
);
CREATE TABLE identity_local_attempts (
 key text PRIMARY KEY,
 window_at timestamptz NOT NULL,
 attempts integer NOT NULL
);
CREATE INDEX identity_local_attempts_window ON identity_local_attempts(window_at);
