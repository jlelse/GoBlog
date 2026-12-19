# ZAP baseline scan

With the [demo](../demo/) stopped, run `./zap/run.sh` from the repository root.
You need the demo prerequisites plus Docker, `curl` and `jq`.

The script starts a fresh demo, runs the traditional Spider and Client Spider
with passive checks, then stops the server. Open `zap/reports/baseline.html`
to see the results.

Two passive alerts are expected and remain visible:

- **Cross-Domain Misconfiguration:** anonymous public feeds allow cross-origin
  reads for web-based feed readers.
- **Absence of Anti-CSRF Tokens:** comment forms use browser origin checks
  instead of hidden tokens. Webmention intentionally accepts cross-site posts.

Review these alerts if they appear on other endpoints.
