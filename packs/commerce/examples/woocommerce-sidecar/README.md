# WooCommerce Sidecar Example

Runs an unmodified WordPress + WooCommerce instance beside the `geometer-commerce` sidecar with zero WordPress plugin code.

1. Start the local stack: `docker compose up -d`
2. Create a WooCommerce REST API v3 key pair under WooCommerce -> Settings -> Advanced -> REST API.
3. Point `geometer-commerce` at `http://wordpress/wp-json/wc/v3` and run `geometer-commerce serve`.
4. Verify generated feeds and profiles offline:
   - `curl -s http://127.0.0.1:8080/feeds/acp.jsonl.gz -o feed.jsonl.gz && commerce-lint -kind acp-jsonl feed.jsonl.gz`
   - `curl -s http://127.0.0.1:8080/.well-known/ucp -o ucp.json && commerce-lint -kind ucp ucp.json`
