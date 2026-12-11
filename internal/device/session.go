package device

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"xiaolingtong/internal/adb"
)

// scrcpyVersion must match assets/scrcpy-server: its protocol changes between releases.
const scrcpyVersion = "5.0.1"

// Packet kinds delivered to session subscribers.
const (
	KindConfig = 0 // H.264 SPS/PPS
	KindKey    = 1
	KindDelta  = 2
	KindSize   = 3 // payload: u32 width, u32 height
	KindAudio  = 4 // one Opus packet
)

// Packet is one piece of the mirrored stream.
type Packet struct {
	Kind byte
	PTS  uint64 // microseconds
	Data []byte
}

// Sub receives a session's packets. C is closed when the stream ends.
type Sub struct {
	C       chan Packet
	s       *Session
	waitKey bool
}

// Quality of the mirrored stream.
type Quality struct {
	MaxSize int
	FPS     int
	BitRate int
	Audio   bool
}

// Session is one running scrcpy server, shared by every viewer and recorder of the phone.
type Session struct {
	d       *Device
	Quality Quality
	conns   []net.Conn
	control net.Conn
	ctlMu   sync.Mutex
	log     tail

	mu     sync.Mutex
	subs   map[*Sub]bool
	config []byte
	size   []byte
	closed bool
	idle   *time.Timer

	clip chan string
}

// Subscribe joins the phone's stream, starting it when needed. A different quality restarts the stream;
// existing subscribers then see their channel close and are expected to subscribe again.
// A nil quality accepts whatever is running.
func (d *Device) Subscribe(ctx context.Context, q *Quality) (*Sub, error) {
	if q != nil && d.Recording() != nil {
		if s := d.Session(); s != nil { // a restart would cut the recording short
			return s.subscribe(), nil
		}
	}
	d.sessMu.Lock()
	defer d.sessMu.Unlock()
	if s := d.session; s != nil {
		if !s.isClosed() && (q == nil || *q == s.Quality) {
			return s.subscribe(), nil
		}
		s.Close()
	}
	if q == nil {
		q = &Quality{MaxSize: 1920, FPS: 60, BitRate: 8_000_000}
	}
	s, err := d.startSession(ctx, *q)
	if err != nil {
		return nil, err
	}
	d.session = s
	return s.subscribe(), nil
}

// Session returns the running session, or nil.
func (d *Device) Session() *Session {
	d.sessMu.Lock()
	defer d.sessMu.Unlock()
	if d.session != nil && !d.session.isClosed() {
		return d.session
	}
	return nil
}

func (d *Device) startSession(ctx context.Context, q Quality) (*Session, error) {
	t, err := d.Transport()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// scid is a 31-bit hexadecimal number; a private file name keeps other scrcpy users undisturbed.
	scid := "1" + randomHex(4)[1:]
	path, err := d.upload(ctx, t, "xlt-mirror-"+scid+".jar", scrcpyServer)
	if err != nil {
		return nil, err
	}
	args := []string{scrcpyVersion, "scid=" + scid, "log_level=info", "tunnel_forward=true", "send_dummy_byte=false",
		"send_device_meta=false", "video_codec=h264", "audio_codec=opus", "clipboard_autosync=false", "power_on=false",
		fmt.Sprintf("max_size=%d", q.MaxSize), fmt.Sprintf("max_fps=%d", q.FPS), fmt.Sprintf("video_bit_rate=%d", q.BitRate),
		fmt.Sprintf("audio=%t", q.Audio)}
	s := &Session{d: d, Quality: q, subs: map[*Sub]bool{}, clip: make(chan string, 1)}
	proc, err := adb.Open(d.ctx, t, "exec:CLASSPATH="+path+" exec app_process / com.genymobile.scrcpy.Server "+strings.Join(args, " ")+" 2>&1")
	if err != nil {
		return nil, err
	}
	s.conns = append(s.conns, proc)
	ended := make(chan struct{})
	go func() {
		io.Copy(&s.log, proc)
		close(ended)
		s.Close()
	}()
	n := 2
	if q.Audio {
		n = 3
	}
	var socks []net.Conn
	for len(socks) < n {
		c, err := adb.Open(ctx, t, "localabstract:scrcpy_"+scid)
		if err == nil {
			socks = append(socks, c)
			s.mu.Lock()
			s.conns = append(s.conns, c)
			s.mu.Unlock()
			continue
		}
		select {
		case <-ended:
			return nil, Errf("mirror_start_failed", "投屏启动失败：%s", s.log.String())
		case <-ctx.Done():
			s.Close()
			return nil, Errf("mirror_start_failed", "投屏启动超时：%s", s.log.String())
		case <-time.After(40 * time.Millisecond):
		}
	}
	s.control = socks[n-1]
	go s.readVideo(socks[0])
	if q.Audio {
		go s.readAudio(socks[1])
	}
	go s.readControl()
	return s, nil
}

