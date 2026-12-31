# Advanced Topics

## Hooks

Execute shell commands on specific events. Configure globally in YAML.

```yaml
hooks:
  shell: /bin/bash

  hourly:
    - echo "Hourly task"

  prestart:
    - echo "Starting GoBlog"

  clearcache:
    - /usr/local/bin/purge-cdn-cache

  postpost:
    - echo "New post at {{.URL}}"

  postupdate:
    - echo "Updated {{.URL}}"

  postdelete:
    - echo "Deleted {{.URL}}"

  postundelete:
    - echo "Undeleted {{.URL}}"
```

The `clearcache` hook runs commands asynchronously after GoBlog invalidates its response cache, for example after saving a post or changing blog settings. It also runs when GoBlog's response cache is disabled, so you can use it to purge a CDN independently.

Post hooks receive template variables:
- `.URL` (string): The post's URL
- `.Post` (object): The post object with all post data

Use hooks for tasks like:
- Sending notifications to external services
- Triggering static site generators
- Backing up posts after changes
- Updating search indexes

## Regex Redirects

Create custom redirects using regular expressions:

```yaml
pathRedirects:
  - from: "\\/index\\.xml"
    to: ".rss"
    type: 302

  - from: "^\\/(old|legacy)\\/(.*)$"
    to: "/new/$2"
    type: 301
```

The `from` field is a Go regular expression. The `to` field can use capture groups (`$1`, `$2`, etc.). The `type` field is optional (defaults to 302).

## Post Aliases

Redirect old URLs to new posts using the `aliases` front matter parameter:

```yaml
---
path: /new-path
aliases:
  - /old-path
  - /another-old-path
---
```

Old URLs redirect permanently (301) to the new post.

## Custom Domains

### Short Domain

Use a custom short domain for compact post URLs:

```yaml
server:
  shortPublicAddress: https://short.example.com
```

Every post gets a short URL at `/s/{hex-id}` which redirects to the full post path.

### Media Domain

Use a custom domain for serving media files:

```yaml
server:
  mediaAddress: https://media.example.com
  cspDomains:
    - media.example.com  # Add to Content Security Policy
```

Custom domains (short URLs and media URLs) are global for the entire GoBlog instance. You cannot use different domains for different blogs on the same instance.

## Multiple Blogs

Run multiple blogs under one GoBlog installation. Common use cases:

- **Multiple languages**: Separate blogs for different languages
- **Different content types**: Personal vs. professional content

**Example configuration:**

```yaml
defaultBlog: en

blogs:
  en:
    path: /
    lang: en
    # title and description are configured via the settings UI

  de:
    path: /de
    lang: de

  fr:
    path: /fr
    lang: fr
```

Each blog has its own:
- Title and description (configurable via settings UI)
- Sections and taxonomies
- Menus and navigation
- Settings and preferences
- ActivityPub actor (`@blogname@yourdomain.com`)

All blogs share the same user account and global settings (server, database, etc.).

## Performance Tuning

### Enable Caching

Response caching is enabled by default with a 6-hour TTL. Configure in YAML (see [`example-config.yml`](/example-config.yml) for options):

```yaml
cache:
  enable: true
  expiration: 600  # Per-route override in seconds
```

Append `?cache=0` or `?cache=false` to any URL to skip the cache for that request.

GoBlog sends `X-GoBlog-Cacheable` with a content category on successful public responses served through the response cache: `public-html` for HTML pages, `public-feed` for RSS, Atom, and JSON feeds, `public-json` for JSON documents such as NodeInfo, WebFinger, OAuth metadata, and map data, `public-xml` for XML documents such as sitemaps, OPML exports, and OpenSearch descriptions, `public-text` for plain-text files such as `robots.txt` and `llms.txt`, `public-image` for images, and `public-asset` for bundled CSS and JavaScript. This covers published public posts, public index pages, comment pages, statistics, blogrolls, maps, contact forms, sitemaps, `robots.txt`, `llms.txt`, OpenSearch descriptions, profile images, media and static files, and bundled frontend assets. The marker is omitted when the request carries cookies or authorization, or when the response sets a cookie or has a restrictive cache policy. It is also omitted for unlisted posts, the post used as a static homepage, ActivityPub representations, and responses with a status other than 200. A CDN can use this header to opt matching responses into a short edge TTL while keeping its existing authentication and CAPTCHA bypasses.

### Optimize Database

Run SQLite maintenance commands:

```bash
sqlite3 data/db.sqlite "VACUUM;"
sqlite3 data/db.sqlite "ANALYZE;"
```

### Use CDN for Media

Configure external media storage (BunnyCDN, FTP) to offload media serving. See [`example-config.yml`](/example-config.yml) for configuration.

## Database Backup

### Automatic SQL Dump

Enable hourly SQL dumps:

```yaml
database:
  dumpFile: data/db.sql
```

### Manual Backup

Stop GoBlog, copy the `data` directory, restart:

```bash
# Docker
docker-compose down
cp -r data data-backup-$(date +%Y%m%d)
docker-compose up -d

# Binary
# Stop GoBlog, then:
cp -r data data-backup-$(date +%Y%m%d)
# Restart GoBlog
```

## Tor Hidden Service

GoBlog can serve as a Tor `.onion` hidden service. Set `server.tor: true` in your YAML config. Tor must be installed and available in `$PATH`.

