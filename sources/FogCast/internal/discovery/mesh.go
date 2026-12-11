package discovery

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/brutella/dnssd"

	"github.com/fes-system/fes/sources/software/internal/meshcontent"
)

const (
	// MeshProtocol is the major.minor this build advertises. A different
	// major fails closed for a session that needs the mesh contract. Minor
	// additions may add optional TXT fields. Phase 0 peers omit mesh and
	// stay directly bindable.
	MeshProtocol      = "1.0"
	meshProtocolMajor = 1

	nodeIDKey = "node_id"
	meshKey   = "mesh"
	capKey    = "cap"
	ttlKey    = "ttl"

	// A DNS-SD TXT character-string is at most 255 octets (RFC 6763).
	// cap= takes four of those, so the value is at most 251.
	capValueOctets = 255 - len(capKey) - 1

	// ExecuteFPGANative is the kit's execute kind. It is not a claim that
	// any RBF runs, and it does not name a display title or a file path.
	ExecuteFPGANative = "fpga_native"

	capDisplaySink = "display_sink"
	capInputSource = "input_source"
	capExecute     = "execute"
)

// MeshVersion is a mesh-protocol major.minor pair.
type MeshVersion struct {
	Major int
	Minor int
}

func (v MeshVersion) String() string {
	return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor)
}

// ABI is one package family an Execute kind can run, when the node knows it.
type ABI struct {
	ID    string `json:"id"`
	Major int    `json:"major"`
}

// Execute is one advertised execute kind and, when known, its ABI families.
type Execute struct {
	Kind string `json:"kind"`
	ABIs []ABI  `json:"abis,omitempty"`
}

// Capabilities is the node's advertised bag. Absent entries are not claims.
// DisplaySink means the node can present. It does not mean the picture is up.
type Capabilities struct {
	Execute     []Execute `json:"execute,omitempty"`
	DisplaySink bool      `json:"display_sink,omitempty"`
	InputSource bool      `json:"input_source,omitempty"`
}

// ObservedNode is one directly bindable DNS-SD advertisement in the host
// inventory. Silence and a missing ttl drop the row from a later collect.
// That absence is not a kit-lease release. AddressConflict is true when
// the browse window saw advertisements for this node id at more than one
// address; Address is then empty, so no caller dials either contender.
type ObservedNode struct {
	NodeID               string
	TargetID             string
	Mesh                 string
	Cap                  string
	Capabilities         Capabilities
	Address              string
	TTLSeconds           *int
	CapabilitiesUnusable bool
	AddressConflict      bool
}

// SilenceReleasesLease reports whether dropping this row frees a kit lease.
func (ObservedNode) SilenceReleasesLease() bool { return false }

// Advertisement is a parsed DNS-SD TXT record. Phase 0 records omit mesh
// fields. Unknown keys are ignored. Credentials, titles, and lease secrets
// are not fields of this value.
type Advertisement struct {
	TargetID             string
	NodeID               string
	DiscoveryProtocol    string
	Mesh                 *MeshVersion
	Capabilities         Capabilities
	TTLSeconds           *int
	NodeIDConflict       bool
	MeshUnusable         bool
	CapabilitiesUnusable bool
	TTLUnusable          bool
}

// PictureUp reports session picture liveness. Discovery never sets it.
// HDMI and ADV health are not this advertisement.
func (Advertisement) PictureUp() bool { return false }

func observedNode(entry dnssd.BrowseEntry) (ObservedNode, bool) {
	address, ad, ok := browseEndpoint(entry)
	if !ok || !ValidID(ad.NodeID) {
		return ObservedNode{}, false
	}
	node := ObservedNode{
		NodeID:               ad.NodeID,
		TargetID:             ad.TargetID,
		Capabilities:         ad.Capabilities,
		Address:              address,
		CapabilitiesUnusable: ad.CapabilitiesUnusable,
	}
	if ad.Mesh != nil {
		node.Mesh = ad.Mesh.String()
	}
	if !ad.CapabilitiesUnusable {
		if cap, ok := entry.Text[capKey]; ok {
			node.Cap = cap
		}
	}
	if ad.TTLSeconds != nil {
		seconds := *ad.TTLSeconds
		node.TTLSeconds = &seconds
	}
	return node, true
}

// SilenceReleasesLease reports whether advertisement silence frees a kit
// lease. It is always false. Silence past a parsed TTL is absence for a
// future placement choice only. Lease release stays claim, renew, and expiry.
func (Advertisement) SilenceReleasesLease() bool { return false }

// DirectBindable reports a Phase 0 bind: discovery protocol and target id.
// A missing mesh version, a mismatched mesh major, and a parse-only TTL do
// not remove that bind.
func (a Advertisement) DirectBindable() bool {
	return a.DiscoveryProtocol == protocolVersion && ValidID(a.TargetID)
}