func (s *Session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Close ends the stream for everyone.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for _, c := range s.conns {
		c.Close()
	}
	for sub := range s.subs {
		close(sub.C)
	}
	s.subs = nil
	if s.idle != nil {
		s.idle.Stop()
	}
}

func (s *Session) subscribe() *Sub {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := &Sub{C: make(chan Packet, 240), s: s, waitKey: true}
	if s.closed {
		close(sub.C)
		return sub
	}
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	s.subs[sub] = true
	if s.config != nil {
		// Joining a running stream: replay its header and ask for a fresh key frame.
		sub.C <- Packet{Kind: KindSize, Data: s.size}
		sub.C <- Packet{Kind: KindConfig, Data: s.config}
		go s.ResetVideo()
	}
	return sub
}

// Session returns the stream this subscription belongs to.
func (sub *Sub) Session() *Session { return sub.s }

// Close leaves the stream, which stops a few seconds after its last subscriber left.
func (sub *Sub) Close() {
	s := sub.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.subs[sub] {
		return
	}
	delete(s.subs, sub)
	close(sub.C)
	if len(s.subs) == 0 {
		s.idle = time.AfterFunc(3*time.Second, s.Close)
	}
}

func (s *Session) publish(p Packet) {
	reset := false
	s.mu.Lock()
	switch p.Kind {
	case KindConfig:
		s.config = p.Data
	case KindSize:
		s.size = p.Data
	}
	for sub := range s.subs {
		if sub.waitKey && p.Kind == KindDelta {
			continue
		}
		select {
		case sub.C <- p:
			if p.Kind == KindKey {
				sub.waitKey = false
			}
		default:
			// A viewer that cannot keep up skips to the next key frame instead of lagging further behind.
			if p.Kind != KindAudio && !sub.waitKey {
				sub.waitKey = true
				reset = true
			}
		}
	}
	s.mu.Unlock()
	if reset {
		go s.ResetVideo()
	}
}

func (s *Session) readVideo(c net.Conn) {
	defer s.Close()
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "h264" {
		return
	}
	h := make([]byte, 12)
	for {
		if _, err := io.ReadFull(c, h); err != nil {
			return
		}
		if h[0]&0x80 != 0 { // session packet: the video size changed
			s.publish(Packet{Kind: KindSize, Data: append([]byte(nil), h[4:12]...)})
			continue
		}
		pts := binary.BigEndian.Uint64(h)
		data := make([]byte, binary.BigEndian.Uint32(h[8:]))
		if _, err := io.ReadFull(c, data); err != nil {
			return
		}
		p := Packet{Kind: KindDelta, PTS: pts & (1<<61 - 1), Data: data}
		if pts&(1<<62) != 0 {
			p.Kind = KindConfig
		} else if pts&(1<<61) != 0 {
			p.Kind = KindKey
		}
		s.publish(p)
	}
}