When enabled, GoBlog:
- Generates and persists an Ed25519 private key at `data/tor/onion.pk` (the `.onion` address is stable across restarts)
- Starts an onion service on port 80
- Adds an `Onion-Location` HTTP header to all responses, directing Tor browsers to the `.onion` address
- Logs the `.onion` address at startup

The `.onion` address is derived from the persistent key, so it remains the same across restarts. The cache is purged when Tor starts.

## Docker Images

Two Docker images are available:

- `ghcr.io/jlelse/goblog:latest` - Base image
- `ghcr.io/jlelse/goblog:tools` - Includes `sqlite3`, `bash`, `curl` and other tools for hook commands or advanced users

## Troubleshooting

### Health Check Endpoint

GoBlog serves a `/ping` endpoint that returns HTTP 200 when the server is running. Use this for external monitoring, load balancers, or container health checks.

```bash
# CLI health check
./GoBlog --config ./config/config.yml healthcheck

# Manual check
curl -s -o /dev/null -w "%{http_code}" http://localhost:8080/ping
```

### Common Issues

**Posts not publishing**

- Check `status: published` in front matter
- Check `visibility: public` (or `unlisted`)
- For scheduled posts, ensure `published` date is in the past

**ActivityPub not working**

- Ensure `activityPub.enabled: true`
- Ensure `privateMode.enabled: false`
- Verify DNS resolves to your server
- Verify HTTPS is working properly

**Media uploads failing**

- Check available disk space
- Check file permissions on `data/media/`
- For external storage, verify credentials

### Logs

**Application logs:**

```bash
# Docker
docker-compose logs -f goblog

# Binary
./GoBlog --config ./config/config.yml
```

**Access logs:**

```yaml
server:
  logging: true
  logFile: data/access.log
  logMaxSize: 50 # Max size of a single log file in MB
  logMaxFiles: 30 # Maximum number of logs, including the active file
  logCompress: true # Compress rotated logs with gzip
```

**Debug mode:**

```yaml
debug: true
```

**Database debug:**

```yaml
database:
  debug: true  # Log all SQL queries
```

## Security

### Private Mode

Restrict all public access. When enabled, every page requires authentication and `X-Robots-Tag: noindex` is set on all responses:

```yaml
privateMode:
  enabled: true
```

### Security Headers

When `securityHeaders: true` (auto-enabled when GoBlog handles HTTPS itself, but not with a reverse proxy), GoBlog sets: `Strict-Transport-Security` (1 year), `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`, and a Content Security Policy. The CSP includes `frame-ancestors 'none'` (blocks all framing). See [`configuration.md`](configuration.md#security-headers) for CSP domain configuration.

Cookies are set as `Secure` when security headers are enabled or the public address uses HTTPS. A 100 MB body size limit is enforced on all requests.

### Access Logs

Enable HTTP access logging:

```yaml
server:
  logging: true
  logFile: data/access.log
  logMaxSize: 50 # Max size of a single log file in MB
  logMaxFiles: 30 # Maximum number of logs, including the active file
  logCompress: true # Compress rotated logs with gzip
```

Access logs use the Apache Combined Log Format and include the timestamp, method, path, protocol, status code, response size, referrer, and user agent. GoBlog omits client IP addresses for privacy (the host field is empty). `logFile` is a relative symlink to the active dated file (for example, `access.log.20261215`). Choose an unused path or an existing GoBlog log symlink. A single GoBlog process can own each log path at a time.

Logs rotate at midnight UTC on the next write, and before a write would exceed `logMaxSize` (default 50 MB). Additional files for the same day have numeric suffixes (`.1`, `.2`, …). A single oversized entry stays intact. Set `logMaxSize` to `0` to disable size rotation.

At startup and on each rotation, GoBlog keeps the active log and the newest closed logs up to `logMaxFiles` files in total (default 30). Logs never expire by age. Set `logMaxFiles` to `0` to keep all logs. If you previously used `0`, note that the old 30-day expiration no longer applies.

Set `server.logCompress` to `true` to gzip closed logs in the background after rotation (default: `false`). This requires a filesystem that supports hard links. GoBlog recovers interrupted compression at startup, even if compression has since been disabled. On the first log write, GoBlog compresses any remaining closed logs in plain text. The active log stays in plain text. Compressed files count toward the same retention limit and can be searched with `zgrep`.

During graceful shutdown, GoBlog gives HTTP requests up to five seconds to finish before closing the access log. Requests still running after that deadline may be missing from the log. Background log maintenance gets up to five more seconds. A second shutdown signal ends the wait immediately.

### Debug Logging

Enable verbose logging:

```yaml
debug: true
```

Enable SQL query logging:

```yaml
database:
  debug: true  # Log all SQL queries
```

### Profiling (pprof)

Enable Go's built-in profiling endpoints for performance analysis:

```yaml
pprof:
  enabled: true
  address: localhost:6060  # Optional, defaults to random port on localhost
```

When enabled, GoBlog starts a separate HTTP server with pprof endpoints:
- `/debug/pprof/` - Profiling index page
- `/debug/pprof/profile` - CPU profile (30-second sample)

The pprof server runs on a separate listener (not the main server) and is opt-in only. For CLI-based profiling, use the `--cpuprofile` and `--memprofile` flags.
