//go:build !(linux && (amd64 || arm64))

package builder

import "errors"

var errLandlockUnsupported = errors.New("landlock is not supported on this platform")

// landlockABI reports that Landlock does not exist here: the offline steps
// only run on Linux (amd64, arm64). Other platforms are for development.
func landlockABI() (int, error) { return 0, errLandlockUnsupported }

func applyNoTCP() error { return errLandlockUnsupported }
