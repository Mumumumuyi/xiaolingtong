package device

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"time"
)

// Recording writes the mirrored H.264 stream to an MP4 file without re-encoding.
type Recording struct {
	Path    string
	Started time.Time
	ended   time.Time // set before done is closed

	f       *os.File
	w       *bufio.Writer
	cancel  context.CancelFunc
	done    chan struct{}
	off     int64
	config  []byte
	width   uint32
	height  uint32
	samples []sample
	err     error
}

type sample struct {
	off  int64
	size uint32
	pts  uint64
	key  bool
}

var recMu sync.Mutex
var recordings = map[string]*Recording{}

// StartRecording records the phone's screen until StopRecording.
func (d *Device) StartRecording(ctx context.Context, path string) (*Recording, error) {
	recMu.Lock()
	defer recMu.Unlock()
	if r := recordings[d.ID]; r != nil && !r.finished() {
		return nil, Errf("already_recording", "已经在录屏：%s", r.Path)
	}
	sub, err := d.Subscribe(ctx, nil)
	if err != nil {
		return nil, err
	}
	f, err := os.Create(path)
	if err != nil {
		sub.Close()
		return nil, err
	}
	rctx, cancel := context.WithCancel(d.ctx)
	r := &Recording{Path: path, Started: time.Now(), f: f, w: bufio.NewWriterSize(f, 1<<20), cancel: cancel, done: make(chan struct{})}
	r.put([]byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomavc1"))
	r.put([]byte("\x00\x00\x00\x01mdat\x00\x00\x00\x00\x00\x00\x00\x00")) // 64-bit size, patched at the end
	recordings[d.ID] = r
	go func() {
		r.run(rctx, sub)
		d.changed()
	}()
	return r, nil
}

// Recording returns the phone's active recording, or nil.
func (d *Device) Recording() *Recording {
	recMu.Lock()
	defer recMu.Unlock()
	if r := recordings[d.ID]; r != nil && !r.finished() {
		return r
	}
	return nil
}

func (r *Recording) finished() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// StopRecording finishes the file and returns the recording and its duration. A recording that ended by itself,
// because the phone was disconnected, is returned as well.
func (d *Device) StopRecording() (*Recording, time.Duration, error) {
	recMu.Lock()
	r := recordings[d.ID]
	delete(recordings, d.ID)
	recMu.Unlock()
	if r == nil {
		return nil, 0, Errf("not_recording", "当前没有在录屏")
	}
	r.cancel()
	<-r.done
	return r, r.ended.Sub(r.Started), r.err
}

func (r *Recording) put(b []byte) {
	n, err := r.w.Write(b)
	r.off += int64(n)
	if r.err == nil {
		r.err = err
	}
}

func (r *Recording) run(ctx context.Context, sub *Sub) {
	defer close(r.done)
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			r.finish()
			return
		case p, ok := <-sub.C:
			if !ok {
				r.finish()
				return
			}
			switch p.Kind {
			case KindSize:
				if r.width == 0 {
					r.width, r.height = binary.BigEndian.Uint32(p.Data), binary.BigEndian.Uint32(p.Data[4:])
				}
			case KindConfig:
				if r.config == nil {
					r.config = p.Data
				}
			case KindKey, KindDelta:
				s := sample{off: r.off, pts: p.PTS, key: p.Kind == KindKey}
				if s.key && r.config != nil && len(r.samples) > 0 {
					// Parameter sets may change after a rotation; carrying them in band keeps players working.
					r.nals(sub.s.currentConfig())
				}
				r.nals(p.Data)
				s.size = uint32(r.off - s.off)
				r.samples = append(r.samples, s)
			}
		}
	}
}

func (s *Session) currentConfig() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

// nals converts Annex B start codes to the length prefixes MP4 uses.
func (r *Recording) nals(b []byte) {
	for _, n := range splitNALs(b) {
		r.put(binary.BigEndian.AppendUint32(nil, uint32(len(n))))
		r.put(n)
	}
}

func splitNALs(b []byte) [][]byte {
	var out [][]byte
	start := -1
	for i := 0; i+2 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			if start >= 0 {
				out = append(out, bytes.TrimRight(b[start:i], "\x00"))
			}
			start = i + 3
			i += 2
		}
	}
	if start >= 0 {
		out = append(out, b[start:])
	}
	return out
}

