module github.com/compforge/repokit/apps/cli

go 1.26.0

require (
	github.com/compforge/codegraph v1.0.1-0.20261216034836-7065a2a7ff33
	github.com/compforge/go-stdx v0.1.1-0.20261010101953-ebb567922ec3
	github.com/compforge/quality-harness/sdks/go v0.0.0-20261105122955-dd898d2b95fc
	github.com/compforge/repokit/toolkit/go v0.118.1
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.0.10
	golang.org/x/mod v0.35.0
)

require (
	github.com/FlavioCFOliveira/GoGraph v0.17.3-0.20261123091815-186c4c48e5ea // indirect
	github.com/ProtonMail/go-crypto v1.1.6 // indirect
	github.com/RoaringBitmap/roaring/v2 v2.26.0 // indirect
	github.com/alitto/pond/v2 v2.7.1 // indirect
	github.com/antlr4-go/antlr/v4 v4.13.1 // indirect
	github.com/bits-and-blooms/bitset v1.25.0 // indirect
	github.com/bluekeyes/go-gitdiff v0.8.1 // indirect
	github.com/cloudflare/circl v1.6.3 // indirect
	github.com/cyphar/filepath-securejoin v0.6.1 // indirect
	github.com/emirpasic/gods v1.18.1 // indirect
	github.com/go-git/gcfg v1.5.1-0.20230307220236-3a3c6141e376 // indirect
	github.com/go-git/go-billy/v5 v5.9.2 // indirect
	github.com/go-git/go-git/v5 v5.19.3 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/jbenet/go-context v0.0.0-20150711004518-d14ea06fba99 // indirect
	github.com/jellydator/ttlcache/v3 v3.4.1 // indirect
	github.com/mschoch/smat v0.2.0 // indirect
	github.com/odvcencio/gotreesitter v1.0.0-rc.2.0.20261216004453-93d00007d68f // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/pjbgf/sha1cd v0.7.0 // indirect
	github.com/sergi/go-diff v1.3.2-0.20230802210424-5b0b94c5c0d3 // indirect
	github.com/tidwall/gjson v1.10.2 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.0 // indirect
	github.com/tidwall/tinylru v1.1.0 // indirect
	github.com/tidwall/wal v1.2.1 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/exp v0.0.0-20260410095643-746e56fc9e2f // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	gopkg.in/warnings.v0 v0.1.2 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	m31labs.dev/canopy v0.19.1-0.20261215214114-9394f61ba93f // indirect
)

// Temporary for CodeGraph until odvcencio/canopy#45 is available upstream.
replace m31labs.dev/canopy => github.com/qiankunli/canopy v0.19.1-0.20261216020123-277dacd61c69
