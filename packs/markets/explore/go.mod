module github.com/GeometerLabs/markets/explore

go 1.26.0

require (
	github.com/GeometerLabs/markets/app v0.0.0
	github.com/GeometerLabs/geometer-sdk/go v0.0.0
)

require (
	github.com/GeometerLabs/markets/adapters v0.0.0 // indirect
	github.com/GeometerLabs/markets/core v0.0.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/sony/gobreaker v1.0.0 // indirect
	github.com/zalando/go-keyring v0.2.8 // indirect
	golang.org/x/crypto v0.57.0 // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/sqlite v1.62.0 // indirect
)

replace (
	// Pure-Go Markets domain kernel lives in this pack.
	github.com/GeometerLabs/markets/core => ../core
	// Canonical geo/2 adapter & contract SDK lives in sibling geometer-sdk repo.
	github.com/GeometerLabs/geometer-sdk/go => ../../../../geometer-sdk/go
	// Explore world exercises markets/app/stresscheck in geometer-enterprise.
	github.com/GeometerLabs/markets/app => ../../../../geometer-enterprise/verticals/markets-app/app
	github.com/GeometerLabs/markets/adapters => ../../../../geometer-enterprise/verticals/markets-app/adapters
	github.com/GeometerLabs/markets/verify => ../../../../geometer-enterprise/verticals/markets-app/verify
)
