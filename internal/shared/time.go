package shared

import "time"

// HELPER WIB
func Wib() time.Time {
	loc := time.FixedZone("WIB", 7*3600)
	return time.Now().In(loc)
}
