package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"testing"
	"time"

	cs "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/keys"
	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/vcsec"
	"github.com/teslamotors/vehicle-command/pkg/vehicle"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestBLEFraming(t *testing.T) {
	l := newLink("test")
	defer l.Close()
	now := time.Now()
	for _, chunk := range [][]byte{{0}, {0, 3, 1}, {2, 3, 0, 1, 4}} {
		if !l.receive(chunk, now) {
			t.Fatal("rejected fragment")
		}
		now = now.Add(10 * time.Millisecond)
		if len(chunk) == 1 {
			now = now.Add(time.Second)
		} // discard incomplete header
	}
	if len(l.rx) != 2 || !bytes.Equal(<-l.rx, []byte{1, 2, 3}) || !bytes.Equal(<-l.rx, []byte{4}) {
		t.Fatal("incorrect reassembly")
	}
	if l.receive([]byte{4, 1}, now) {
		t.Fatal("oversized frame")
	}
}
func TestWriteRequiresAcknowledgement(t *testing.T) {
	l := newLink("test")
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- l.Send(ctx, []byte{4, 9}) }()
	select {
	case data := <-l.tx:
		if !bytes.Equal(data, []byte{0, 2, 4, 9}) {
			t.Fatal(data)
		}
	case <-ctx.Done():
		t.Fatal("no packet")
	}
	select {
	case <-result:
		t.Fatal("early success")
	default:
	}
	l.ack <- struct{}{}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	l.Close()
	if l.Send(ctx, []byte{1}) == nil {
		t.Fatal("write after close")
	}
}
func TestPairRequestsCardAndDoesNotGrantAccessOnWrite(t *testing.T) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := openSession("TEST1234567890123", key.Bytes())
	if s == nil {
		t.Fatal("could not open test session")
	}
	defer s.Close()
	s.jobs <- request{op: "pair"}
	select {
	case frame := <-s.tx:
		if len(frame) < 3 || int(binary.BigEndian.Uint16(frame)) != len(frame)-2 {
			t.Fatal("invalid pairing frame")
		}
		var envelope vcsec.ToVCSECMessage
		if err := proto.Unmarshal(frame[2:], &envelope); err != nil {
			t.Fatal(err)
		}
		msg := envelope.GetSignedMessage()
		if msg.GetSignatureType() != vcsec.SignatureType_SIGNATURE_TYPE_PRESENT_KEY {
			t.Fatal("card confirmation must be requested")
		}
		var payload vcsec.UnsignedMessage
		if err := proto.Unmarshal(msg.GetProtobufMessageAsBytes(), &payload); err != nil {
			t.Fatal(err)
		}
		op := payload.GetWhitelistOperation()
		add := op.GetAddKeyToWhitelistAndAddPermissions()
		if add.GetKeyRole() != keys.Role_ROLE_DRIVER || !bytes.Equal(add.GetKey().GetPublicKeyRaw(), key.PublicKey().Bytes()) {
			t.Fatal("unexpected key or role")
		}
		s.ack <- struct{}{}
	case <-time.After(2 * time.Second):
		t.Fatal("missing pair request")
	}
	select {
	case reply := <-s.results:
		if !reply.OK || reply.State != nil || s.verified {
			t.Fatal("write acknowledgement must not authorize a key")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing write acknowledgement")
	}
}

