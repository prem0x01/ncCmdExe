//go:build linux || freebsd || openbsd || netbsd

package stream

import (
	"io"
	"log"

	"github.com/jezek/xgb"
)

// The X11 library logs to the terminal by itself, two lines per frame when
// there is no Xauthority file. Real failures still come back as errors.
func init() { xgb.Logger = log.New(io.Discard, "", 0) }
