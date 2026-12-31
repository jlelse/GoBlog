# Configuration

GoBlog is configured via a single YAML file (default: `./config/config.yml`).

## Minimal Configuration

```yaml
server:
  publicAddress: http://localhost:8080
```

That's it. GoBlog uses sensible defaults for everything else.

## Configuration Reference

For every available option with detailed explanations, see [`example-config.yml`](/example-config.yml) in the repository.

**Key configuration sections:**

| Section | Description |
|---------|-------------|
| `server` | HTTP server, HTTPS, domains, logging, Tor |
| `database` | SQLite file path, dump, debug |
| `cache` | Enable/disable HTTP response caching and set its TTL (enabled by default, 6-hour TTL) |
| `user` | Credentials, profile, 2FA, app passwords, identity |
| `oidc` | OpenID Connect (e.g. Pocket ID) login |
| `blogs` | Multiple blog configuration |
| `hooks` | Shell commands on events |
| `plugins` | Runtime plugin system (iXGo) |
| `micropub` | Micropub parameters and media storage |
| `activityPub` | ActivityPub/Fediverse settings |
| `webmention` | Webmention settings |
| `notifications` | Ntfy, Telegram, Matrix, and additional Shoutrrr service URLs (`urls`) |
| `privateMode` | Restrict public access |
| `socialImages` | Generated palette-PNG Open Graph / Twitter social images |
| `indexNow` | Search engine notifications |
| `tts` | Text-to-speech settings |
| `pathRedirects` | Regex-based redirects |
| `mapTiles` | Map tile source, attribution, zoom limits, and optional OpenFreeMap vector maps |
| `robotstxt` | Block specific bots |
| `pprof` | Developer profiling |
| `debug` | Verbose logging |

## YAML vs UI Settings

Some settings are configured via YAML, others via the Settings UI (`/settings`):

**YAML only** (requires restart to change):
- Server settings (port, HTTPS, domains)
- Database settings
- Cache settings
- Hooks
- Plugin configuration
- ActivityPub and ATProto configuration
- Notification channels
- Media storage (BunnyCDN, FTP)
- Image optimization (imgproxy)
- Social image generation and colors
- Map tiles
- Path redirects
- Tor, IndexNow, private mode
- OIDC login configuration (issuer, client ID/secret)

**Settings UI** (no restart needed):
- Blog title and description
- Sections (create, edit, delete, path templates)
- User profile (name, username, profile image)
- Password, TOTP, passkeys, app passwords, OIDC account linking
- Reactions (enable/disable, configure emojis)
- Webmention settings (sending, receiving, block list)
- UI toggles (hide buttons, auto-fetch reply context)

## User Configuration

The `user` section in YAML configures identity and authentication:

```yaml
user:
  nick: admin                # Initial login username (editable via Settings UI after first run)
  name: Your Name            # Initial display name (editable via Settings UI after first run)
  email: contact@example.com # Used in feeds (RSS/Atom/JSON) (editable via Settings UI after first run)
  link: https://example.net  # Optional homepage link (defaults to blog root)
  identities:                # rel=me links for identity verification
    - https://micro.blog/yourusername
    - https://github.com/yourusername
```

- **`nick`** and **`name`**: Seed the database on first run. After that, editable via Settings UI (`/settings`). YAML values are ignored once the database has values.
- **`email`**: Only used in feed author fields. YAML-only, no Settings UI.
- **`link`**: Optional URL for the author's h-card link (falls back to `/` if empty). YAML-only, no Settings UI.
- **`identities`**: Rendered as `<link rel="me" href="...">` tags in HTML headers for IndieWeb identity verification. YAML-only, no Settings UI.

**Authentication** (password, TOTP, app passwords, passkeys) is configured via the Settings UI or CLI setup command. Do not set these in YAML.

## Alternative Addresses

For domain migration or multiple domains:

```yaml
server:
  altAddresses:
    - https://old.example.com
  indieAuthAddress: https://old.example.com  # Must be one of altAddresses
```

- **`altAddresses`**: Old domains during migration. ActivityPub gets `alsoKnownAs`/`movedTo` entries. WebFinger and WebAuthn work on alt addresses. All non-ActivityPub/OAuth requests redirect to the main domain.
- **`indieAuthAddress`**: Override which domain the OAuth endpoints (IndieAuth and Fediverse/Mastodon-compatible) are advertised on. Must be one of `altAddresses`. Falls back to `publicAddress` if unset.

## HTTPS and ACME Certificates

When `publicHttps` is enabled, GoBlog automatically:
- Obtains and renews TLS certificates via ACME TLS-ALPN-01 challenges (no port 80 required)
- Optionally starts an HTTP server (configurable via `httpsRedirectPort`, default port 80) to redirect HTTP to HTTPS

You can configure any ACME-compatible CA:

```yaml
server:
  publicAddress: https://yourdomain.com
  publicHttps: true
  acmeDir: https://acme.zerossl.com/v2/DV90  # Use ZeroSSL instead of Let's Encrypt
  acmeEabKid: "your-key-id"                  # External Account Binding key ID
  acmeEabKey: "your-key"                     # External Account Binding key (base64url)
```

