//go:build (!windows && !darwin && !linux) || (!amd64 && !arm64)

package preview

import "errors"

func launchHelper(document) (process, error) { return nil, ErrUnavailable }
func Supported() bool                        { return false }
func Availability() error                    { return errors.New("artifact preview unsupported on this platform") }
func RunHelper() int                         { return 1 }
