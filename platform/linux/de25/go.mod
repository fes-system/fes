module github.com/fes-system/fes/platform/linux/de25

go 1.26.5

require (
	github.com/fes-system/fes/platform/de25runtime v0.0.0
	golang.org/x/sys v0.46.0
)

require (
	github.com/fes-system/fes/sources/fpga/expansion v0.0.0 // indirect
	github.com/fes-system/fes/sources/software v0.0.0 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
)

replace github.com/fes-system/fes/platform/de25runtime => ../../de25runtime

replace github.com/fes-system/fes/sources/software => ../../../sources/FogCast

replace github.com/fes-system/fes/sources/software/appliance => ../../../sources/FogCast/appliance

replace github.com/fes-system/fes/sources/fpga/expansion => ../../../sources/misteross/expansion
