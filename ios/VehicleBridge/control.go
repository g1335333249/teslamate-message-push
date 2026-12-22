package main

import (
	"context"
	"github.com/teslamotors/vehicle-command/pkg/protocol"
	cs "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"github.com/teslamotors/vehicle-command/pkg/vehicle"
	"time"
)

type command func(context.Context) error

func parked(d *cs.DriveState, now time.Time) bool {
	stamp := d.GetTimestamp()
	if d.GetShiftState().GetP() == nil || d.GetSpeed() != 0 || d.GetSpeedFloat() != 0 || !stamp.IsValid() {
		return false
	}
	age := now.Sub(stamp.AsTime())
	return age >= -2*time.Second && age <= 5*time.Second
}

func (s *session) control(ctx context.Context, r request) result {
	cmd := resolve(s.car, r)
	if cmd == nil {
		return result{Note: "操作或参数不支持，未发送"}
	}
	if r.op == "amps" || r.op == "limit" {
		data, err := s.car.GetState(ctx, vehicle.StateCategoryCharge)
		if err != nil || !withinChargeRange(data.GetChargeState(), r) {
			return result{Note: "无法确认充电范围或超出车辆上限，未发送"}
		}
	}
	if r.op == "trunk" || r.op == "closeTrunk" || r.op == "frunk" {
		data, err := s.car.GetState(ctx, vehicle.StateCategoryClosures)
		doors := data.GetClosuresState()
		ready := doors.GetOptionalDoorOpenTrunkRear() != nil && doors.GetDoorOpenTrunkRear() == (r.op == "closeTrunk")
		if r.op == "frunk" {
			ready = doors.GetOptionalDoorOpenTrunkFront() != nil && !doors.GetDoorOpenTrunkFront()
		}
		if err != nil || !ready {
			return result{Note: "无法确认行李箱处于所需状态，未发送"}
		}
	}
	// Always read live drive state AFTER any other checks. Never use a cached
	// TeslaMate reading or infer Park from zero speed or an absent shift field.
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	data, err := s.car.GetState(check, vehicle.StateCategoryDrive)
	cancel()
	if err != nil || !parked(data.GetDriveState(), time.Now()) || ctx.Err() != nil {
		return result{Note: "未收到有效的近期 P 挡停车信息，未发送"}
	}
	// One application-level attempt. Limit the SDK's validity window too.
	action, done := context.WithTimeout(ctx, 4*time.Second)
	defer done()
	if err := cmd(action); err != nil {
		if action.Err() != nil || protocol.MayHaveSucceeded(err) {
			return result{Note: "结果未知，请检查车辆，未自动重发"}
		}
		return result{Note: "车辆未接受，请检查车型支持、权限和车辆状态"}
	}
	return result{OK: true, Note: "车辆已应答，请核对实际状态"}
}

func resolve(v *vehicle.Vehicle, r request) command {
	switch r.op {
	case "lock":
		return v.Lock
	case "unlock":
		return v.Unlock
	case "acOn":
		return v.ClimateOn
	case "acOff":
		return v.ClimateOff
	case "trunk":
		return v.OpenTrunk
	case "frunk":
		return v.OpenFrunk
	case "closeTrunk":
		return v.CloseTrunk
	case "flash":
		return v.FlashLights
	case "horn":
		return v.HonkHorn
	}
	return comfort(v, r)
}
