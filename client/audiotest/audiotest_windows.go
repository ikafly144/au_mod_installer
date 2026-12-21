//go:build windows

package audiotest

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	coinitMultithreaded = 0x0
	rpcEChangedMode     = 0x80010106
	clsctxAll           = 0x17
	sOK                 = 0x0
	sFalse              = 0x1

	eRender         = 0
	eCapture        = 1
	eConsole        = 0
	eCommunications = 2

	audclntShareModeShared           = 0
	audclntStreamFlagsAutoConvertPCM = 0x80000000
	audclntStreamFlagsSrcDefaultQual = 0x08000000
	audclntBufferFlagsSilent         = 0x2
	audclntSBufferEmpty              = 0x08890001

	waveFormatPCM   = 1
	buffer100ns     = 1_000_000 // 100ms
	loopbackPrefill = SampleRate * 30 / 1000
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidMMDeviceEnumerator = windows.GUID{
		Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C,
		Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E},
	}
	iidIMMDeviceEnumerator = windows.GUID{
		Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35,
		Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6},
	}
	iidIAudioClient = windows.GUID{
		Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32,
		Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2},
	}
	iidIAudioCaptureClient = windows.GUID{
		Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0,
		Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17},
	}
	iidIAudioRenderClient = windows.GUID{
		Data1: 0xF294ACFC, Data2: 0x3146, Data3: 0x4483,
		Data4: [8]byte{0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2},
	}
)

type waveFormatEx struct {
	wFormatTag      uint16
	nChannels       uint16
	nSamplesPerSec  uint32
	nAvgBytesPerSec uint32
	nBlockAlign     uint16
	wBitsPerSample  uint16
	cbSize          uint16
}

func makePCM16Format(channels uint16) waveFormatEx {
	blockAlign := channels * 2
	return waveFormatEx{
		wFormatTag:      waveFormatPCM,
		nChannels:       channels,
		nSamplesPerSec:  SampleRate,
		nAvgBytesPerSec: SampleRate * uint32(blockAlign),
		nBlockAlign:     blockAlign,
		wBitsPerSample:  16,
		cbSize:          0,
	}
}

type comObject struct {
	vtbl *[32]uintptr
}

func comRelease(obj unsafe.Pointer) {
	if obj == nil {
		return
	}
	vtbl := (*comObject)(obj).vtbl
	_, _, _ = syscall.SyscallN(vtbl[2], uintptr(obj))
}

func hrFailed(hr uintptr) bool {
	return int32(hr) < 0
}

func hrError(op string, hr uintptr) error {
	return fmt.Errorf("%s failed: hr=0x%08x", op, uint32(hr))
}

func initCOMThread() (shouldUninit bool, err error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	switch uint32(hr) {
	case sOK, sFalse:
		return true, nil
	case rpcEChangedMode:
		return false, nil
	default:
		return false, hrError("CoInitializeEx", hr)
	}
}

func createDeviceEnumerator() (unsafe.Pointer, error) {
	var enum unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enum)),
	)
	if hrFailed(hr) || enum == nil {
		return nil, hrError("CoCreateInstance(MMDeviceEnumerator)", hr)
	}
	return enum, nil
}

func openWASAPIDevice(enum unsafe.Pointer, dataFlow uint32, deviceID string) (unsafe.Pointer, error) {
	vtbl := (*comObject)(enum).vtbl
	trimmed := strings.TrimSpace(deviceID)
	if trimmed != "" && !strings.EqualFold(trimmed, "default") {
		ptr, err := windows.UTF16PtrFromString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid audio device id %q: %w", trimmed, err)
		}
		var dev unsafe.Pointer
		hr, _, _ := syscall.SyscallN(vtbl[5], uintptr(enum), uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&dev)))
		if hrFailed(hr) || dev == nil {
			return nil, hrError("IMMDeviceEnumerator.GetDevice", hr)
		}
		return dev, nil
	}

	var dev unsafe.Pointer
	hr, _, _ := syscall.SyscallN(vtbl[4], uintptr(enum), uintptr(dataFlow), eCommunications, uintptr(unsafe.Pointer(&dev)))
	if !hrFailed(hr) && dev != nil {
		return dev, nil
	}
	hr, _, _ = syscall.SyscallN(vtbl[4], uintptr(enum), uintptr(dataFlow), eConsole, uintptr(unsafe.Pointer(&dev)))
	if hrFailed(hr) || dev == nil {
		return nil, hrError("IMMDeviceEnumerator.GetDefaultAudioEndpoint", hr)
	}
	return dev, nil
}

