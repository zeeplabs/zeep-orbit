---
title: Creating Apps
---

# Creating Apps

The dashboard allows you to create and manage apps without writing YAML.

## Creating an App

1. Click **Novo App**
2. Enter the app name (lowercase, letters, numbers, underscores)
3. Configure **Login Providers** — toggle email/password and/or Google OAuth
4. Add **Tables** — define columns with names and types
5. Click **Create**

The app is provisioned instantly: schema created in PostgreSQL, tables created, REST API available.

## Google sign-in: allowed redirect URLs

`GET /{app}/auth/google/login?redirect=<url>` sends the user's JWT and refresh token to `<url>` (as `#token=...&refresh_token=...`, read it as query parameters) after they sign in. Orbit only does this for URLs listed in **Login → Google → Allowed redirect URLs**. Any other value is refused with `400 redirect URL not allowed`, before the user is sent to Google. An empty list refuses every `redirect`. Without `redirect`, the callback returns `token` and `refresh_token` as JSON. Renew with `POST /{app}/auth/refresh`.

The check runs again on the callback, so removing an entry also stops logins already in progress (with several replicas, once each has reloaded the app config, within a few seconds).

One URL per line. Rules:

- `https` for any host. `http` only for `127.0.0.1`, `[::1]` and `localhost`.
- Hosts must be ASCII: write internationalized domains in punycode (`xn--...`). IP addresses must be canonical: `127.0.0.1` (not `127.1`, `0x7f.1` or `2130706433`) and `[::1]`.
- Scheme, host, port and path must match exactly. A query string in the `redirect` is allowed and kept; fragments are refused.
- Two wildcards only:
  - `*` as the port, on `127.0.0.1`, `[::1]` or `localhost` (desktop apps that listen on a random port, RFC 8252).
  - `*` as the whole last path segment: matches exactly one segment of letters, digits, `-` and `_` (up to 128).
- At most 20 entries.

Examples:

```
https://app.example.com/auth/done
http://localhost:5173
http://127.0.0.1:*/cb/*
```

The last one accepts `http://127.0.0.1:53127/cb/Zx9_aB-3`, but not `http://localhost:53127/cb/x` (different host) or `http://127.0.0.1:53127/cb/` (empty segment).

## Editing an App

- Click the app card (or press Enter on its name) to open the app details
- Modify tables and columns
- Changes are applied idempotently
- The **API** tab has an **Open API documentation** button, the same documentation as the **API docs** button on the card

## Deleting an App

- Hover the app card and click the trash icon
- Confirm deletion
- Note: this only removes the app record from `zeep_system`, not the PostgreSQL schema
