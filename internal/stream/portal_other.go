//go:build !linux

package stream

import (
	"context"
	"errors"
)

func newPortalSource(context.Context, CaptureOptions) (Source, error) {
	return nil, errors.New("not a Linux session")
}
