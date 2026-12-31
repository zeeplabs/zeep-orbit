package realtime

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const maxTestPayload = 16

func binaryFrame(header string, payload []byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(header)))
	return append(append(b, header...), payload...)
}

func TestDecodeClientAccepts(t *testing.T) {
	for name, frame := range map[string]string{
		"auth":            `{"type":"auth","token":"jwt"}`,
		"join":            `{"type":"join","ref":"1","channel":"a:b","subscribe":true,"state":{"online":true}}`,
		"leave":           `{"type":"leave","ref":"2","channel":"a"}`,
		"publish":         `{"type":"publish","ref":"3","channel":"a","data":"hi"}`,
		"publish empty":   `{"type":"publish","channel":"a","data":""}`,
		"publish to sid":  `{"type":"publish","channel":"a","data":"x","to":{"sid":"s1"},"self":true}`,
		"presence_update": `{"type":"presence_update","channel":"a","state":{}}`,
		"unknown field":   `{"type":"leave","channel":"a","future":1}`,
	} {
		if _, err := DecodeClient(false, []byte(frame), maxTestPayload); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// RT-19: the payload arrives exactly as sent, text or binary.
func TestDecodeClientKeepsPayload(t *testing.T) {
	m, err := DecodeClient(false, []byte(`{"type":"publish","channel":"a","data":"<é&\n>"}`), maxTestPayload)
	if err != nil || string(m.Payload) != "<é&\n>" || m.Binary {
		t.Fatalf("text: %q binary=%v err=%v", m.Payload, m.Binary, err)
	}
	raw := []byte{0, 0xff, '{', 0}
	m, err = DecodeClient(true, binaryFrame(`{"type":"publish","channel":"a"}`, raw), maxTestPayload)
	if err != nil || !bytes.Equal(m.Payload, raw) || !m.Binary {
		t.Fatalf("binary: %v binary=%v err=%v", m.Payload, m.Binary, err)
	}
}

func TestDecodeClientRejects(t *testing.T) {
	long := strings.Repeat("x", maxTestPayload+1)
	for name, tc := range map[string]struct {
		binary bool
		frame  []byte
		want   error
	}{
		"not json":             {false, []byte(`hi`), ErrInvalidMessage},
		"unknown type":         {false, []byte(`{"type":"delete"}`), ErrInvalidMessage},
		"auth without token":   {false, []byte(`{"type":"auth"}`), ErrInvalidMessage},
		"join without channel": {false, []byte(`{"type":"join"}`), ErrInvalidMessage},
		"pattern as channel":   {false, []byte(`{"type":"join","channel":"user:*"}`), ErrInvalidMessage},
		"publish without data": {false, []byte(`{"type":"publish","channel":"a"}`), ErrInvalidMessage},
		"update without state": {false, []byte(`{"type":"presence_update","channel":"a"}`), ErrInvalidMessage},
		"state not an object":  {false, []byte(`{"type":"presence_update","channel":"a","state":[1]}`), ErrInvalidMessage},
		"empty target":         {false, []byte(`{"type":"publish","channel":"a","data":"x","to":{}}`), ErrInvalidMessage},
		"two targets":          {false, []byte(`{"type":"publish","channel":"a","data":"x","to":{"sid":"s","connection_id":"c"}}`), ErrInvalidMessage},
		"long ref":             {false, []byte(`{"type":"leave","channel":"a","ref":"` + strings.Repeat("r", 65) + `"}`), ErrInvalidMessage},
		"invalid utf-8":        {false, []byte("{\"type\":\"publish\",\"channel\":\"a\",\"data\":\"\xff\"}"), ErrInvalidMessage},
		"text too large":       {false, []byte(`{"type":"publish","channel":"a","data":"` + long + `"}`), ErrPayloadTooLarge},
		"binary too large":     {true, binaryFrame(`{"type":"publish","channel":"a"}`, []byte(long)), ErrPayloadTooLarge},
		"binary empty":         {true, nil, ErrInvalidMessage},
		"binary short header":  {true, []byte{0, 50, '{'}, ErrInvalidMessage},
		"binary not publish":   {true, binaryFrame(`{"type":"leave","channel":"a"}`, nil), ErrInvalidMessage},
		"binary with data too": {true, binaryFrame(`{"type":"publish","channel":"a","data":"x"}`, nil), ErrInvalidMessage},
	} {
		if _, err := DecodeClient(tc.binary, tc.frame, maxTestPayload); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// RT-22: the sender comes from the server's envelope.
func TestEncodeDelivery(t *testing.T) {
	from := Sender{ConnectionID: "c1", SessionID: "s1", UserID: "u1", Principal: PrincipalUser}

	isBinary, frame, err := EncodeDelivery("a", from, []byte("hi <b>"), false)
	if err != nil || isBinary {
		t.Fatalf("text: binary=%v err=%v", isBinary, err)
	}
	var m struct {
		Type, Channel, Data string
		From                map[string]string
	}
	if err := json.Unmarshal(frame, &m); err != nil {
		t.Fatalf("decode: %v (%s)", err, frame)
	}
	if m.Type != "message" || m.Channel != "a" || m.Data != "hi <b>" ||
		m.From["connection_id"] != "c1" || m.From["sid"] != "s1" || m.From["user_id"] != "u1" || m.From["principal"] != "user" {
		t.Fatalf("frame = %s", frame)
	}

	raw := []byte{0, 0xff}
	isBinary, frame, err = EncodeDelivery("a", from, raw, true)
	if err != nil || !isBinary || len(frame) < 2 {
		t.Fatalf("binary: binary=%v err=%v", isBinary, err)
	}
	n := int(binary.BigEndian.Uint16(frame))
	if !bytes.Equal(frame[2+n:], raw) || !strings.Contains(string(frame[2:2+n]), `"sid":"s1"`) || strings.Contains(string(frame[2:2+n]), `"data"`) {
		t.Fatalf("binary frame = %q", frame)
	}
}

func FuzzDecodeClientBinary(f *testing.F) {
	f.Add([]byte{0, 0})
	f.Add([]byte{0xff, 0xff, '{'})
	f.Add(binaryFrame(`{"type":"publish","channel":"a"}`, []byte("x")))
	f.Fuzz(func(t *testing.T, frame []byte) {
		m, err := DecodeClient(true, frame, maxTestPayload)
		if err == nil && (m.Type != TypePublish || len(m.Payload) > maxTestPayload) {
			t.Fatalf("accepted %+v", m)
		}
	})
}

// The initial state travels in "presence" on join (design, protocol v1).
func TestDecodeClientJoinPresence(t *testing.T) {
	m, err := DecodeClient(false, []byte(`{"type":"join","channel":"a","presence":{"n":1}}`), maxTestPayload)
	if err != nil || string(m.Presence) != `{"n":1}` {
		t.Fatalf("presence = %s, err %v", m.Presence, err)
	}
	if _, err := DecodeClient(false, []byte(`{"type":"join","channel":"a","presence":[1]}`), maxTestPayload); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("array presence: err = %v", err)
	}
}

func TestServerMessageShape(t *testing.T) {
	for want, m := range map[string]ServerMessage{
		`{"type":"auth_ok","connection_id":"c1","expires_at":100}`: {Type: TypeAuthOK, ConnectionID: "c1", ExpiresAt: 100},
		`{"type":"ack","ref":"1"}`:                                 {Type: TypeAck, Ref: "1"},
		`{"type":"error","ref":"2","code":"forbidden"}`:            {Type: TypeError, Ref: "2", Code: CodeForbidden},
		// A joiner alone in a channel still gets its snapshot.
		`{"type":"joined","ref":"3","channel":"a","presence":[]}`: {Type: TypeJoined, Ref: "3", Channel: "a", Presence: &[]Member{}},
		`{"type":"presence","channel":"a","event":"leave","member":{"connection_id":"c1","principal":"user"}}`: {
			Type: TypePresence, Channel: "a", Event: PresenceLeave, Member: &Member{ConnectionID: "c1", Principal: PrincipalUser}},
	} {
		got, err := json.Marshal(m)
		if err != nil || string(got) != want {
			t.Errorf("got %s (err %v), want %s", got, err, want)
		}
	}
}
