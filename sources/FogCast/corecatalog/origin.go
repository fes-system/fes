package corecatalog

import (
	"net/url"
	"strings"
)

// originOwners spells the projects FES takes cores from as they spell
// themselves. An owner that is not here shows as its repository URL has it, so
// a core from a new project is attributed without a change to this table.
var originOwners = map[string]string{
	"fes-system":   "FES",
	"mister-devel": "MiSTer",
	"jotego":       "JTCORES",
}

// OriginName is the project a core comes from, for the launcher to credit: FES
// for a native core, else the owner of the repository its source follows.
// upstreamRepo and sourceRepo are the entry's source URLs, empty when it has
// none. It is empty when the entry does not say.
func OriginName(origin CoreOrigin, upstreamRepo, sourceRepo string) string {
	switch origin {
	case OriginFESNative:
		return "FES"
	case OriginMiSTerRBF:
		return "MiSTer"
	}
	for _, repo := range []string{upstreamRepo, sourceRepo} {
		u, err := url.Parse(repo)
		if err != nil {
			continue
		}
		owner, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
		if name, ok := originOwners[strings.ToLower(owner)]; ok {
			return name
		}
		if owner != "" {
			return owner
		}
	}
	if origin == OriginCommunity {
		return "Community"
	}
	return ""
}

// OriginName is the project the core comes from (see the function).
func (c CoreV2) OriginName() string {
	if c.Source == nil {
		return OriginName(c.Origin, "", "")
	}
	return OriginName(c.Origin, c.Source.UpstreamRepo, c.Source.Repo)
}