func (s *Session) readAudio(c net.Conn) {
	b := make([]byte, 4)
	// The server sends 0 or 1 instead of a codec when audio capture is not possible; video goes on without it.
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "opus" {
		return
	}
	h := make([]byte, 12)
	for {
		if _, err := io.ReadFull(c, h); err != nil {
			return
		}
		pts := binary.BigEndian.Uint64(h)
		data := make([]byte, binary.BigEndian.Uint32(h[8:]))
		if _, err := io.ReadFull(c, data); err != nil {
			return
		}
		if pts&(1<<62) == 0 {
			s.publish(Packet{Kind: KindAudio, PTS: pts & (1<<61 - 1), Data: data})
		}
	}
}

// readControl handles messages from the phone; only clipboard contents matter here.
func (s *Session) readControl() {
	for {
		t := make([]byte, 1)
		if _, err := io.ReadFull(s.control, t); err != nil {
			return
		}
		switch t[0] {
		case 0:
			b, err := frame(s.control)
			if err != nil {
				return
			}
			select {
			case s.clip <- string(b):
			default:
			}
		case 1:
			io.CopyN(io.Discard, s.control, 8)
		case 2:
			h := make([]byte, 4)
			if _, err := io.ReadFull(s.control, h); err != nil {
				return
			}
			io.CopyN(io.Discard, s.control, int64(binary.BigEndian.Uint16(h[2:])))
		default:
			return
		}
	}
}

func (s *Session) write(b []byte) error {
	s.ctlMu.Lock()
	defer s.ctlMu.Unlock()
	s.control.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := s.control.Write(b)
	return err
}

// ResetVideo asks for a new key frame.
func (s *Session) ResetVideo() error { return s.write([]byte{17}) }

// Touch injects one pointer event. x and y are in video pixels, w and h the video size they refer to.
func (s *Session) Touch(action byte, id uint64, x, y, w, h int, pressure float64) error {
	b := []byte{2, action}
	b = binary.BigEndian.AppendUint64(b, id)
	b = appendPos(b, x, y, w, h)
	b = binary.BigEndian.AppendUint16(b, uint16(min(max(pressure, 0), 1)*0xffff))
	b = binary.BigEndian.AppendUint32(b, 0) // action button
	b = binary.BigEndian.AppendUint32(b, 0) // buttons
	return s.write(b)
}

// Scroll injects a mouse wheel event. One wheel notch is 1.
func (s *Session) Scroll(x, y, w, h int, dx, dy float64) error {
	fix := func(v float64) uint16 { return uint16(int16(min(max(v/16, -1), 1) * 0x7fff)) }
	b := appendPos([]byte{3}, x, y, w, h)
	b = binary.BigEndian.AppendUint16(b, fix(dx))
	b = binary.BigEndian.AppendUint16(b, fix(dy))
	b = binary.BigEndian.AppendUint32(b, 0)
	return s.write(b)
}

func appendPos(b []byte, x, y, w, h int) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(int32(x)))
	b = binary.BigEndian.AppendUint32(b, uint32(int32(y)))
	b = binary.BigEndian.AppendUint16(b, uint16(w))
	return binary.BigEndian.AppendUint16(b, uint16(h))
}

// Key injects a key event (action 0 is down, 1 is up).
func (s *Session) Key(action byte, code, repeat, meta int) error {
	b := []byte{0, action}
	b = binary.BigEndian.AppendUint32(b, uint32(code))
	b = binary.BigEndian.AppendUint32(b, uint32(repeat))
	return s.write(binary.BigEndian.AppendUint32(b, uint32(meta)))
}

// Copy triggers the phone's copy action (or cut) and returns the resulting clipboard text.
func (s *Session) Copy(cut bool) (string, error) {
	select {
	case <-s.clip:
	default:
	}
	key := byte(1)
	if cut {
		key = 2
	}
	if err := s.write([]byte{8, key}); err != nil {
		return "", err
	}
	select {
	case t := <-s.clip:
		return t, nil
	case <-time.After(2 * time.Second):
		return "", errors.New("手机没有返回剪贴板内容")
	}
}
