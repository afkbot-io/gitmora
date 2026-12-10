CREATE TABLE identity_login_emails (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    email text NOT NULL UNIQUE CHECK (octet_length(email) BETWEEN 3 AND 254)
);
