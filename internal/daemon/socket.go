package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"xiaolingtong/internal/device"
	"xiaolingtong/internal/ops"
	"xiaolingtong/web"
)

// message is what a window sends.
type message struct {
	T string `json:"t"`

	// mirror
	Device  string `json:"device"`
	MaxSize int    `json:"max_size"`
	FPS     int    `json:"fps"`
	BitRate int    `json:"bit_rate"`
	Audio   bool   `json:"audio"`
	Any     bool   `json:"any"` // accept the quality another window chose

	// touch, scroll
	Action   byte    `json:"a"`
	ID       uint64  `json:"id"`
	X        int     `json:"x"`
	Y        int     `json:"y"`
	W        int     `json:"w"`
	H        int     `json:"h"`
	Pressure float64 `json:"p"`
	DX       float64 `json:"dx"`
	DY       float64 `json:"dy"`

	// key, text
	Code   int  `json:"code"`
	Repeat int  `json:"repeat"`
	Meta   int  `json:"meta"`
	Cut    bool `json:"cut"`
}

// feed is the stream a window shows, and the phone it comes from.
type feed struct {
	sub    *device.Sub
	device string
}

// socket serves one window. Text frames carry JSON; binary frames carry the stream as
// kind (1 byte), timestamp in microseconds (8 bytes, big endian) and payload.
func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	out := make(chan []byte, 64) // JSON messages
	say := func(v any) {
		if b, err := json.Marshal(v); err == nil {
			select {
			case out <- b:
			case <-ctx.Done():
			}
		}
	}
	events, stop := s.App.Listen()
	defer stop()
	video := make(chan feed)
	go func() {
		defer cancel()
		write := func(t websocket.MessageType, b []byte) bool {
			wctx, done := context.WithTimeout(ctx, 10*time.Second)
			defer done()
			return c.Write(wctx, t, b) == nil
		}
		var sub *device.Sub
		var packets chan device.Packet
		defer func() {
			if sub != nil {
				sub.Close()
			}
		}()
		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()
		for {
			ok := true
			select {
			case <-ctx.Done():
				return
			case n := <-video:
				if sub != nil {
					sub.Close()
				}
				sub, packets = n.sub, nil
				if sub != nil {
					packets = sub.C
					// Tells the window whose frames follow; it ignores earlier ones.
					b, _ := json.Marshal(map[string]any{"type": "mirroring", "device": n.device})
					ok = write(websocket.MessageText, b)
				}
			case p, open := <-packets:
				if !open {
					packets = nil
					b, _ := json.Marshal(map[string]any{"type": "stream_ended"})
					ok = write(websocket.MessageText, b)
					break
				}
				b := make([]byte, 9, 9+len(p.Data))
				b[0] = p.Kind
				binary.BigEndian.PutUint64(b[1:], p.PTS)
				ok = write(websocket.MessageBinary, append(b, p.Data...))
			case b := <-out:
				ok = write(websocket.MessageText, b)
			case e := <-events:
				var v any = e
				if e.Type == "devices" {
					v = s.devices(ctx)
				}
				b, _ := json.Marshal(v)
				ok = write(websocket.MessageText, b)
			case <-ping.C:
				pctx, done := context.WithTimeout(ctx, 10*time.Second)
				ok = c.Ping(pctx) == nil
				done()
			}
			if !ok {
				return
			}
		}
	}()
	say(map[string]any{"type": "hello", "build": web.Build()})
	say(s.devices(ctx))
	say(map[string]any{"type": "history", "data": s.App.Recent()})

	var dev *device.Device
	var watching atomic.Pointer[device.Device]
	go func() { // a locked or sleeping phone streams black: the window explains why
		var last string
		for ctx.Err() == nil {
			if d := watching.Load(); d != nil && d.Online() {
				if st, err := d.State(ctx); err == nil {
					if now := fmt.Sprint(d.ID, st.Locked, st.Interactive); now != last {
						last = now
						say(map[string]any{"type": "phone", "device": d.ID, "locked": st.Locked, "awake": st.Interactive})
					}
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
	isWindow := false
	defer func() {
		if isWindow {
			s.windows.Add(-1)
		}
	}()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.T == "window" && !isWindow {
			isWindow = true
			s.windows.Add(1)
			continue
		}
		show := func(f feed) {
			select {
			case video <- f:
			case <-ctx.Done():
				if f.sub != nil {
					f.sub.Close()
				}
			}
		}
		if m.T == "mirror" {
			dev = nil // no input reaches the previous phone, even if the new one fails
			watching.Store(nil)
			show(feed{})
			d, err := s.App.Manager.Get(ctx, m.Device, "")
			var sub *device.Sub
			if err == nil {
				q := &device.Quality{MaxSize: m.MaxSize, FPS: m.FPS, BitRate: m.BitRate, Audio: m.Audio}
				if m.Any && d.Session() != nil {
					q = nil
				}
				sub, err = d.Subscribe(ctx, q)
			}
			if err != nil {
				say(map[string]any{"type": "mirror_error", "error": ops.AsError(err).Msg})
				continue
			}
			dev = d
			watching.Store(d)
			show(feed{sub, d.ID})
			continue
		}
		if m.T == "stop" {
			dev = nil
			watching.Store(nil)
			show(feed{})
			continue
		}
		if dev == nil {
			continue
		}
		ses := dev.Session()
		if ses == nil {
			continue
		}
		switch m.T {
		case "touch":
			err = ses.Touch(m.Action, m.ID, m.X, m.Y, m.W, m.H, m.Pressure)
		case "scroll":
			err = ses.Scroll(m.X, m.Y, m.W, m.H, m.DX, m.DY)
		case "key":
			err = ses.Key(m.Action, m.Code, m.Repeat, m.Meta)
		case "reset":
			err = ses.ResetVideo()
		case "copy":
			go func() {
				t, err := ses.Copy(m.Cut)
				if err != nil {
					say(map[string]any{"type": "toast", "data": err.Error()})
					return
				}
				say(map[string]any{"type": "clipboard", "data": t})
			}()
		}
		if err != nil {
			say(map[string]any{"type": "toast", "data": "操作没有送达手机：" + err.Error()})
		}
	}
}

func (s *Server) devices(ctx context.Context) map[string]any {
	return map[string]any{"type": "devices", "devices": s.App.Devices(ctx), "problems": s.App.Manager.Problems()}
}
