"""Construct the fitted Boolean netlist against the authenticated tool models."""
from probe import B, s, vendor, wn

vo = B / 'proof/eda/reports/questa/golden_top.vo'

def netlist():
    model = s.ControllerFunctionalProof
    return wn.Netlist(vo, vendor / model.ATOMS_REL, vendor / model.PRIMS_REL)
