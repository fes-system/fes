package fogcast

import (
	"errors"
	"regexp"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// arcadeZipName is a zip file name fit to show: the MRA wrote it, so only
// plain names pass.
var arcadeZipName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,63}\.zip$`)

// missingArcadeZips refuses an arcade launch whose set zips are missing, in
// words the player gets to read: which zip to put where. It is nil for any
// other error, or when a name is not fit to show.
func missingArcadeZips(err error) error {
	var missing *catalog.ArcadeZipsMissingError
	if !errors.As(err, &missing) || len(missing.Zips) == 0 {
		return nil
	}
	for _, name := range missing.Zips {
		if !arcadeZipName.MatchString(name) {
			return nil
		}
	}
	zips := strings.Join(missing.Zips, " or ")
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true, Cause: err,
		Message: "this game needs its MAME zip " + zips + ": add it to Arcade on the games page"}
}
