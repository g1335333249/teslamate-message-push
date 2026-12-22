package main

import (
	"context"
	"crypto/ecdh"
	"errors"
	"github.com/teslamotors/vehicle-command/pkg/protocol"
	cs "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/vcsec"
	"github.com/teslamotors/vehicle-command/pkg/vehicle"
	"regexp"
	"time"
)

type result struct {
	Note  string
	OK    bool
	State *snapshot
}
type snapshot struct {
	Tires                         *[4]tireSample
	DriveMS                       *int64
	Power                         *int32
	Range, Odometer               *float64
	Remaining, Minutes, Arrival   *float64
	Gear                          string
	Speed                         *float64
	Battery, Limit, Amps, MaxAmps *int32
	Charging                      string
	Locked, AC, Port              *bool
	Inside, Outside               *float32
	Open                          []string
}
type session struct {
	*link
	car      *vehicle.Vehicle
	public   *ecdh.PublicKey
	verified bool
	jobs     chan request
	results  chan result
}
type request struct {
	op   string
	a, b int
}

var vinPattern = regexp.MustCompile("^[A-HJ-NPR-Z0-9]{17}$")

func openSession(vin string, raw []byte) *session {
	if !vinPattern.MatchString(vin) {
		return nil
	}
	key, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil
	}
	l := newLink(vin)
	car, err := vehicle.NewVehicle(l, protocol.UnmarshalECDHPrivateKey(raw), nil)
	if err != nil {
		l.Close()
		return nil
	}
	s := &session{link: l, car: car, public: key.PublicKey(), jobs: make(chan request, 1), results: make(chan result, 1)}
	go s.work()
	return s
}
func (s *session) work() {
	if err := s.car.Connect(s.ctx); err != nil {
		s.Close()
		return
	}
	defer s.car.Disconnect()
	for {
		select {
		case <-s.ctx.Done():
			return
		case r := <-s.jobs:
			ctx, cancel := context.WithTimeout(s.ctx, 16*time.Second)
			res := s.execute(ctx, r)
			cancel()
			select {
			case s.results <- res:
			case <-s.ctx.Done():
				return
			}
		}
	}
}
func (s *session) execute(ctx context.Context, r request) result {
	switch r.op {
	case "pair":
		if s.verified {
			return result{Note: "当前钥匙已经验证"}
		}
		if err := s.car.SendAddKeyRequest(ctx, s.public, false, vcsec.KeyFormFactor_KEY_FORM_FACTOR_IOS_DEVICE); err != nil {
			return result{Note: "配对请求未确认，请重新连接"}
		}
		return result{OK: true, Note: "已发送申请。请立即把实体钥匙卡贴到中控台读卡区，无需等车机提示。刷卡后在车机上确认添加钥匙。"}
	case "verify":
		s.verified = false
		if err := s.car.StartSession(ctx, nil); err != nil {
			if errors.Is(err, protocol.ErrKeyNotPaired) {
				return result{Note: "车辆尚未授权这把钥匙，请在车内配对"}
			}
			return result{Note: "会话验证失败，请确认已配对、车机已唤醒并重新连接"}
		}
	case "read", "motion":
		if !s.verified {
			return result{Note: "请先验证钥匙"}
		}
	default:
		if !s.verified {
			return result{Note: "请先验证钥匙"}
		}
		return s.control(ctx, r)
	}
	data, err := s.car.GetState(ctx, vehicle.StateCategoryDrive)
	if err != nil || data.GetDriveState() == nil {
		return result{Note: "无法读取挡位，请唤醒车机并重新验证"}
	}
	s.verified = true
	state := readDrive(data.GetDriveState())
	// The foreground cluster interleaves drive-only requests with normal full reads.
	if r.op == "motion" {
		return result{OK: true, State: state}
	}
	for _, cat := range []vehicle.StateCategory{vehicle.StateCategoryCharge, vehicle.StateCategoryClosures, vehicle.StateCategoryClimate, vehicle.StateCategoryTirePressure} {
		if ctx.Err() != nil || s.ctx.Err() != nil {
			break
		}
		if d, err := s.car.GetState(ctx, cat); err == nil {
			state.merge(d)
		}
	}
	return result{OK: true, State: state}
}
func ptr[T any](v T) *T { return &v }

const kmPerMile = 1.609344

