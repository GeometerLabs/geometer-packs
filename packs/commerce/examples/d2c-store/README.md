# D2C Apparel Store Example

Quickstart for a self-hosted D2C store using `geometer-commerce init`, `geometer-commerce check`, `geometer-commerce simulate`, and `geometer-commerce serve`:

```bash
geometer-commerce init -dir ./store-data -store-id d2c-apparel-01 -merchant "Acme Apparel Pvt Ltd"
geometer-commerce check -dir ./store-data -engine both
geometer-commerce serve -dir ./store-data -public-addr 127.0.0.1:8080 -admin-addr 127.0.0.1:8081
```
