# The CD-i family's make targets (ADR 0013). The misteross Makefile includes this
# file; a family repository carries it as fes/core.mk.

.PHONY: sim-fes-cdi
sim-fes-cdi:
	$(require_local_sim)
	$(PYTHON) scripts/sim_fes_cdi.py --verilator "$(VERILATOR)"

.PHONY: sim-fes-de25-cdi
sim-fes-de25-cdi:
	$(require_local_sim)
	$(PYTHON) boards/de25nano/cdi/sim.py