func TestRequiresFreshPark(t *testing.T) {
	now := time.Now()
	p := &cs.DriveState{ShiftState: &cs.ShiftState{Type: &cs.ShiftState_P{P: &cs.Void{}}}, Timestamp: timestamppb.New(now)}
	if !parked(p, now) || parked(p, now.Add(6*time.Second)) || parked(p, now.Add(-4*time.Second)) || parked(nil, now) {
		t.Fatal("invalid time handling")
	}
	p.OptionalSpeed = &cs.DriveState_Speed{Speed: 1}
	if parked(p, now) {
		t.Fatal("nonzero speed")
	}
	p.OptionalSpeed = nil
	p.Timestamp = nil
	if parked(p, now) {
		t.Fatal("missing time")
	}
	p.Timestamp = timestamppb.New(now)
	p.ShiftState = nil
	if parked(p, now) {
		t.Fatal("missing gear")
	}
	p.ShiftState = &cs.ShiftState{Type: &cs.ShiftState_D{D: &cs.Void{}}}
	if parked(p, now) {
		t.Fatal("drive")
	}
}
func TestControls(t *testing.T) {
	var v vehicle.Vehicle
	for _, r := range []request{{"startDrive", 0, 0}, {"amps", 4, 0}, {"limit", 101, 0}, {"schedule", 1440, 0}, {"heat", -1, 1}, {"vent", 2, 3}, {"heat", 0, 4}, {"temp", 44, 57}} {
		if resolve(&v, r) != nil {
			t.Fatalf("accepted %v", r)
		}
	}
	for _, r := range []request{{"flash", 0, 0}, {"amps", 16, 0}, {"limit", 90, 0}, {"schedule", 1439, 0}, {"heat", 6, 1}, {"vent", 0, 3}, {"temp", 44, 45}} {
		if resolve(&v, r) == nil {
			t.Fatalf("rejected %v", r)
		}
		var s session
		if s.execute(context.Background(), r).OK {
			t.Fatal("unauthorized request")
		}
	}
	c := &cs.ChargeState{OptionalChargeCurrentRequestMax: &cs.ChargeState_ChargeCurrentRequestMax{ChargeCurrentRequestMax: 16}}
	if withinChargeRange(c, request{"amps", 17, 0}) || !withinChargeRange(c, request{"amps", 16, 0}) || withinChargeRange(nil, request{"amps", 5, 0}) {
		t.Fatal("current range")
	}
}
func TestInstrumentReadings(t *testing.T) {
	stamp := time.UnixMilli(1777777777123)
	d := &cs.DriveState{
		Timestamp:                           timestamppb.New(stamp),
		OptionalSpeedFloat:                  &cs.DriveState_SpeedFloat{SpeedFloat: 50},
		OptionalSpeed:                       &cs.DriveState_Speed{Speed: 49},
		OptionalPower:                       &cs.DriveState_Power{Power: -12},
		OptionalOdometerInHundredthsOfAMile: &cs.DriveState_OdometerInHundredthsOfAMile{OdometerInHundredthsOfAMile: 10000},
		OptionalActiveRouteMilesToArrival:   &cs.DriveState_ActiveRouteMilesToArrival{ActiveRouteMilesToArrival: 10},
		OptionalActiveRouteMinutesToArrival: &cs.DriveState_ActiveRouteMinutesToArrival{ActiveRouteMinutesToArrival: 0},
	}
	s := readDrive(d)
	if *s.DriveMS != stamp.UnixMilli() || *s.Power != -12 || *s.Speed != 50*kmPerMile ||
		*s.Remaining != 10*kmPerMile || *s.Minutes != 0 || s.Arrival != nil || *s.Odometer != 100*kmPerMile {
		t.Fatal("unexpected instrument units, timestamp or presence")
	}
	s.merge(&cs.VehicleData{ChargeState: &cs.ChargeState{OptionalBatteryRange: &cs.ChargeState_BatteryRange{BatteryRange: 50}}})
	if *s.Range != 50*kmPerMile {
		t.Fatal("incorrect range conversion")
	}
	var unverified session
	if unverified.execute(context.Background(), request{op: "motion"}).OK {
		t.Fatal("read before verification")
	}
}

func TestTireState(t *testing.T) {
	now := time.UnixMilli(1760000000123)
	seen := timestamppb.New(now.Add(-time.Hour))
	var s snapshot
	s.merge(&cs.VehicleData{TirePressureState: &cs.TirePressureState{
		Timestamp:                  timestamppb.New(now),
		OptionalTpmsPressureFl:     &cs.TirePressureState_TpmsPressureFl{TpmsPressureFl: 2.51},
		OptionalTpmsPressureRr:     &cs.TirePressureState_TpmsPressureRr{TpmsPressureRr: 2.75},
		TpmsLastSeenPressureTimeRr: seen,
		OptionalTpmsSoftWarningFr:  &cs.TirePressureState_TpmsSoftWarningFr{TpmsSoftWarningFr: true},
		OptionalTpmsHardWarningRl:  &cs.TirePressureState_TpmsHardWarningRl{TpmsHardWarningRl: true},
	}})
	if s.Tires == nil || s.Tires[0].At != nil || *s.Tires[0].Bar != 2.51 || *s.Tires[3].At != seen.AsTime().UnixMilli() || *s.Tires[3].Bar != 2.75 {
		t.Fatal("tire pressure identity or timestamps")
	}
	if s.Tires[1].Bar != nil || !s.Tires[1].Warning || s.Tires[1].Hard || !s.Tires[2].Hard || !s.Tires[2].Warning || s.Tires[3].Warning {
		t.Fatal("a warning must not require a pressure value")
	}
}

func TestAbsentStateIsUnknown(t *testing.T) {
	s := readDrive(nil)
	s.merge(nil)
	if s.DriveMS != nil || s.Power != nil || s.Range != nil || s.Remaining != nil || s.Gear == "P" || s.Locked != nil || s.Speed != nil || s.Battery != nil || s.Port != nil || s.AC != nil {
		t.Fatal("missing state must not be inferred")
	}
}
