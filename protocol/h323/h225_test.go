package h323

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/per"
)

// capture reads the TPKT payloads of testdata/openh323.txt: frame
// number and hex, from a capture of an OpenH323 call.
func capture(t testing.TB) map[string][]byte {
	f, err := os.Open("testdata/openh323.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m := map[string][]byte{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		num, h, _ := strings.Cut(sc.Text(), "\t")
		b, err := hex.DecodeString(h)
		if err != nil {
			t.Fatal(err)
		}
		m[num] = b
	}
	return m
}

// TestH225Capture decodes the call signals of a real call and encodes
// them again.
func TestH225Capture(t *testing.T) {
	frames := capture(t)
	for _, num := range []string{"4", "6", "8", "10"} {
		msg, err := q931.DecodeH225(frames[num][4:])
		if err != nil {
			t.Fatal(num, err)
		}
		uu := msg.Get(q931.IEUserUser)
		if len(uu) < 2 || uu[0] != 5 {
			t.Fatalf("frame %s: user-user %x", num, uu)
		}
		var ui UserInformation
		if err := per.Unmarshal(uu[1:], &ui); err != nil {
			t.Fatalf("frame %s: %v", num, err)
		}
		again, err := per.Marshal(&ui)
		if err != nil {
			t.Fatalf("frame %s: %v", num, err)
		}
		// The sender can send a longer bitmap of extension additions
		// than needed, so only the setup is the same octets. Decode
		// the new encoding and compare it with the first decode.
		if num == "4" && !bytes.Equal(again, uu[1:]) {
			t.Errorf("frame %s:\n got %x\nwant %x", num, again, uu[1:])
		}
		var ui2 UserInformation
		if err := per.Unmarshal(again, &ui2); err != nil {
			t.Fatalf("frame %s: %v", num, err)
		}
		if !reflect.DeepEqual(ui, ui2) {
			t.Errorf("frame %s: decode after encode:\n got %+v\nwant %+v", num, ui2, ui)
		}
	}
}

// TestH225Fields checks some decoded values of the capture.
func TestH225Fields(t *testing.T) {
	frames := capture(t)
	decodeUU := func(num string) UserInformation {
		msg, err := q931.DecodeH225(frames[num][4:])
		if err != nil {
			t.Fatal(err)
		}
		var ui UserInformation
		if err := per.Unmarshal(msg.Get(q931.IEUserUser)[1:], &ui); err != nil {
			t.Fatal(err)
		}
		return ui
	}
	setup := decodeUU("4").PDU.Body.Setup
	if setup == nil || *setup.SourceAddress[0].H323ID != "m.jemec" ||
		strings.TrimRight(string(setup.SourceInfo.Vendor.ProductID), "\x00") != "Callgen323 pogacsam" ||
		setup.DestCallSignalAddress.IP.Port != 1720 || hex.EncodeToString(setup.CallIdentifier.GUID) != "c0fef93ecd9ed6119ab2000476222017" {
		t.Errorf("setup: %+v", setup)
	}
	conn := decodeUU("10").PDU.Body.Connect
	if conn == nil || conn.H245Address == nil || conn.H245Address.IP.Port != 1232 {
		t.Errorf("connect: %+v", conn)
	}
}

// TestH245Capture decodes the H.245 messages of a real call and
// encodes them again.
func TestH245Capture(t *testing.T) {
	frames := capture(t)
	for _, num := range []string{"15", "17", "19", "20", "22", "24", "26", "28", "29", "31", "32"} {
		b := frames[num]
		for len(b) >= 4 {
			n := int(b[2])<<8 | int(b[3])
			pdu := b[4:n]
			b = b[n:]
			var c Control
			if err := per.Unmarshal(pdu, &c); err != nil {
				t.Errorf("frame %s: %v", num, err)
				continue
			}
			again, err := per.Marshal(&c)
			if err != nil {
				t.Errorf("frame %s: %v", num, err)
				continue
			}
			// Frame 19 has additions that the types do not keep,
			// and frame 32 has a longer bitmap of additions.
			if num != "19" && num != "32" && !bytes.Equal(again, pdu) {
				t.Errorf("frame %s:\n got %x\nwant %x", num, again, pdu)
			}
			var c2 Control
			if err := per.Unmarshal(again, &c2); err != nil || !reflect.DeepEqual(c, c2) {
				t.Errorf("frame %s: decode after encode: %v", num, err)
			}
		}
	}
}

// TestH245Fields checks some decoded values of the capture.
func TestH245Fields(t *testing.T) {
	frames := capture(t)
	var tcs, olc Control
	if err := per.Unmarshal(frames["19"][4:], &tcs); err != nil {
		t.Fatal(err)
	}
	set := tcs.Request.CapabilitySet
	if set == nil || len(set.CapabilityTable) == 0 || set.CapabilityTable[0].Capability.ReceiveAudio == nil {
		t.Fatalf("capability set: %+v", set)
	}
	if err := per.Unmarshal(frames["28"][4:], &olc); err != nil {
		t.Fatal(err)
	}
	open := olc.Request.OpenLogicalChannel
	if open == nil || open.Forward.DataType.Audio.G711Alaw64k == nil ||
		open.Forward.Multiplex.H2250.MediaControlChannel.Unicast.IP.Port != 5001 {
		t.Fatalf("open logical channel: %+v", open)
	}
}

// BenchmarkSetup measures the decode and encode of the setup of the
// capture.
func BenchmarkSetup(b *testing.B) {
	msg, err := q931.DecodeH225(capture(b)["4"][4:])
	if err != nil {
		b.Fatal(err)
	}
	uu := msg.Get(q931.IEUserUser)[1:]
	b.ReportAllocs()
	for b.Loop() {
		var ui UserInformation
		if err := per.Unmarshal(uu, &ui); err != nil {
			b.Fatal(err)
		}
		if _, err := per.Marshal(&ui); err != nil {
			b.Fatal(err)
		}
	}
}
