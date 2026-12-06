package shop

import (
	"time"

	"bfserver/internal/gme"
)

// The shop tests use Paris time: the server's time zone in them is Europe/Paris (TZ,
// intended deviation E44); day and week windows, dates of rejections and of native bundles
// follow it.
func init() {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		panic(err)
	}
	gme.LocalZone = func() *time.Location { return loc }
}