func readDrive(d *cs.DriveState) *snapshot {
	state := &snapshot{Gear: "—"}
	if stamp := d.GetTimestamp(); stamp.IsValid() {
		state.DriveMS = ptr(stamp.AsTime().UnixMilli())
	}
	if d.GetOptionalPower() != nil {
		state.Power = ptr(d.GetPower())
	}
	if d.GetOptionalOdometerInHundredthsOfAMile() != nil {
		state.Odometer = ptr(float64(d.GetOdometerInHundredthsOfAMile()) * kmPerMile / 100)
	}
	if d.GetOptionalActiveRouteMilesToArrival() != nil {
		state.Remaining = ptr(float64(d.GetActiveRouteMilesToArrival()) * kmPerMile)
	}
	if d.GetOptionalActiveRouteMinutesToArrival() != nil {
		state.Minutes = ptr(float64(d.GetActiveRouteMinutesToArrival()))
	}
	if d.GetOptionalActiveRouteEnergyAtArrival() != nil {
		state.Arrival = ptr(float64(d.GetActiveRouteEnergyAtArrival()))
	}
	g := d.GetShiftState()
	switch {
	case g.GetP() != nil:
		state.Gear = "P"
	case g.GetR() != nil:
		state.Gear = "R"
	case g.GetN() != nil:
		state.Gear = "N"
	case g.GetD() != nil:
		state.Gear = "D"
	}
	if d.GetOptionalSpeedFloat() != nil {
		state.Speed = ptr(float64(d.GetSpeedFloat()) * kmPerMile)
	} else if d.GetOptionalSpeed() != nil {
		state.Speed = ptr(float64(d.GetSpeed()) * kmPerMile)
	}
	return state
}
func (s *snapshot) merge(data *cs.VehicleData) {
	if tires := data.GetTirePressureState(); tires != nil {
		s.Tires = readTires(tires)
	}
	c := data.GetChargeState()
	if c.GetOptionalBatteryRange() != nil {
		s.Range = ptr(float64(c.GetBatteryRange()) * kmPerMile)
	}
	if c.GetOptionalBatteryLevel() != nil {
		s.Battery = ptr(c.GetBatteryLevel())
	}
	if c.GetOptionalChargeLimitSoc() != nil {
		s.Limit = ptr(c.GetChargeLimitSoc())
	}
	if c.GetOptionalChargeCurrentRequest() != nil {
		s.Amps = ptr(c.GetChargeCurrentRequest())
	}
	if c.GetOptionalChargeCurrentRequestMax() != nil {
		s.MaxAmps = ptr(c.GetChargeCurrentRequestMax())
	}
	if c.GetOptionalChargePortDoorOpen() != nil {
		s.Port = ptr(c.GetChargePortDoorOpen())
	}
	ch := c.GetChargingState()
	switch {
	case ch.GetCharging() != nil:
		s.Charging = "充电中"
	case ch.GetStarting() != nil:
		s.Charging = "准备中"
	case ch.GetDisconnected() != nil:
		s.Charging = "未连接"
	case ch.GetComplete() != nil:
		s.Charging = "已完成"
	case ch.GetStopped() != nil:
		s.Charging = "已停止"
	case ch.GetNoPower() != nil:
		s.Charging = "未供电"
	}
	a := data.GetClimateState()
	if a.GetOptionalIsClimateOn() != nil {
		s.AC = ptr(a.GetIsClimateOn())
	}
	if a.GetOptionalInsideTempCelsius() != nil {
		s.Inside = ptr(a.GetInsideTempCelsius())
	}
	if a.GetOptionalOutsideTempCelsius() != nil {
		s.Outside = ptr(a.GetOutsideTempCelsius())
	}
	d := data.GetClosuresState()
	if d.GetOptionalLocked() != nil {
		s.Locked = ptr(d.GetLocked())
	}
	for _, door := range []struct {
		name string
		open bool
	}{
		{"主驾门", d.GetDoorOpenDriverFront()}, {"副驾门", d.GetDoorOpenPassengerFront()},
		{"左后门", d.GetDoorOpenDriverRear()}, {"右后门", d.GetDoorOpenPassengerRear()},
		{"前备箱", d.GetDoorOpenTrunkFront()}, {"后备箱", d.GetDoorOpenTrunkRear()},
	} {
		if door.open {
			s.Open = append(s.Open, door.name)
		}
	}
}
