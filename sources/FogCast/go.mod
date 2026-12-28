module github.com/fes-system/fes/sources/software

go 1.26.5

require (
	github.com/brutella/dnssd v1.2.14
	github.com/fes-system/fes/sources/fpga/expansion v0.0.0
	github.com/fes-system/fes/sources/software/appliance v0.0.0
	github.com/google/uuid v1.6.0
	github.com/hashicorp/mdns v1.0.6
	github.com/hirochachacha/go-smb2 v1.1.0
	github.com/pelletier/go-toml/v2 v2.4.3
	github.com/yuin/gopher-lua v1.1.2
	golang.org/x/crypto/x509roots/fallback v0.0.0-20261204221139-988db5b9fb6e
	golang.org/x/image v0.31.0
	golang.org/x/sys v0.46.0
	golang.org/x/text v0.40.0
	gosqlite.org v0.14.0
	modernc.org/sqlite v1.55.0
)

require github.com/hanwen/go-fuse/v2 v2.11.0

require rsc.io/qr v0.2.0

replace github.com/fes-system/fes/sources/software/appliance => ./appliance

replace github.com/fes-system/fes/sources/fpga/expansion => ../misteross/expansion

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/geoffgarside/ber v1.1.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/miekg/dns v1.1.61 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/vishvananda/netlink v1.2.1-beta.2 // indirect
	github.com/vishvananda/netns v0.0.0-20200728191858-db3c7e526aae // indirect
	golang.org/x/crypto v0.53.0 // indirect
	golang.org/x/mod v0.37.0 // indirect
	golang.org/x/net v0.56.0 // indirect
	golang.org/x/sync v0.22.0
	golang.org/x/tools v0.47.0 // indirect
	modernc.org/libc v1.74.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)
