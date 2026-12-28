package corecatalog

import "testing"

func TestOriginNameCreditsTheUpstreamProject(t *testing.T) {
	for _, tc := range []struct {
		name             string
		origin           CoreOrigin
		upstream, source string
		want             string
	}{
		{"native", OriginFESNative, "", "", "FES"},
		{"native from a family repository", OriginFESNative, "", "https://github.com/fes-system/fes-spectrum", "FES"},
		{"MiSTer port", OriginMiSTerPort, "https://github.com/MiSTer-devel/NES_MiSTer", "https://github.com/fes-system/NES_MiSTer", "MiSTer"},
		{"Jotego port", OriginMiSTerPort, "https://github.com/jotego/jtcores", "https://github.com/fes-system/jtcores", "JTCORES"},
		{"FES core on the MiSTer shell", OriginMiSTerPort, "https://github.com/fes-system/fes-pce", "https://github.com/fes-system/fes-pce", "FES"},
		{"a project FES has not met", OriginMiSTerPort, "https://codeberg.org/SomeOne/core", "https://github.com/fes-system/core", "SomeOne"},
		{"port with no source", OriginMiSTerPort, "", "", ""},
		{"MiSTer's own binary", OriginMiSTerRBF, "", "", "MiSTer"},
		{"community with a source", OriginCommunity, "", "https://github.com/someone/core", "someone"},
		{"community without one", OriginCommunity, "", "", "Community"},
	} {
		if got := OriginName(tc.origin, tc.upstream, tc.source); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	core := CoreV2{Origin: OriginMiSTerPort}
	if got := core.OriginName(); got != "" {
		t.Errorf("core with no source: %q", got)
	}
	core.Source = &SourceV2{Repo: "https://github.com/fes-system/jtcores", UpstreamRepo: "https://github.com/jotego/jtcores"}
	if got := core.OriginName(); got != "JTCORES" {
		t.Errorf("core: %q", got)
	}
}
