package protocol

// CoreOption is one setting of a running MiSTer core's own menu. Value is an
// index into Values, and a disabled setting is shown greyed. A NextLaunch one
// shows the choice, which the running game does not have. ID holds within one
// core package; a setting is known across packages by its page and label.
type CoreOption struct {
	ID       uint     `json:"id"`
	Page     string   `json:"page,omitempty"`
	Label    string   `json:"label"`
	Values   []string `json:"values"`
	Value    uint     `json:"value"`
	Disabled bool     `json:"disabled,omitempty"`

	NextLaunch bool `json:"next_launch,omitempty"`
}

// CoreOptions is what the core shows now, in its menu's order.
type CoreOptions struct {
	Options []CoreOption `json:"options"`
}

func (o CoreOptions) Valid() bool {
	used := make(map[uint]bool, len(o.Options))
	for _, option := range o.Options {
		if option.ID < 1 || option.ID > 127 || used[option.ID] || option.Label == "" ||
			len(option.Values) < 2 || len(option.Values) > 256 {
			return false
		}
		used[option.ID] = true
	}
	return o.Options != nil
}

// CoreOptionsRequest reads the settings, after changing one if Set names it.
type CoreOptionsRequest struct {
	Set *CoreOptionChange `json:"set,omitempty"`
}

type CoreOptionChange struct {
	ID    uint `json:"id"`
	Value uint `json:"value"`
}

func (r CoreOptionsRequest) Valid() bool {
	return r.Set == nil || r.Set.ID >= 1 && r.Set.ID <= 127 && r.Set.Value <= 255
}

func (b DevelopmentMediaBinding) MatchesCoreOptions(s Status) bool {
	return b.Valid() && !b.Stream && s.State == StateActive && s.Development &&
		s.Recovery == "" && s.LastError == nil && MisterShellActive(s.CorePackage) &&
		s.CorePackage.PackageID == b.PackageID && s.CorePackage.Generation == b.Generation
}

func CoreOptionsRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "core settings request requires a valid setting and package generation", Phase: "request"}
}

func CoreOptionsIdentityError() *APIError {
	return &APIError{Code: CodeBusy, Message: "core settings require the current active MiSTer port generation", Phase: "admission"}
}
