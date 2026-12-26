module github.com/QuantumNous/astrlink/core

go 1.26.12

require (
	github.com/MoeForge/moego v0.1.0-alpha.6
	github.com/MoeForge/moejs v0.1.0
	github.com/QuantumNous/astrlink/convo v0.0.0
	github.com/QuantumNous/new-api/pluginkit v0.1.0
	github.com/QuantumNous/new-api/relaykit v0.3.9
	github.com/andybalholm/brotli v1.2.8
	github.com/deepteams/webp v1.2.8
	github.com/ebitengine/purego v0.11.1
	github.com/evanw/esbuild v0.28.2
	github.com/expr-lang/expr v1.17.8
	github.com/gorilla/websocket v1.5.4-0.20240701034025-d67f41855da4
	github.com/klauspost/compress v1.20.3
	github.com/modelcontextprotocol/go-sdk v1.9.1
	github.com/pelletier/go-toml/v2 v2.4.3
	github.com/tailscale/hujson v0.0.0-20260727124030-b80ff77dac4f
	github.com/tidwall/gjson v1.19.0
	github.com/zalando/go-keyring v0.2.6
	go.yaml.in/yaml/v3 v3.0.5
	golang.org/x/crypto v0.60.0
	golang.org/x/image v0.45.0
	golang.org/x/net v0.64.0
	golang.org/x/oauth2 v0.37.0
	golang.org/x/sys v0.50.0
	modernc.org/sqlite v1.40.1
)

// convo is developed in this repository; consumers outside the monorepo fetch
// it through the nested-module tag convo/vX.Y.Z instead.
replace github.com/QuantumNous/astrlink/convo => ../convo

require (
	al.essio.dev/pkg/shellescape v1.5.1 // indirect
	cloud.google.com/go/compute/metadata v0.3.0 // indirect
	github.com/anknown/ahocorasick v0.0.0-20190904063843-d75dbd5169c0 // indirect
	github.com/anknown/darts v0.0.0-20151216065714-83ff685239e6 // indirect
	github.com/danieljoos/wincred v1.2.2 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/godbus/dbus/v5 v5.1.0 // indirect
	github.com/golang-jwt/jwt/v5 v5.3.1 // indirect
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/samber/lo v1.53.0 // indirect
	github.com/segmentio/asm v1.2.1 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/exp v0.0.0-20250620022241-b7579e27df2b // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	modernc.org/libc v1.66.10 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)