For manual TLS (with your own certificate files), use `httpsCert` and `httpsKey` instead of `publicHttps`.

## Security Headers

When `securityHeaders: true` (auto-enabled when GoBlog handles HTTPS itself, but not with a [reverse proxy](#reverse-proxy-setup)), GoBlog sets these HTTP headers:

| Header | Value |
|--------|-------|
| `Strict-Transport-Security` | `max-age=31536000;` (1 year) |
| `Referrer-Policy` | `no-referrer` |
| `X-Content-Type-Options` | `nosniff` |
| `Content-Security-Policy` | Dynamic CSP policy |

### Content Security Policy (CSP)

The CSP allows:
- **`default-src`**: `'self'`, `blob:`, plus configured domains
- **`base-uri`**: `'none'` (prevents a `<base>` element from changing how relative URLs resolve)
- **`form-action`**: `'self'` by default. Forms that redirect to an OIDC provider or validated OAuth client also allow the destination origin. OAuth supports `urn:` for out-of-band clients and reverse-domain schemes for native apps. The remote follow form allows HTTPS destinations chosen by the visitor.
- **`img-src`**: `'self'`, `data:`, plus configured domains
- **`style-src`**: SHA-256 hashes for CSS files, plus `cspDomains`
- **`script-src`**: SHA-256 hashes for JS files, plus `cspDomains`
- **`frame-ancestors`**: `'none'` (blocks all framing)

Domains are automatically included from: `publicAddress`, `shortPublicAddress`, `mediaAddress`, `altAddresses`, and media storage URL. Add additional domains via `cspDomains`:

```yaml
server:
  securityHeaders: true
  cspDomains:
    - media.example.com
    - cdn.example.com
```

### Browser forms and public feeds

GoBlog rejects cross-origin browser submissions to login, OAuth authorization,
admin, comment, contact and reaction forms. It checks `Sec-Fetch-Site` or
compares `Origin` with `Host`. Requests without either header are allowed.
Reverse proxies should preserve the original `Host`. The public Webmention
endpoint accepts cross-site submissions.

Anonymous public feeds send `Access-Control-Allow-Origin: *` so web-based
feed readers can fetch them without credentials. GoBlog omits this header
for logged-in requests and private blogs.

## Reverse Proxy Setup

If you prefer a reverse proxy (nginx, Caddy, Traefik), configure it to proxy to GoBlog's port (default 8080) and disable `publicHttps`. Example Caddy config:

```
yourdomain.com {
    reverse_proxy localhost:8080
}
```

**Important:** The [security headers](#security-headers) (including the Content Security Policy) are only enabled automatically together with HTTPS handled by GoBlog itself (`publicHttps` or `httpsCert` and `httpsKey`). With a reverse proxy terminating TLS, set `securityHeaders: true` explicitly:

```yaml
server:
  securityHeaders: true
```

Without them, responses have no Content Security Policy, `X-Content-Type-Options` or `Referrer-Policy`, so any HTML or JavaScript that ends up in a page runs in the context of your blog, including the logged-in admin pages.

## Data Storage

GoBlog stores all data in the `data` directory:

- `data/db.sqlite` - SQLite database (posts, comments, sessions, etc.)
- `data/media/` - Uploaded media files (served at `/m/`)
- `data/profileImage` - Your profile image
- `data/access.log` - HTTP access logs (if enabled)
- `data/media-migrate.json` - Media migration perceptual hash cache

Always backup the `data` directory regularly.

## OpenID Connect (OIDC) Login
GoBlog can be used as an OIDC client, so you can log in with an external identity provider such as [Pocket ID](https://pocket-id.org/). The account link is stored in the database and configured via the Settings UI.

```yaml
oidc:
  enabled: true
  issuer: https://id.example.com
  clientId: goblog
  clientSecret: "" # Leave empty for public clients using PKCE
```

- **`enabled`**: Enable OIDC support.
- **`issuer`**: OIDC issuer URL. The provider configuration is discovered via `<issuer>/.well-known/openid-configuration`.
- **`clientId`** / **`clientSecret`**: Client credentials from your provider. PKCE is always used, so the secret is optional for public clients.
- Register `https://your-blog.example.com/oidc/callback` as the redirect URI at your provider.
- If you use `altAddresses`, also register `https://your-alt-address.example.com/oidc/callback`; login works on alt addresses too, with the callback returning to the address it was started from.

After enabling OIDC, log in as usual and open the Settings UI to link your account. Once linked, the login page offers a button to log in with the provider; the linked subject is verified on every login. Unlinking is only allowed while a password or passkey remains, to prevent lockout.

## Important Notes

- **Reload**: After changing the config file, restart GoBlog or use `/reload` (only rebuilds router, doesn't re-read YAML).
- **Profile image**: Stored at the path specified by `user.profileImageFile` (default: `data/profileImage`). Configured via the Settings UI.
- **Default values**: Most settings have sensible defaults. Only configure what you need to change.
- **postAsHome**: Set `postAsHome: true` on a blog to use a post as the homepage instead of the post index. See [`features.md`](features.md#static-homepage) for details.