// MeshSessionCompatible reports a session that needs this build's mesh
// contract. Phase 0 omission is directly bindable and is not mesh-compatible.
// A major mismatch fails closed here and still leaves DirectBindable set.
func (a Advertisement) MeshSessionCompatible() bool {
	return a.DirectBindable() &&
		!a.NodeIDConflict &&
		!a.MeshUnusable &&
		!a.CapabilitiesUnusable &&
		a.Mesh != nil &&
		a.Mesh.Major == meshProtocolMajor
}

// ReadyHereInput is the bound session ReadyHere evaluates.
// A nil input means the ensure seam is off: compositionReady stays the
// Phase 0 and Phase 1 signal.
type ReadyHereInput struct {
	Entry meshcontent.Entry
	Bound meshcontent.Bound
}

// MeshMajorCompatible reports whether mesh is this build's protocol major.
// An empty version is the Phase 0 omission and is not compatible. A
// different major fails closed. A newer minor of the same major is
// compatible.
func MeshMajorCompatible(mesh string) bool {
	version, ok := parseMeshVersion(strings.TrimSpace(mesh))
	return ok && version.Major == meshProtocolMajor
}

// ReadyForBoundExecutor reports whether this shell can play here.
// foreign is another node's advertisement. Its Execute capability cannot
// grant Ready. When here is nil the seam is off and compositionReady is
// the signal. When here is set, ReadyHere decides and compositionReady
// is not a substitute.
func ReadyForBoundExecutor(compositionReady bool, foreign Advertisement, here *ReadyHereInput) (bool, meshcontent.Block) {
	if here == nil {
		if compositionReady {
			return true, meshcontent.BlockNone
		}
		return false, meshcontent.BlockNone
	}
	// ReadyHere does not read foreign. An Execute advertisement on that
	// node is not a binding this shell can use.
	return meshcontent.ReadyHere(here.Entry, here.Bound)
}

// KitCapabilities is what the target agent can advertise honestly.
// Execute is fpga_native without ABI families: advertisement starts before
// this process has a package inventory. An empty family list is not "any RBF".
// DisplaySink means the kit can present, not that HDMI or ADV is live.
// InputSource is the kit's local pad path for one play session.
// Catalog, Content, Shell, and Coordinator are omitted.
func KitCapabilities() Capabilities {
	return Capabilities{
		Execute:     []Execute{{Kind: ExecuteFPGANative}},
		DisplaySink: true,
		InputSource: true,
	}
}

// EncodeKitTXT builds the kit announcement. node_id is id. This does not
// mint a second identifier.
func EncodeKitTXT(id string) ([]string, error) {
	return EncodeTXT(id, KitCapabilities())
}

// EncodeTXT builds additive DNS-SD text. protocol and target_id stay the
// Phase 0 keys. node_id repeats id. mesh and cap follow.
func EncodeTXT(id string, caps Capabilities) ([]string, error) {
	if !ValidID(id) {
		return nil, fmt.Errorf("target ID is invalid")
	}
	cap, err := encodeCapabilities(caps)
	if err != nil {
		return nil, err
	}
	text := []string{
		"protocol=" + protocolVersion,
		"target_id=" + id,
		nodeIDKey + "=" + id,
		meshKey + "=" + MeshProtocol,
	}
	if cap != "" {
		text = append(text, capKey+"="+cap)
	}
	return text, nil
}

// ParseTXT reads discovery text. Omitted mesh fields leave a Phase 0
// advertisement. A ttl value is stored and does not arm a lease clock.
func ParseTXT(text map[string]string) Advertisement {
	ad := Advertisement{
		TargetID:          text["target_id"],
		NodeID:            text["target_id"],
		DiscoveryProtocol: text["protocol"],
	}
	if node, ok := text[nodeIDKey]; ok {
		switch {
		case node == ad.TargetID && ValidID(node):
			ad.NodeID = node
		default:
			// Keep the stable target id. Do not adopt a second identifier.
			ad.NodeID = ad.TargetID
			ad.NodeIDConflict = true
		}
	}
	if raw, ok := text[meshKey]; ok {
		version, ok := parseMeshVersion(raw)
		if !ok {
			ad.MeshUnusable = true
		} else {
			ad.Mesh = &version
		}
	}
	if raw, ok := text[capKey]; ok {
		caps, ok := parseCapabilities(raw)
		if !ok {
			ad.CapabilitiesUnusable = true
		} else {
			ad.Capabilities = caps
		}
	}
	if raw, ok := text[ttlKey]; ok {
		seconds, ok := parseTTL(raw)
		if !ok {
			ad.TTLUnusable = true
		} else {
			ad.TTLSeconds = &seconds
		}
	}
	return ad
}

