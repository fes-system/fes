PYTHON ?= python3
OUTPUT ?=
VENDOR_ARCHIVE ?= /data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
QUARTUS_ROOTDIR ?=

.PHONY: help sim test project build
help:
	@printf '%s\n' 'sim: run DE25 clktest Verilator simulations' 'test: run Python build-contract unit tests' 'project: stage a self-contained Quartus Pro 26.3 project' 'build: compile a diagnostic SOF under the Quartus lease'

sim:
	$(PYTHON) sim.py

test:
	$(PYTHON) -m unittest -v test_build

project:
	@test -n "$(OUTPUT)" || { echo 'Set OUTPUT=/path/to/new/dir'; exit 1; }
	$(PYTHON) build.py project --vendor-archive "$(VENDOR_ARCHIVE)" --output "$(OUTPUT)"

build:
	@test -n "$(OUTPUT)" || { echo 'Set OUTPUT=/path/to/new/dir'; exit 1; }
	$(PYTHON) build.py build --vendor-archive "$(VENDOR_ARCHIVE)" --output "$(OUTPUT)" --quartus-root "$(QUARTUS_ROOTDIR)"