func (r *Recording) finish() {
	defer r.f.Close()
	r.ended = time.Now()
	if len(r.samples) == 0 || r.config == nil {
		r.err = Errf("empty_recording", "没有录到画面")
		return
	}
	mdat := r.off - 24
	r.put(r.moov(r.ended.Sub(r.Started)))
	if err := r.w.Flush(); r.err == nil {
		r.err = err
	}
	if _, err := r.f.WriteAt(binary.BigEndian.AppendUint64(nil, uint64(mdat)), 24+8); r.err == nil {
		r.err = err
	}
}

func box(name string, parts ...[]byte) []byte {
	n := 8
	for _, p := range parts {
		n += len(p)
	}
	b := binary.BigEndian.AppendUint32(make([]byte, 0, n), uint32(n))
	b = append(b, name...)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func u32s(v ...uint32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return b
}

func (r *Recording) moov(wall time.Duration) []byte {
	const scale = 10000 // 0.1 ms steps; durations fit 32 bits for almost five days
	ticks := func(us uint64) uint32 { return uint32(us * scale / 1_000_000) }
	first := r.samples[0].pts
	last := r.samples[len(r.samples)-1].pts
	// The phone only sends frames when something changes: hold the last one until the recording stopped.
	tail := uint32(scale / 30)
	if w := uint64(wall.Microseconds()); w > last-first {
		tail = max(ticks(w-(last-first)), 1)
	}
	n := uint32(len(r.samples))
	stts, stsz := u32s(0, n), u32s(0, 0, n)
	co64, stss := u32s(0, n), []byte{}
	var total, keys uint32
	for i, s := range r.samples {
		dur := tail
		if i+1 < len(r.samples) {
			dur = ticks(r.samples[i+1].pts-first) - ticks(s.pts-first)
		}
		total += dur
		stts = append(stts, u32s(1, dur)...)
		stsz = append(stsz, u32s(s.size)...)
		co64 = binary.BigEndian.AppendUint64(co64, uint64(s.off))
		if s.key {
			keys++
			stss = append(stss, u32s(uint32(i+1))...)
		}
	}
	var sps, pps []byte
	for _, nal := range splitNALs(r.config) {
		switch nal[0] & 0x1f {
		case 7:
			sps = nal
		case 8:
			pps = nal
		}
	}
	avcC := []byte{1, 0, 0, 0, 0xff, 0xe1}
	if len(sps) > 3 {
		copy(avcC[1:], sps[1:4])
	}
	avcC = append(binary.BigEndian.AppendUint16(avcC, uint16(len(sps))), sps...)
	avcC = append(binary.BigEndian.AppendUint16(append(avcC, 1), uint16(len(pps))), pps...)

	avc1 := append(u32s(0, 1, 0, 0, 0, 0), binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, uint16(r.width)), uint16(r.height))...)
	avc1 = append(avc1, u32s(0x480000, 0x480000, 0)...)
	avc1 = append(avc1, 0, 1)
	avc1 = append(avc1, make([]byte, 32)...)
	avc1 = append(avc1, 0, 0x18, 0xff, 0xff)

	matrix := u32s(0x10000, 0, 0, 0, 0x10000, 0, 0, 0, 0x40000000)
	mvhd := append(u32s(0, 0, 0, scale, total, 0x10000, 0x1000000, 0, 0), matrix...)
	mvhd = append(mvhd, u32s(0, 0, 0, 0, 0, 0, 2)...)
	tkhd := append(u32s(3, 0, 0, 1, 0, total, 0, 0, 0, 0), matrix...)
	tkhd = append(tkhd, u32s(r.width<<16, r.height<<16)...)
	return box("moov",
		box("mvhd", mvhd),
		box("trak",
			box("tkhd", tkhd),
			box("mdia",
				box("mdhd", u32s(0, 0, 0, scale, total, 0x55c40000)),
				box("hdlr", u32s(0, 0), []byte("vide"), u32s(0, 0, 0), []byte("video\x00")),
				box("minf",
					box("vmhd", u32s(1, 0, 0)),
					box("dinf", box("dref", u32s(0, 1), box("url ", u32s(1)))),
					box("stbl",
						box("stsd", u32s(0, 1), box("avc1", avc1, box("avcC", avcC))),
						box("stts", stts),
						box("stss", u32s(0, keys), stss),
						box("stsc", u32s(0, 1, 1, 1, 1)),
						box("stsz", stsz),
						box("co64", co64))))))
}

// String describes the recording for messages.
func (r *Recording) String() string { return fmt.Sprintf("%s（%d 帧）", r.Path, len(r.samples)) }
