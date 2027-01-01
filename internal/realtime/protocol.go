package realtime

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// Wire protocol of the orbit.realtime.v1 subprotocol.
//
// Text frames are JSON objects with a "type". Binary frames carry a publish or
// a message with a binary payload:
//
//	[2 bytes: header length, big endian][JSON header][payload]
//
// The server never looks inside a payload.

// ErrInvalidMessage and ErrPayloadTooLarge are what DecodeClient fails with.
var (
	ErrInvalidMessage  = errors.New("invalid message")
	ErrPayloadTooLarge = errors.New("payload too large")
)

// Message types a client may send.
const (
	TypeAuth           = "auth"
	TypeJoin           = "join"
	TypeLeave          = "leave"
	TypePublish        = "publish"
	TypePresenceUpdate = "presence_update"
)

// TypeMessage is the type of a delivered publish.
const TypeMessage = "message"

const maxRefLen = 64

// Sender identifies who published a message. It is filled by the server from
// the authenticated connection, never from anything the client sent.
type Sender struct {
	ConnectionID string        `json:"connection_id"`
	SessionID    string        `json:"sid,omitempty"`
	UserID       string        `json:"user_id,omitempty"`
	Principal    PrincipalKind `json:"principal"`
}

// Target limits a publish to one connection or one login session.
type Target struct {
	ConnectionID string `json:"connection_id,omitempty"`
	SessionID    string `json:"sid,omitempty"`
}

