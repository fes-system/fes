package rooms

import (
	"strings"

	"github.com/DeanoC/FogCast/hostclient"
	"github.com/DeanoC/FogCast/protocol"
)

// ClassifyGames maps a library result set onto Checking, Missing, Needs a
// choice, Unavailable, or Ready. The caller reports Checking while the
// query is still in flight. query, when set, filters titles; an exact
// title match wins over looser contains-matches.
// Ready is Phase 0 composition when the game has no ReadyHere result.
// When ReadyHere is set, that result is Ready: a false result is
// Unavailable, and a slot mid-pull (ensure_in_progress) is Checking.
// An empty or unknown ready block is Unavailable, not Ready.
// A selected placement leaves that Ready path in place, so Play does not
// ask which machine.
// Unresolved and fail closed are not Ready. A mesh Execute
// advertisement is not an input and cannot change the result.
// Needs a choice is only the viable play options: two Ready backends or
// two Ready editions. One viable option is Ready with no prompt.
// Skew, in use, not installed, and other fail-closed rows are
// Unavailable with a short reason. They are never a choice.
// The returned games are those play rows. Blocked siblings are omitted
// here; publish and refresh keep them on Destination.Candidates.
func ClassifyGames(games []hostclient.Game, query string) (Availability, []hostclient.Game) {
	state, choices, _ := playSplit(games, query)
	return state, choices
}

// playSplit filters to the query's candidate set and the play rows.
// choices is what Confirm may offer. candidates keeps every sibling,
// including Unavailable ones, so a later refresh can reclassify them.
func playSplit(games []hostclient.Game, query string) (state Availability, choices, candidates []hostclient.Game) {
	matches := matchingGames(games, query)
	if len(matches) == 0 {
		return AvailMissing, nil, nil
	}
	if exact := exactTitleMatches(matches, query); len(exact) > 0 {
		matches = exact
	}
	candidates = append([]hostclient.Game(nil), matches...)
	viable, blocked, checking := partitionPlayOptions(matches)
	switch {
	case len(viable) > 1:
		return AvailNeedsChoice, viable, candidates
	case len(viable) == 1:
		return AvailReady, viable, candidates
	case checking:
		return AvailChecking, matches, candidates
	case len(blocked) == 0:
		return AvailMissing, nil, nil
	default:
		return AvailUnavailable, blocked, candidates
	}
}

// storePlay classifies games onto d. retargetReadyID points GameID at the
// sole ready row when the previous id is no longer that row. A script-set
// id is left alone when retargetReadyID is false.
func (d *Destination) storePlay(games []hostclient.Game, retargetReadyID bool) {
	if d == nil {
		return
	}
	state, choices, candidates := playSplit(games, d.Query)
	d.Availability = state
	d.Matches = choices
	d.Candidates = candidates
	if state == AvailReady && len(choices) == 1 {
		id := strings.TrimSpace(d.GameID)
		switched := retargetReadyID && id != "" && id != choices[0].ID
		if id == "" || switched {
			d.GameID = choices[0].ID
			if switched {
				if system := strings.TrimSpace(choices[0].System); system != "" {
					d.System = system
				}
			}
		}
	}
	if d.System == "" && len(choices) == 1 {
		d.System = choices[0].System
	}
}

// PlayChoices is the viable rows a Needs a choice confirm may offer.
// Blocked siblings are not included.
func PlayChoices(d Destination) []hostclient.Game {
	if d.Availability != AvailNeedsChoice {
		return nil
	}
	out := make([]hostclient.Game, 0, len(d.Matches))
	for _, g := range d.Matches {
		if g.LaunchEligible() {
			out = append(out, g)
		}
	}
	return out
}

func partitionPlayOptions(matches []hostclient.Game) (viable, blocked []hostclient.Game, checking bool) {
	for _, game := range matches {
		if game.ReadyHere != nil && !*game.ReadyHere && game.LaunchBlock() == hostclient.LaunchEnsureProgress {
			checking = true
			continue
		}
		if game.LaunchEligible() {
			viable = append(viable, game)
			continue
		}
		blocked = append(blocked, game)
	}
	return viable, blocked, checking
}

// PlayChoiceKind is backend when the viable rows use more than one
// execute kind (FPGA versus emulator). Same-kind rows are editions.
func PlayChoiceKind(matches []hostclient.Game) ChoiceKind {
	if len(matches) < 2 {
		return ChoiceNone
	}
	seen := ""
	for _, game := range matches {
		exec := playExecution(game)
		if exec == "" {
			continue
		}
		if seen == "" {
			seen = exec
			continue
		}
		if exec != seen {
			return ChoiceBackend
		}
	}
	return ChoiceEdition
}

func playExecution(game hostclient.Game) string {
	exec := strings.TrimSpace(game.Execution)
	switch exec {
	case "fpga_native", "fpga_development":
		return "fpga_native"
	default:
		return exec
	}
}

// BackendLabel is the sofa name for one play option.
func BackendLabel(game hostclient.Game) string {
	switch playExecution(game) {
	case "fpga_native":
		return "FPGA"
	default:
		sys := strings.TrimSpace(game.System)
		if sys == "" {
			return game.Title
		}
		return strings.ToUpper(sys)
	}
}

