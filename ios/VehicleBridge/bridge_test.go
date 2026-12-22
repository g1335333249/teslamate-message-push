package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	cs "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/carserver"
	"github.com/teslamotors/vehicle-command/pkg/vehicle"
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
func TestAbsentStateIsUnknown(t *testing.T) {
	s := readDrive(nil)
	s.merge(nil)
	if s.Gear == "P" || s.Locked != nil || s.Speed != nil || s.Battery != nil || s.Port != nil || s.AC != nil {
		t.Fatal("missing state must not be inferred")
	}
}
