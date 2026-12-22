package main

import (
	"math"

	cs "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type tireSample struct {
	Bar     *float32 `json:"bar"`
	At      *int64   `json:"at"`
	Warning bool     `json:"warning"`
	Hard    bool     `json:"hard"`
}

// VCSEC/infotainment refreshes can repeat a wheel's old measurement. Only
// its own last-seen time describes when that pressure was actually sampled.
func readTires(t *cs.TirePressureState) *[4]tireSample {
	sample := func(bar float32, seen *timestamppb.Timestamp, soft, hard bool) tireSample {
		w := tireSample{Warning: soft || hard, Hard: hard}
		if bar > 0 && !math.IsInf(float64(bar), 0) {
			w.Bar = &bar
			if seen.IsValid() && seen.Seconds > 0 {
				w.At = ptr(seen.AsTime().UnixMilli())
			}
		}
		return w
	}
	return &[4]tireSample{
		sample(t.GetTpmsPressureFl(), t.GetTpmsLastSeenPressureTimeFl(), t.GetTpmsSoftWarningFl(), t.GetTpmsHardWarningFl()),
		sample(t.GetTpmsPressureFr(), t.GetTpmsLastSeenPressureTimeFr(), t.GetTpmsSoftWarningFr(), t.GetTpmsHardWarningFr()),
		sample(t.GetTpmsPressureRl(), t.GetTpmsLastSeenPressureTimeRl(), t.GetTpmsSoftWarningRl(), t.GetTpmsHardWarningRl()),
		sample(t.GetTpmsPressureRr(), t.GetTpmsLastSeenPressureTimeRr(), t.GetTpmsSoftWarningRr(), t.GetTpmsHardWarningRr()),
	}
}
