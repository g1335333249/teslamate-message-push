package main

import (
	"context"
	"time"

	cs "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"github.com/teslamotors/vehicle-command/pkg/vehicle"
)

func withinChargeRange(c *cs.ChargeState, r request) bool {
	switch r.op {
	case "amps":
		return r.a >= 5 && r.a <= int(c.GetChargeCurrentRequestMax())
	case "limit":
		return r.a >= int(c.GetChargeLimitSocMin()) && r.a <= int(c.GetChargeLimitSocMax())
	}
	return false
}

func comfort(v *vehicle.Vehicle, r request) command {
	switch r.op {
	case "charge":
		return v.ChargeStart
	case "stopCharge":
		return v.ChargeStop
	case "port":
		return v.OpenChargePort
	case "closePort":
		return v.CloseChargePort
	case "limit":
		if r.a >= 50 && r.a <= 100 {
			return func(ctx context.Context) error { return v.ChangeChargeLimit(ctx, int32(r.a)) }
		}
	case "amps":
		if r.a >= 5 && r.a <= 80 {
			return func(ctx context.Context) error { return v.SetChargingAmps(ctx, int32(r.a)) }
		}
	case "schedule", "cancelSchedule":
		if r.a >= 0 && r.a < 1440 {
			return func(ctx context.Context) error {
				return v.ScheduleCharging(ctx, r.op == "schedule", time.Duration(r.a)*time.Minute)
			}
		}
	case "temp":
		if r.a >= 30 && r.a <= 56 && r.b >= 30 && r.b <= 56 {
			return func(ctx context.Context) error { return v.ChangeClimateTemp(ctx, float32(r.a)/2, float32(r.b)/2) }
		}
	case "heat", "vent":
		seats := [...]vehicle.SeatPosition{vehicle.SeatFrontLeft, vehicle.SeatFrontRight, vehicle.SeatSecondRowLeft, vehicle.SeatSecondRowCenter, vehicle.SeatSecondRowRight, vehicle.SeatThirdRowLeft, vehicle.SeatThirdRowRight}
		if r.a < 0 || r.a >= len(seats) || r.b < 0 || r.b > 3 {
			return nil
		}
		seat, level := seats[r.a], vehicle.Level(r.b)
		if r.op == "heat" {
			return func(ctx context.Context) error {
				return v.SetSeatHeater(ctx, map[vehicle.SeatPosition]vehicle.Level{seat: level})
			}
		}
		if r.a < 2 {
			return func(ctx context.Context) error { return v.SetSeatCooler(ctx, level, seat) }
		}
	case "wheelOn", "wheelOff":
		return func(ctx context.Context) error { return v.SetSteeringWheelHeater(ctx, r.op == "wheelOn") }
	case "defrost", "stopDefrost":
		return func(ctx context.Context) error { return v.SetPreconditioningMax(ctx, r.op == "defrost", false) }
	}
	return nil
}
