ALTER TABLE identity_runtime ADD COLUMN password_configuration text NOT NULL DEFAULT ''
 CHECK(password_configuration = '' OR password_configuration ~ '^[0-9a-f]{64}$');

CREATE TABLE identity_passwords(
 user_id uuid PRIMARY KEY REFERENCES users(id),
 username text NOT NULL UNIQUE CHECK(username ~ '^[a-z0-9][a-z0-9._-]{0,79}$'),
 digest bytea NOT NULL CHECK(octet_length(digest)=49),
 version bigint NOT NULL DEFAULT nextval('directory_revision')
);

ALTER TABLE identity_sessions ALTER COLUMN binding_id DROP NOT NULL,
 ALTER COLUMN binding_version DROP NOT NULL,
 ADD COLUMN password_version bigint,
 ADD CONSTRAINT identity_session_method CHECK(
  (binding_id IS NOT NULL AND binding_version IS NOT NULL AND password_version IS NULL)
  OR (binding_id IS NULL AND binding_version IS NULL AND password_version IS NOT NULL)
 );
ALTER TABLE directory_events DROP CONSTRAINT directory_events_origin_check;
ALTER TABLE directory_events ADD CONSTRAINT directory_events_origin_check CHECK(origin IN('api','offline','oidc','password'));

CREATE TABLE identity_password_attempts(
 bucket text PRIMARY KEY,
 attempts integer NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX identity_password_attempts_expiry ON identity_password_attempts(expires_at);
