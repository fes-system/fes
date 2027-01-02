module github.com/fes-system/fes/platform/embedded/fesos

go 1.26.5

require (
	github.com/fes-system/fes/platform/de25runtime v0.0.0
	github.com/fes-system/fes/sources/software v0.0.0
	github.com/google/uuid v1.6.0
	github.com/hirochachacha/go-smb2 v1.1.0
	github.com/soypat/lneto v0.3.3-0.20260824224105-c879d0497c05
	github.com/usbarmory/tamago v1.26.5
	golang.org/x/crypto v0.53.0
	golang.org/x/crypto/x509roots/fallback v0.0.0-20261204221139-988db5b9fb6e
	golang.org/x/sys v0.46.0
)

require (
	github.com/brutella/dnssd v1.2.14 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/btree v1.1.2 // indirect
	github.com/hanwen/go-fuse/v2 v2.11.0 // indirect
	github.com/hashicorp/mdns v1.0.6 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/miekg/dns v1.1.61 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/vishvananda/netlink v1.2.1-beta.2 // indirect
	github.com/vishvananda/netns v0.0.0-20210104183010-2eb08e3e575f // indirect
	golang.org/x/mod v0.37.0 // indirect
	golang.org/x/net v0.56.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/time v0.7.0 // indirect
	golang.org/x/tools v0.47.0 // indirect
	gosqlite.org v0.14.0 // indirect
	gvisor.dev/gvisor v0.0.0-20250911055229-61a46406f068 // indirect
	modernc.org/libc v1.74.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
	modernc.org/sqlite v1.55.0 // indirect
	rsc.io/qr v0.2.0 // indirect
)

require (
	github.com/fes-system/fes/sources/fpga/expansion v0.0.0
	github.com/fes-system/fes/sources/software/appliance v0.0.0 // indirect
	github.com/geoffgarside/ber v1.1.0 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/usbarmory/go-net v0.0.0-20260924083839-356cbf14db9e
	github.com/yuin/gopher-lua v1.1.2 // indirect
	golang.org/x/image v0.31.0 // indirect
	golang.org/x/text v0.40.0 // indirect
)

replace github.com/fes-system/fes/platform/de25runtime => ../../de25runtime

replace github.com/fes-system/fes/sources/software => ../../../sources/FogCast

replace github.com/fes-system/fes/sources/software/appliance => ../../../sources/FogCast/appliance

replace github.com/fes-system/fes/sources/fpga/expansion => ../../../sources/misteross/expansion