// ClientMessage is one decoded frame from a client.
type ClientMessage struct {
	Type      string `json:"type"`
	Ref       string `json:"ref,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Token     string `json:"token,omitempty"`
	Subscribe bool   `json:"subscribe,omitempty"`
	// Presence is the initial state on join; State replaces it afterwards.
	Presence json.RawMessage `json:"presence,omitempty"`
	State    json.RawMessage `json:"state,omitempty"`
	To       *Target         `json:"to,omitempty"`
	Self     bool            `json:"self,omitempty"`
	Data     *string         `json:"data,omitempty"`

	// Payload is what a publish delivers, from Data or from the binary body.
	Payload []byte `json:"-"`
	Binary  bool   `json:"-"`
}

// Message types only the server sends, besides TypeMessage.
const (
	TypeAuthOK   = "auth_ok"
	TypeJoined   = "joined"
	TypeAck      = "ack"
	TypeError    = "error"
	TypePresence = "presence"
)

// Events of a TypePresence message.
const (
	PresenceJoin   = "join"
	PresenceLeave  = "leave"
	PresenceUpdate = "update"
)

// Codes of a TypeError message. The request failed; the connection stays open.
const (
	CodeInvalidMessage  = "invalid_message"
	CodePayloadTooLarge = "payload_too_large"
	CodeForbidden       = "forbidden"
	CodeNotJoined       = "not_joined"
	CodeQuotaExceeded   = "quota_exceeded"
	CodeTargetNotFound  = "target_not_found"
)

// Close codes. Clients decide from them whether to reconnect.
const (
	CloseFrameTooLarge   = 1009
	CloseRestart         = 1012
	CloseUnavailable     = 1013
	CloseUnauthenticated = 4001
	CloseAuthTimeout     = 4002
	CloseTokenExpired    = 4003
	CloseRevoked         = 4004
	CloseDisabled        = 4005
	CloseSlowConsumer    = 4008
	CloseQuotaExceeded   = 4009
)

// ServerMessage is every text frame the server sends except a delivery, which
// EncodeDelivery builds.
type ServerMessage struct {
	Type         string `json:"type"`
	Ref          string `json:"ref,omitempty"`
	Code         string `json:"code,omitempty"`
	Channel      string `json:"channel,omitempty"`
	ConnectionID string `json:"connection_id,omitempty"`
	// ExpiresAt is when the token expires, in Unix seconds.
	ExpiresAt int64 `json:"expires_at,omitempty"`
	// Presence is the snapshot of a joined message. A pointer, so an empty
	// snapshot is still sent.
	Presence *[]Member `json:"presence,omitempty"`
	Event    string    `json:"event,omitempty"`
	Member   *Member   `json:"member,omitempty"`
}

// DecodeClient parses one frame. maxPayload limits the publish payload; the
// transport must separately limit the size of the whole frame. State is only
// checked to be a JSON object; its size limit is ValidState's job.
func DecodeClient(isBinary bool, frame []byte, maxPayload int) (ClientMessage, error) {
	var (
		m    ClientMessage
		body []byte
	)
	header := frame
	if isBinary {
		if len(frame) < 2 {
			return m, ErrInvalidMessage
		}
		n := int(binary.BigEndian.Uint16(frame))
		if n > len(frame)-2 {
			return m, ErrInvalidMessage
		}
		header, body = frame[2:2+n], frame[2+n:]
	}
	// encoding/json would silently replace invalid UTF-8, altering the payload.
	if !utf8.Valid(header) || json.Unmarshal(header, &m) != nil {
		return ClientMessage{}, ErrInvalidMessage
	}

	if isBinary {
		if m.Type != TypePublish || m.Data != nil {
			return ClientMessage{}, ErrInvalidMessage
		}
		m.Payload, m.Binary = body, true
	} else if m.Data != nil {
		m.Payload = []byte(*m.Data)
	}
	if len(m.Payload) > maxPayload {
		return ClientMessage{}, ErrPayloadTooLarge
	}
	if err := m.validate(); err != nil {
		return ClientMessage{}, err
	}
	return m, nil
}

func (m *ClientMessage) validate() error {
	invalid := func(what string) error { return fmt.Errorf("%w: %s", ErrInvalidMessage, what) }
	if len(m.Ref) > maxRefLen {
		return invalid("ref")
	}
	if len(m.State) > 0 && !isObject(m.State) {
		return invalid("state")
	}
	if len(m.Presence) > 0 && !isObject(m.Presence) {
		return invalid("presence")
	}
	switch m.Type {
	case TypeAuth:
		if m.Token == "" {
			return invalid("token")
		}
		return nil
	case TypeJoin, TypeLeave:
	case TypePublish:
		if m.Data == nil && !m.Binary {
			return invalid("data")
		}
		if m.To != nil && (m.To.ConnectionID == "") == (m.To.SessionID == "") {
			return invalid("to")
		}
	case TypePresenceUpdate:
		if len(m.State) == 0 {
			return invalid("state")
		}
	default:
		return invalid("type")
	}
	if !ValidChannel(m.Channel) {
		return invalid("channel")
	}
	return nil
}

func isObject(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && json.Valid(raw)
}

type delivery struct {
	Type    string  `json:"type"`
	Channel string  `json:"channel"`
	From    Sender  `json:"from"`
	Data    *string `json:"data,omitempty"`
}

// encodeJSON encodes a frame without escaping <, > and &, which would make
// some payloads six times bigger.
func encodeJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// EncodeDelivery builds the frame a subscriber receives. A text publish stays
// a text frame and a binary one stays binary. The caller encodes once and
// writes the same bytes to every subscriber.
func EncodeDelivery(channel string, from Sender, payload []byte, isBinary bool) (bool, []byte, error) {
	d := delivery{Type: TypeMessage, Channel: channel, From: from}
	if !isBinary {
		text := string(payload)
		d.Data = &text
	}
	header, err := encodeJSON(d)
	if err != nil {
		return false, nil, fmt.Errorf("realtime: encode delivery: %w", err)
	}
	if !isBinary {
		return false, header, nil
	}
	if len(header) > 0xffff {
		return false, nil, errors.New("realtime: delivery header too large")
	}
	frame := binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(header)+len(payload)), uint16(len(header)))
	return true, append(append(frame, header...), payload...), nil
}
