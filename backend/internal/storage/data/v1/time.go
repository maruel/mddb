// Encodes persisted timestamps as JSON seconds with millisecond precision.

// Package v1 defines version 1 of the server settings, resource quotas, and timestamp
// encoding that mddb persists.
package v1

import (
	"encoding/json/v2"
	"math"
	"reflect"
	"strconv"
	"time"

	"github.com/maruel/apisdkgen/apispec"
)

// Time is a JSON encoded unix timestamp in 1ms units.
type Time int64

// ToTime converts a time.Time to a storage.Time.
func ToTime(v time.Time) Time {
	return Time(v.UnixMilli())
}

// Now returns the current time as a storage.Time.
func Now() Time {
	return ToTime(time.Now())
}

// AsTime returns the time as UTC so its string value doesn't depend on the local time zone.
func (t *Time) AsTime() time.Time {
	return time.UnixMilli(int64(*t)).UTC()
}

// IsZero returns true if the time is zero.
func (t Time) IsZero() bool {
	return t == 0
}

// After reports whether the time instant t is after u.
func (t Time) After(u Time) bool {
	return t > u
}

// Before reports whether the time instant t is before u.
func (t Time) Before(u Time) bool {
	return t < u
}

// MarshalJSON encodes the time as seconds with exactly three decimals, so a
// rewritten timestamp keeps its width and an unchanged edit does not grow its
// file past a quota.
func (t Time) MarshalJSON() ([]byte, error) {
	sec, ms := int64(t)/1000, int64(t)%1000
	b := make([]byte, 0, 24)
	if ms < 0 {
		ms = -ms
		if sec == 0 {
			b = append(b, '-')
		}
	}
	b = strconv.AppendInt(b, sec, 10)
	return append(b, '.', byte('0'+ms/100), byte('0'+ms/10%10), byte('0'+ms%10)), nil
}

// UnmarshalJSON decodes a JSON number of seconds, rounded to milliseconds, and
// null as zero.
func (t *Time) UnmarshalJSON(b []byte) error {
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*t = Time(math.Round(f * 1000))
	return nil
}

// TimeSchema is the storage schema entry of Time: what UnmarshalJSON accepts.
//
// Immutable.
var TimeSchema = apispec.SpecialType{Type: reflect.TypeFor[Time](), JSONSchema: `{"type":["number","null"]}`}
