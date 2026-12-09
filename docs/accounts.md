# Gitmora accounts

Gitmora uses one local account and its existing project roles for both browser sign-in methods. With a public origin configured, the login page shows the Gitmora username and password form. A configured OIDC provider adds **Sign in with Keycloak**.

## Set or reset a Gitmora password

First create the user through installation administration or use the ID of an existing account. For an account already linked to Keycloak, use the same Gitmora user ID. In a terminal with the application database-owner configuration, run:

```sh
gitmorad users set-password --user-id <gitmora-user-uuid> --username engineer
```

On Docker, run `/gitmorad users set-password ...` using `docker compose exec api` from the selected installation with its usual Compose arguments. Keep interactive TTY input enabled. The command prompts twice without echo and accepts passphrases of 15 characters or longer, up to 1024 UTF-8 bytes. Running the command again sets a new password and revokes that account's previous password sessions and their delegated keys. Gitmora stores salted Argon2id hashes. Keycloak holds its own passwords, so set a separate Gitmora password for existing Keycloak users.

Set `WORKGRAPH_PASSWORD_LOGIN_ENABLED=false` for installations that use Keycloak exclusively. To offer only the Gitmora form, configure `WORKGRAPH_PUBLIC_URL` and omit the API's OIDC settings and leave `WORKGRAPH_REGISTRATION_ENABLED=false`. Project memberships and operator grants are managed in Gitmora for both login methods.

## Keycloak registration policy

New installations default to closed registration. When the operator enables it, “Создать аккаунт” appears on the public page and creates an ordinary account. The user can then create a project or join an existing one.

Set `WORKGRAPH_REGISTRATION_ENABLED=false` in the private application `runtime.env` to close registration. The default is `false`; only literal `true` opens it. Invalid values stop startup. Restart the selected API so it applies the policy, then apply the same value to the hosted provider:

```sh
WORKGRAPH_REGISTRATION_ENABLED=false gitmorad identity-server configure --directory /srv/gitmora/identity
```

`identity-server up` applies an explicitly supplied env policy after an active provider starts. With the variable unset, a normal restart preserves the provider's durable policy rather than silently closing signup. Keep the API and provider values consistent. With signup closed, `/v1/auth/register` denies requests, stale API instances cannot provision accounts against the durable disabled policy, and the provider rejects previously opened registration forms after its policy is applied. Existing login/browser/CLI authority is preserved; authentication stays mandatory.

Changing the provider issuer/client/session security policy remains a separate operation that deliberately revokes incompatible grants. Disabling registration is not such an operation.

## Create a user on a selected Docker installation

Run the host operator binary with a terminal; the private provider directory belongs to the operator, and is never mounted into the application API:

```sh
gitmorad users create \
  --directory /srv/gitmora/identity \
  --installation /srv/gitmora/state \
  --username engineer \
  --name 'Имя Фамилия'
```

The command prompts twice without echo. Passwords must contain at least twelve characters and are never passed in argv/env or printed. The host contacts only its selected provider's loopback administrative gateway; binding runs through the selected existing API container using its normal database secret. The command works with public registration disabled.

For a development deployment with a directly reachable database, omit `--installation` and configure `WORKGRAPH_DATABASE_URL` or `WORKGRAPH_DATABASE_URL_FILE`. Do not print or paste that secret into chat.

Keycloak assigns the actual subject. A confirmed provider creation followed by failed local storage reports the subject and can be resumed with the same command plus `--subject <provider UUID>`. Recovery verifies the exact enabled subject and username; it never changes an existing password. An uncertain provider creation must be inspected before retrying; existing usernames are not silently taken over.

The database-owner `users bind-subject` subcommand is the internal Docker/recovery boundary and accepts only the API's exact configured issuer. It is not a public API. Disabling an account or binding remains an application operator action and does not resurrect through registration.

The provider may request completion of its contact profile on first login. Email/name claims are display/profile data and never bind an existing Gitmora account or grant project authority. Browser login uses PKCE/nonce, one-use proof and protected cookies; CLI credentials remain in the OS secret store.
