module github.com/GeometerLabs/commerce/explore

go 1.26.0

require (
	github.com/GeometerLabs/commerce/adapters v0.0.0
	github.com/GeometerLabs/commerce/app v0.0.0
	github.com/GeometerLabs/commerce/core v0.0.0
	github.com/GeometerLabs/geometer-sdk/go v0.0.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/sqlite v1.62.0 // indirect
)

replace (
	// Pure-Go Commerce domain kernel and ACP/UCP linter live in this pack.
	github.com/GeometerLabs/commerce/core => ../core
	github.com/GeometerLabs/commerce/lint => ../lint
	// Canonical geo/2 adapter & contract SDK lives in sibling geometer-sdk repo.
	github.com/GeometerLabs/geometer-sdk/go => ../../../../geometer-sdk/go
	// Explore worlds exercise commerce/app/explorebridge & adapters/ports in geometer-enterprise.
	github.com/GeometerLabs/commerce/app => ../../../../geometer-enterprise/verticals/commerce-app
	github.com/GeometerLabs/commerce/adapters => ../../../../geometer-enterprise/verticals/commerce-app/adapters
	github.com/GeometerLabs/commerce/verify => ../../../../geometer-enterprise/verticals/commerce-app/verify
)