// ApplyForeignLease applies a foreign kit lease to each launch-eligible
// candidate before viable choices are counted. foreign is false for the
// shell that holds the grant, including after Soft-stop. A leased option is
// Unavailable with the in-use reason.
// Confirm then explains and does not launch or take the lease. An existing
// catalog block (firmware, skew) is left as that block. A leased sibling
// stays in Candidates with the in-use reason and is not a choice, so a
// later refresh can reclassify it when the lease is released. A core
// destination is left to tenfoot, which applies the local in-use copy and
// refuses Confirm. An Execute advertisement is not an input.
func ApplyForeignLease(d Destination, foreign bool) Destination {
	if !foreign || d.Kind == KindRoom || d.Kind == KindLibrary || d.Kind == KindAction || d.Kind == KindCore || d.Kind == KindFamily {
		return d
	}
	source := d.Candidates
	if len(source) == 0 {
		source = d.Matches
	}
	if len(source) == 0 {
		return d
	}
	next := make([]hostclient.Game, len(source))
	changed := false
	for i, g := range source {
		next[i] = g
		if !g.LaunchEligible() {
			continue
		}
		next[i] = leaseHeldCandidate(g)
		changed = true
	}
	if !changed {
		return d
	}
	state, choices, candidates := playSplit(next, d.Query)
	d.Availability = state
	d.Matches = choices
	d.Candidates = candidates
	d.Choice = ChoiceNone
	d.LeaseHeld = false
	d.ReadyBlock = ""
	d.NextAction = ""
	if state == AvailReady && len(choices) == 1 {
		d.GameID = choices[0].ID
		if title := strings.TrimSpace(preparedGameTitle(choices[0])); title != "" {
			d.Label = title
		}
		if system := strings.TrimSpace(choices[0].System); system != "" {
			d.System = system
		}
	}
	d.applyMeshFacts()
	if state == AvailUnavailable && allLeaseHeld(choices) {
		d.LeaseHeld = true
		if len(choices) == 1 {
			d.ReadyBlock = choices[0].ReadyBlock
			d.NextAction = choices[0].NextAction
		}
	}
	d.FillCopy()
	d.FillHistory()
	return d
}

func leaseHeldCandidate(g hostclient.Game) hostclient.Game {
	ready := false
	g.ReadyHere = &ready
	g.ReadyBlock = string(hostclient.LaunchLeaseHeld)
	g.NextAction = "wait_for_lease"
	return g
}

func allLeaseHeld(matches []hostclient.Game) bool {
	if len(matches) == 0 {
		return false
	}
	for _, g := range matches {
		if g.LaunchBlock() != hostclient.LaunchLeaseHeld {
			return false
		}
	}
	return true
}

func matchingGames(games []hostclient.Game, query string) []hostclient.Game {
	q := normalizeTitle(query)
	out := make([]hostclient.Game, 0, len(games))
	for _, g := range games {
		if q == "" || strings.Contains(normalizeTitle(g.Title), q) {
			out = append(out, g)
			continue
		}
		if display := preparedGameTitle(g); display != g.Title && strings.Contains(normalizeTitle(display), q) {
			out = append(out, g)
		}
	}
	return out
}

func exactTitleMatches(games []hostclient.Game, query string) []hostclient.Game {
	q := normalizeTitle(query)
	if q == "" {
		return nil
	}
	var out []hostclient.Game
	for _, g := range games {
		if normalizeTitle(g.Title) == q {
			out = append(out, g)
			continue
		}
		if display := preparedGameTitle(g); display != g.Title && normalizeTitle(display) == q {
			out = append(out, g)
		}
	}
	return out
}

func normalizeTitle(s string) string {
	return protocol.CanonicalEditionQuery(s)
}

// DestinationPreferenceKey is the household edition-preference key for a
// published location (query, else label, plus platform).
func DestinationPreferenceKey(d Destination) string {
	q := strings.TrimSpace(d.Query)
	if q == "" {
		q = strings.TrimSpace(d.Label)
	}
	return protocol.EditionKey(q, d.Platform)
}

// ApplyEditionPreference collapses Needs a choice onto the saved edition when
// that game is still in the current match set. Unknown or stale IDs leave the
// destination unchanged so Confirm still forces a choice.
func ApplyEditionPreference(d Destination, gameID string) Destination {
	gameID = strings.TrimSpace(gameID)
	if gameID == "" || d.Availability != AvailNeedsChoice {
		return d
	}
	for _, g := range d.Matches {
		if g.ID != gameID {
			continue
		}
		d.GameID = g.ID
		d.Matches = []hostclient.Game{g}
		d.Label = preparedGameTitle(g)
		d.System = g.System
		state, picked := ClassifyGames([]hostclient.Game{g}, "")
		d.Availability = state
		d.Choice = ChoiceNone
		if len(picked) == 1 {
			d.Matches = picked
		}
		d.FillCopy()
		d.FillHistory()
		return d
	}
	return d
}
