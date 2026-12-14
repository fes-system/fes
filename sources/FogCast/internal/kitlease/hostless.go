package kitlease

import contract "github.com/fes-system/fes/sources/software/kitlease"

// Keep these aliases for target-manager-local call sites while the public
// contract package owns the wire constants and predicates.
const (
	HostlessOwner   = contract.HostlessOwner
	HostlessPurpose = contract.HostlessPurpose
)

func HostlessSession(s Status) bool {
	return contract.HostlessSession(s)
}

func HostlessAllows(s Status, path string) bool {
	return contract.HostlessAllows(s, path)
}

func ForeignSession(s Status) bool {
	return contract.ForeignSession(s)
}