func activateAudioClient(dev unsafe.Pointer) (unsafe.Pointer, error) {
	vtbl := (*comObject)(dev).vtbl
	var client unsafe.Pointer
	hr, _, _ := syscall.SyscallN(
		vtbl[3],
		uintptr(dev),
		uintptr(unsafe.Pointer(&iidIAudioClient)),
		clsctxAll,
		0,
		uintptr(unsafe.Pointer(&client)),
	)
	if hrFailed(hr) || client == nil {
		return nil, hrError("IMMDevice.Activate(IAudioClient)", hr)
	}
	return client, nil
}

func initAudioClient(client unsafe.Pointer, channels uint16, serviceIID *windows.GUID) (service unsafe.Pointer, bufferFrames uint32, err error) {
	vtbl := (*comObject)(client).vtbl
	wfx := makePCM16Format(channels)
	flags := uint32(audclntStreamFlagsAutoConvertPCM | audclntStreamFlagsSrcDefaultQual)
	hr, _, _ := syscall.SyscallN(
		vtbl[3], // Initialize
		uintptr(client),
		audclntShareModeShared,
		uintptr(flags),
		buffer100ns,
		0,
		uintptr(unsafe.Pointer(&wfx)),
		0,
	)
	if hrFailed(hr) {
		return nil, 0, hrError("IAudioClient.Initialize", hr)
	}

	hr, _, _ = syscall.SyscallN(vtbl[4], uintptr(client), uintptr(unsafe.Pointer(&bufferFrames)))
	if hrFailed(hr) {
		return nil, 0, hrError("IAudioClient.GetBufferSize", hr)
	}

	hr, _, _ = syscall.SyscallN(vtbl[14], uintptr(client), uintptr(unsafe.Pointer(serviceIID)), uintptr(unsafe.Pointer(&service)))
	if hrFailed(hr) || service == nil {
		return nil, 0, hrError("IAudioClient.GetService", hr)
	}
	return service, bufferFrames, nil
}

func audioClientStart(client unsafe.Pointer) error {
	vtbl := (*comObject)(client).vtbl
	hr, _, _ := syscall.SyscallN(vtbl[10], uintptr(client))
	if hrFailed(hr) {
		return hrError("IAudioClient.Start", hr)
	}
	return nil
}

func audioClientStop(client unsafe.Pointer) {
	if client == nil {
		return
	}
	vtbl := (*comObject)(client).vtbl
	_, _, _ = syscall.SyscallN(vtbl[11], uintptr(client))
}

func audioClientCurrentPadding(client unsafe.Pointer) (uint32, error) {
	vtbl := (*comObject)(client).vtbl
	var padding uint32
	hr, _, _ := syscall.SyscallN(vtbl[6], uintptr(client), uintptr(unsafe.Pointer(&padding)))
	if hrFailed(hr) {
		return 0, hrError("IAudioClient.GetCurrentPadding", hr)
	}
	return padding, nil
}

// Tester runs shared-mode WASAPI microphone level metering, optional loopback playback,
// and short output test chimes on dedicated COM-initialized OS threads.
type Tester struct {
	mu           sync.Mutex
	toneOpMu     sync.Mutex
	micCancel    context.CancelFunc
	micDone      chan struct{}
	toneCancel   context.CancelFunc
	toneDone     chan struct{}
	inputVolBits atomic.Uint32
	outVolBits   atomic.Uint32
}

// NewTester constructs a Tester initialized at 100% input and output volume.
func NewTester() *Tester {
	t := &Tester{}
	t.SetVolumes(100, 100)
	return t
}