func encodeCapabilities(caps Capabilities) (string, error) {
	tokens := make([]string, 0, 2+len(caps.Execute))
	if caps.DisplaySink {
		tokens = append(tokens, capDisplaySink)
	}
	if caps.InputSource {
		tokens = append(tokens, capInputSource)
	}
	executes := append([]Execute(nil), caps.Execute...)
	sort.Slice(executes, func(i, j int) bool { return executes[i].Kind < executes[j].Kind })
	seenKind := map[string]struct{}{}
	for _, execute := range executes {
		if !validToken(execute.Kind) {
			return "", fmt.Errorf("execute kind %q is invalid", execute.Kind)
		}
		if _, dup := seenKind[execute.Kind]; dup {
			return "", fmt.Errorf("execute kind %q is repeated", execute.Kind)
		}
		seenKind[execute.Kind] = struct{}{}
		token := capExecute + ":" + execute.Kind
		abis := append([]ABI(nil), execute.ABIs...)
		sort.Slice(abis, func(i, j int) bool {
			if abis[i].ID != abis[j].ID {
				return abis[i].ID < abis[j].ID
			}
			return abis[i].Major < abis[j].Major
		})
		seenABI := map[string]struct{}{}
		for _, abi := range abis {
			if !validABIID(abi.ID) || abi.Major < 0 || abi.Major > 65535 {
				return "", fmt.Errorf("execute abi is invalid")
			}
			key := abi.ID + "/" + strconv.Itoa(abi.Major)
			if _, dup := seenABI[key]; dup {
				continue
			}
			seenABI[key] = struct{}{}
			token += ":" + key
		}
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	bag := strings.Join(tokens, ",")
	if len(bag) > capValueOctets {
		return "", fmt.Errorf("capability bag exceeds %d octets", capValueOctets)
	}
	return bag, nil
}

func parseMeshVersion(raw string) (MeshVersion, bool) {
	majorText, minorText, ok := strings.Cut(raw, ".")
	if !ok || strings.Contains(minorText, ".") {
		return MeshVersion{}, false
	}
	major, ok := parseSmallInt(majorText)
	if !ok {
		return MeshVersion{}, false
	}
	minor, ok := parseSmallInt(minorText)
	if !ok {
		return MeshVersion{}, false
	}
	return MeshVersion{Major: major, Minor: minor}, true
}

func parseCapabilities(raw string) (Capabilities, bool) {
	if raw == "" || len(raw) > capValueOctets || strings.Contains(raw, " ") {
		return Capabilities{}, false
	}
	var caps Capabilities
	executes := map[string]*Execute{}
	for _, token := range strings.Split(raw, ",") {
		if token == "" {
			return Capabilities{}, false
		}
		switch token {
		case capDisplaySink:
			caps.DisplaySink = true
		case capInputSource:
			caps.InputSource = true
		default:
			kind, abis, ok := parseExecuteToken(token)
			if !ok {
				// Unknown tokens are optional minor fields. A broken execute
				// token makes the bag unusable rather than half-trusted.
				if strings.HasPrefix(token, capExecute+":") || strings.Contains(token, " ") {
					return Capabilities{}, false
				}
				continue
			}
			current := executes[kind]
			if current == nil {
				current = &Execute{Kind: kind}
				executes[kind] = current
			}
			current.ABIs = append(current.ABIs, abis...)
		}
	}
	if len(executes) > 0 {
		kinds := make([]string, 0, len(executes))
		for kind := range executes {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		caps.Execute = make([]Execute, 0, len(kinds))
		for _, kind := range kinds {
			execute := executes[kind]
			execute.ABIs = dedupABIs(execute.ABIs)
			caps.Execute = append(caps.Execute, *execute)
		}
	}
	return caps, true
}

func parseExecuteToken(token string) (string, []ABI, bool) {
	parts := strings.Split(token, ":")
	if len(parts) < 2 || parts[0] != capExecute || !validToken(parts[1]) {
		return "", nil, false
	}
	abis := make([]ABI, 0, len(parts)-2)
	for _, spec := range parts[2:] {
		id, majorText, ok := strings.Cut(spec, "/")
		if !ok || !validABIID(id) {
			return "", nil, false
		}
		major, ok := parseSmallInt(majorText)
		if !ok {
			return "", nil, false
		}
		abis = append(abis, ABI{ID: id, Major: major})
	}
	return parts[1], abis, true
}

func dedupABIs(abis []ABI) []ABI {
	sort.Slice(abis, func(i, j int) bool {
		if abis[i].ID != abis[j].ID {
			return abis[i].ID < abis[j].ID
		}
		return abis[i].Major < abis[j].Major
	})
	out := abis[:0]
	var prev string
	for _, abi := range abis {
		key := abi.ID + "/" + strconv.Itoa(abi.Major)
		if key == prev {
			continue
		}
		prev = key
		out = append(out, abi)
	}
	return out
}

func parseTTL(raw string) (int, bool) {
	if len(raw) > 8 {
		return 0, false
	}
	seconds, ok := parseSmallInt(raw)
	if !ok || seconds < 1 {
		return 0, false
	}
	return seconds, true
}

func parseSmallInt(raw string) (int, bool) {
	if raw == "" || (len(raw) > 1 && raw[0] == '0') {
		return 0, false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > 65535 {
		return 0, false
	}
	return n, true
}

func validToken(value string) bool {
	if value == "" || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func validABIID(value string) bool {
	if value == "" || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}
