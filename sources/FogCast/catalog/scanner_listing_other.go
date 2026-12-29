//go:build !unix

package catalog

import "os"

func plainListing(folder *os.File) (*os.File, error) { return folder, nil }