// SetVolumes updates preview input/output volume percentages ([0, 100] and [0, 200]) live.
func (t *Tester) SetVolumes(inputVolPct, outputVolPct float32) {
	if inputVolPct < 0 {
		inputVolPct = 0
	} else if inputVolPct > 100 {
		inputVolPct = 100
	}
	if outputVolPct < 0 {
		outputVolPct = 0
	} else if outputVolPct > 200 {
		outputVolPct = 200
	}
	t.inputVolBits.Store(math.Float32bits(inputVolPct / 100.0))
	t.outVolBits.Store(math.Float32bits(outputVolPct / 100.0))
}

// IsMicTesting reports whether the microphone test loop is currently running.
func (t *Tester) IsMicTesting() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.micCancel != nil
}

// StartMicTest stops any active mic test and starts capturing from inputDeviceID.
// When loopback is true, captured audio is played back to outputDeviceID through a ring buffer.
func (t *Tester) StartMicTest(
	inputDeviceID, outputDeviceID string,
	loopback bool,
	inputVolPct, outputVolPct float32,
	onLevel func(level01 float64, dBFS float64),
	onError func(error),
) error {
	t.StopMicTest()
	t.SetVolumes(inputVolPct, outputVolPct)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ready := make(chan error, 1)

	t.mu.Lock()
	t.micCancel = cancel
	t.micDone = done
	t.mu.Unlock()

	go func() {
		defer func() {
			close(done)
			t.mu.Lock()
			if t.micDone == done {
				t.micCancel = nil
				t.micDone = nil
			}
			t.mu.Unlock()
		}()

		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		shouldUninit, err := initCOMThread()
		if err != nil {
			ready <- err
			return
		}
		if shouldUninit {
			defer procCoUninitialize.Call()
		}

		enum, err := createDeviceEnumerator()
		if err != nil {
			ready <- err
			return
		}
		defer comRelease(enum)

		inDev, err := openWASAPIDevice(enum, eCapture, inputDeviceID)
		if err != nil {
			ready <- err
			return
		}
		defer comRelease(inDev)

		inClient, err := activateAudioClient(inDev)
		if err != nil {
			ready <- err
			return
		}
		defer comRelease(inClient)

		captureSvc, _, err := initAudioClient(inClient, 1, &iidIAudioCaptureClient)
		if err != nil {
			ready <- err
			return
		}
		defer comRelease(captureSvc)

		var outDev, outClient, renderSvc unsafe.Pointer
		var renderBufFrames uint32
		var ring *pcmRingBuffer
		var prefilled bool
		if loopback {
			outDev, err = openWASAPIDevice(enum, eRender, outputDeviceID)
			if err != nil {
				ready <- err
				return
			}
			defer comRelease(outDev)

			outClient, err = activateAudioClient(outDev)
			if err != nil {
				ready <- err
				return
			}
			defer comRelease(outClient)

			renderSvc, renderBufFrames, err = initAudioClient(outClient, 2, &iidIAudioRenderClient)
			if err != nil {
				ready <- err
				return
			}
			defer comRelease(renderSvc)

			if err := audioClientStart(outClient); err != nil {
				ready <- err
				return
			}
			defer audioClientStop(outClient)
			ring = newPCMRingBuffer(SampleRate / 5)
		}

		if err := audioClientStart(inClient); err != nil {
			ready <- err
			return
		}
		defer audioClientStop(inClient)

		ready <- nil

		capVtbl := (*comObject)(captureSvc).vtbl
		var renVtbl *[32]uintptr
		if renderSvc != nil {
			renVtbl = (*comObject)(renderSvc).vtbl
		}

		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()

		var meterBuf []int16
		lastMeter := time.Now()
		monoScratch := make([]int16, 4096)

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			inGain := math.Float32frombits(t.inputVolBits.Load())
			outGain := math.Float32frombits(t.outVolBits.Load())

			// Drain all queued capture packets.
			for {
				var packetFrames uint32
				hr, _, _ := syscall.SyscallN(capVtbl[5], uintptr(captureSvc), uintptr(unsafe.Pointer(&packetFrames)))
				if hrFailed(hr) {
					if onError != nil {
						onError(hrError("IAudioCaptureClient.GetNextPacketSize", hr))
					}
					return
				}
				if packetFrames == 0 {
					break
				}

				var dataPtr *byte
				var numFrames uint32
				var flags uint32
				var devPos, qpcPos uint64
				hr, _, _ = syscall.SyscallN(
					capVtbl[3],
					uintptr(captureSvc),
					uintptr(unsafe.Pointer(&dataPtr)),
					uintptr(unsafe.Pointer(&numFrames)),
					uintptr(unsafe.Pointer(&flags)),
					uintptr(unsafe.Pointer(&devPos)),
					uintptr(unsafe.Pointer(&qpcPos)),
				)
				if hrFailed(hr) {
					if onError != nil {
						onError(hrError("IAudioCaptureClient.GetBuffer", hr))
					}
					return
				}
				if uint32(hr) == audclntSBufferEmpty || numFrames == 0 {
					break
				}

				if flags&audclntBufferFlagsSilent != 0 || dataPtr == nil {
					if cap(monoScratch) < int(numFrames) {
						monoScratch = make([]int16, numFrames)
					}
					sil := monoScratch[:numFrames]
					clear(sil)
					meterBuf = append(meterBuf, sil...)
					if ring != nil {
						ring.Write(sil)
					}
				} else {
					samples := unsafe.Slice((*int16)(unsafe.Pointer(dataPtr)), int(numFrames))
					meterBuf = append(meterBuf, samples...)
					if ring != nil {
						if cap(monoScratch) < int(numFrames) {
							monoScratch = make([]int16, numFrames)
						}
						scaled := monoScratch[:numFrames]
						for i, s := range samples {
							scaled[i] = clampInt16(float64(s) * float64(inGain))
						}
						ring.Write(scaled)
					}
				}

				_, _, _ = syscall.SyscallN(capVtbl[4], uintptr(captureSvc), uintptr(numFrames))
			}

			// Emit throttled RMS/dBFS level (~25Hz).
			if onLevel != nil && time.Since(lastMeter) >= 40*time.Millisecond {
				lvl, db := ComputePCM16Level(meterBuf, inGain)
				meterBuf = meterBuf[:0]
				lastMeter = time.Now()
				onLevel(lvl, db)
			}

			// Feed loopback audio into render client.
			if ring != nil && outClient != nil && renderSvc != nil {
				if !prefilled {
					if ring.Len() < loopbackPrefill {
						continue
					}
					prefilled = true
				}
				padding, err := audioClientCurrentPadding(outClient)
				if err != nil {
					if onError != nil {
						onError(err)
					}
					return
				}
				if padding >= renderBufFrames {
					continue
				}
				avail := renderBufFrames - padding
				if avail == 0 {
					continue
				}
				var dstPtr *byte
				hr, _, _ := syscall.SyscallN(renVtbl[3], uintptr(renderSvc), uintptr(avail), uintptr(unsafe.Pointer(&dstPtr)))
				if hrFailed(hr) {
					if onError != nil {
						onError(hrError("IAudioRenderClient.GetBuffer", hr))
					}
					return
				}
				if dstPtr == nil {
					continue
				}
				if cap(monoScratch) < int(avail) {
					monoScratch = make([]int16, avail)
				}
				buf := monoScratch[:avail]
				readN := ring.Read(buf)
				if readN < int(avail) {
					clear(buf[readN:])
				}

				dst := unsafe.Slice((*int16)(unsafe.Pointer(dstPtr)), int(avail)*2)
				g := float64(outGain)
				for i, s := range buf {
					v := clampInt16(float64(s) * g)
					dst[i*2] = v
					dst[i*2+1] = v
				}
				hr, _, _ = syscall.SyscallN(renVtbl[4], uintptr(renderSvc), uintptr(avail), 0)
				if hrFailed(hr) {
					if onError != nil {
						onError(hrError("IAudioRenderClient.ReleaseBuffer", hr))
					}
					return
				}
			}
		}
	}()

	if err := <-ready; err != nil {
		cancel()
		<-done
		return err
	}
	return nil
}

