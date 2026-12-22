package main

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	"github.com/teslamotors/vehicle-command/pkg/connector"
)

// CoreBluetooth owns the peripheral. Match the framing and timing in Tesla's
// pkg/connector/ble without linking its desktop Bluetooth adapter into iOS.
const maxPacket = 1024

type link struct {
	vin    string
	ctx    context.Context
	cancel context.CancelFunc
	rx     chan []byte
	sendMu sync.Mutex
	tx     chan []byte
	ack    chan struct{}
	// Only the CoreBluetooth delegate queue calls receive.
	partial []byte
	last    time.Time
}

func newLink(vin string) *link {
	ctx, cancel := context.WithCancel(context.Background())
	return &link{vin: vin, ctx: ctx, cancel: cancel, rx: make(chan []byte, connector.BufferSize), tx: make(chan []byte, 1), ack: make(chan struct{}, 1)}
}
func (l *link) VIN() string                               { return l.vin }
func (l *link) Receive() <-chan []byte                    { return l.rx }
func (l *link) Close()                                    { l.cancel() }
func (l *link) PreferredAuthMethod() connector.AuthMethod { return connector.AuthMethodGCM }
func (l *link) AllowedLatency() time.Duration             { return 4 * time.Second }
func (l *link) RetryInterval() time.Duration              { return time.Second }
func (l *link) Send(ctx context.Context, msg []byte) error {
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	if len(msg) == 0 || len(msg) > maxPacket {
		return errors.New("invalid BLE length")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.ctx.Err(); err != nil {
		return err
	}
	frame := binary.BigEndian.AppendUint16(nil, uint16(len(msg)))
	l.tx <- append(frame, msg...)
	select {
	case <-l.ack:
		return nil
	case <-ctx.Done():
		l.Close()
		return ctx.Err() // no late writes on a new request
	case <-l.ctx.Done():
		return context.Canceled
	}
}
func (l *link) receive(chunk []byte, now time.Time) bool {
	if now.Sub(l.last) > time.Second {
		l.partial = nil
	}
	l.last = now
	l.partial = append(l.partial, chunk...)
	for len(l.partial) >= 2 {
		n := int(binary.BigEndian.Uint16(l.partial))
		if n < 1 || n > maxPacket {
			return false
		}
		if len(l.partial) < n+2 {
			break
		}
		select {
		case l.rx <- l.partial[2 : 2+n : 2+n]:
		default:
			return false
		}
		l.partial = l.partial[n+2:]
	}
	return true
}
