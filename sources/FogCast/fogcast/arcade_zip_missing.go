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

// arcadeZipRefusal refuses an arcade launch whose set zips are missing or from
// another MAME version, in words the player gets to read: which zip to put
// where. It is nil for any other error, or when a name is not fit to show.
func arcadeZipRefusal(err error) error {
	var missing *catalog.ArcadeZipsMissingError
	var version *catalog.ArcadeZipVersionError
	var names []string
	switch {
	case errors.As(err, &missing):
		names = missing.Zips
	case errors.As(err, &version):
		names = version.Zips
	}
	if len(names) == 0 {
		return nil
	}
	for _, name := range names {
		if !arcadeZipName.MatchString(name) {
			return nil
		}
	}
	zips := strings.Join(names, " or ")
	message := "this game needs its MAME zip " + zips + ": add it to Arcade on the games page"
	if version != nil {
		message = zips + " is from a different MAME version: add the one from a current MAME set to Arcade on the games page"
	}
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true, Cause: err, Message: message}
}