// StopMicTest stops the active microphone test and waits for the audio thread to exit.
func (t *Tester) StopMicTest() {
	t.mu.Lock()
	cancel := t.micCancel
	done := t.micDone
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// PlayTestTone plays a gentle stereo chime through outputDeviceID and waits until playback
// finishes, ctx is cancelled, or a device error occurs.
// Any previously playing test tone is cancelled first.
func (t *Tester) PlayTestTone(ctx context.Context, outputDeviceID string, outputVolPct float32) error {
	if ctx == nil {
		ctx = context.Background()
	}
	t.toneOpMu.Lock()
	if err := ctx.Err(); err != nil {
		t.toneOpMu.Unlock()
		return err
	}
	t.stopTestTone()
	if err := ctx.Err(); err != nil {
		t.toneOpMu.Unlock()
		return err
	}

	volScale := outputVolPct / 100.0
	pcm := GenerateTestChimePCM16(SampleRate, volScale)
	totalFrames := len(pcm) / 2
	if totalFrames == 0 {
		t.toneOpMu.Unlock()
		return nil
	}

	playCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	resultCh := make(chan error, 1)

	t.mu.Lock()
	t.toneCancel = cancel
	t.toneDone = done
	t.mu.Unlock()
	t.toneOpMu.Unlock()

	go func() {
		var playErr error
		defer func() {
			resultCh <- playErr
			close(done)
			t.mu.Lock()
			if t.toneDone == done {
				t.toneCancel = nil
				t.toneDone = nil
			}
			t.mu.Unlock()
		}()

		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		shouldUninit, err := initCOMThread()
		if err != nil {
			playErr = err
			return
		}
		if shouldUninit {
			defer procCoUninitialize.Call()
		}

		enum, err := createDeviceEnumerator()
		if err != nil {
			playErr = err
			return
		}
		defer comRelease(enum)

		outDev, err := openWASAPIDevice(enum, eRender, outputDeviceID)
		if err != nil {
			playErr = err
			return
		}
		defer comRelease(outDev)

		outClient, err := activateAudioClient(outDev)
		if err != nil {
			playErr = err
			return
		}
		defer comRelease(outClient)

		renderSvc, bufFrames, err := initAudioClient(outClient, 2, &iidIAudioRenderClient)
		if err != nil {
			playErr = err
			return
		}
		defer comRelease(renderSvc)

		if err := audioClientStart(outClient); err != nil {
			playErr = err
			return
		}
		defer audioClientStop(outClient)

		renVtbl := (*comObject)(renderSvc).vtbl
		cursor := 0
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()

		for cursor < totalFrames {
			select {
			case <-playCtx.Done():
				playErr = playCtx.Err()
				return
			case <-ticker.C:
			}
			padding, err := audioClientCurrentPadding(outClient)
			if err != nil {
				playErr = err
				return
			}
			if padding >= bufFrames {
				continue
			}
			avail := int(bufFrames - padding)
			rem := totalFrames - cursor
			writeFrames := min(avail, rem)
			if writeFrames <= 0 {
				continue
			}
			var dstPtr *byte
			hr, _, _ := syscall.SyscallN(renVtbl[3], uintptr(renderSvc), uintptr(writeFrames), uintptr(unsafe.Pointer(&dstPtr)))
			if hrFailed(hr) {
				playErr = hrError("IAudioRenderClient.GetBuffer", hr)
				return
			}
			if dstPtr == nil {
				continue
			}
			dst := unsafe.Slice((*int16)(unsafe.Pointer(dstPtr)), writeFrames*2)
			copy(dst, pcm[cursor*2:(cursor+writeFrames)*2])
			cursor += writeFrames
			hr, _, _ = syscall.SyscallN(renVtbl[4], uintptr(renderSvc), uintptr(writeFrames), 0)
			if hrFailed(hr) {
				playErr = hrError("IAudioRenderClient.ReleaseBuffer", hr)
				return
			}
		}

		// Wait until buffered audio finishes playing.
		for {
			select {
			case <-playCtx.Done():
				playErr = playCtx.Err()
				return
			case <-ticker.C:
			}
			padding, err := audioClientCurrentPadding(outClient)
			if err != nil {
				playErr = err
				return
			}
			if padding == 0 {
				return
			}
		}
	}()

	err := <-resultCh
	cancel()
	<-done
	return err
}

func (t *Tester) stopTestTone() {
	t.mu.Lock()
	cancel := t.toneCancel
	done := t.toneDone
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Close stops both microphone testing and any active output test chime.
func (t *Tester) Close() {
	t.StopMicTest()
	t.stopTestTone()
}
