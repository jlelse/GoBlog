# ZAP baseline scan

With the [demo](../demo/) stopped, run `./zap/run.sh` from the repository root.
You need the demo prerequisites plus Docker, `curl` and `jq`.

The script starts a fresh demo, runs the traditional Spider and Client Spider
with passive checks, then stops the server. Open `zap/reports/baseline.html`
to see the results.
