package adb

import "testing"

func TestParseDevices(t *testing.T) {
	in := "abc123def456       device product:demo model:Demo_Phone device:demo transport_id:7\n" +
		"192.168.1.7:5555       device product:demo model:Demo_Phone device:demo transport_id:2\n" +
		"adb-abc123def456-AbCdEf._adb-tls-connect._tcp device product:demo model:Demo_Phone transport_id:6\n" +
		"emulator-5554 offline transport_id:9\nabc unauthorized transport_id:10\n\n"
	got := parseDevices(in)
	want := []struct{ link, state, id string }{{"usb", "device", "7"}, {"wifi", "device", "2"}, {"wifi", "device", "6"},
		{"emulator", "offline", "9"}, {"usb", "unauthorized", "10"}}
	if len(got) != len(want) {
		t.Fatalf("got %d devices, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Link() != w.link || got[i].State != w.state || got[i].TransportID != w.id {
			t.Errorf("%d: got %+v (%s), want %+v", i, got[i], got[i].Link(), w)
		}
	}
}

func TestQuote(t *testing.T) {
	if got := Quote("a'b c"); got != `'a'\''b c'` {
		t.Fatal(got)
	}
}
