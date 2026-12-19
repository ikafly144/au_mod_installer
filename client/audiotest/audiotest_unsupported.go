//go:build !windows

package audiotest

import (
	"context"
	"errors"
)

var ErrUnsupported = errors.New("audio device testing is only supported on Windows")

type Tester struct{}

func NewTester() *Tester { return &Tester{} }

func (t *Tester) StartMicTest(inputDeviceID, outputDeviceID string, loopback bool, inputVolPct, outputVolPct float32, onLevel func(level01 float64, dBFS float64), onError func(error)) error {
	return ErrUnsupported
}

func (t *Tester) StopMicTest()                                 {}
func (t *Tester) IsMicTesting() bool                           { return false }
func (t *Tester) SetVolumes(inputVolPct, outputVolPct float32) {}
func (t *Tester) PlayTestTone(ctx context.Context, outputDeviceID string, outputVolPct float32) error {
	return ErrUnsupported
}
func (t *Tester) Close() {}
