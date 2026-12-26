package upstream

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

// maxEventStreamFrame bounds one AWS EventStream message (Bedrock chunks are small).
const maxEventStreamFrame = 16 << 20

// eventStreamToSSE converts a Bedrock invoke-with-response-stream body
// (application/vnd.amazon.eventstream) into Anthropic SSE: each "chunk"
// event carries {"bytes": base64(<Claude stream event JSON>)}.
func eventStreamToSSE(body io.ReadCloser) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer body.Close()
		pw.CloseWithError(decodeEventStream(body, func(headers map[string]string, payload []byte) error {
			out, err := eventToSSE(headers, payload)
			if err != nil || len(out) == 0 {
				return err
			}
			_, err = pw.Write(out)
			return err
		}))
	}()
	return pr
}

func eventToSSE(headers map[string]string, payload []byte) ([]byte, error) {
	switch headers[":message-type"] {
	case "exception", "error":
		msg := string(payload)
		var v struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(payload, &v) == nil && v.Message != "" {
			msg = v.Message
		}
		kind := headers[":exception-type"]
		if kind == "" {
			kind = headers[":error-code"]
		}
		b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": msg}})
		return []byte("event: error\ndata: " + string(b) + "\n\n"), nil
	}
	var chunk struct {
		Bytes string `json:"bytes"`
	}
	if err := json.Unmarshal(payload, &chunk); err != nil || chunk.Bytes == "" {
		return nil, nil
	}
	ev, err := base64.StdEncoding.DecodeString(chunk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("eventstream: bad base64 chunk: %w", err)
	}
	var t struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(ev, &t)
	out := ""
	if t.Type != "" {
		out = "event: " + t.Type + "\n"
	}
	return []byte(out + "data: " + string(ev) + "\n\n"), nil
}

// decodeEventStream parses AWS EventStream frames:
//
//	total_len(4) headers_len(4) prelude_crc(4) headers payload message_crc(4)
func decodeEventStream(r io.Reader, fn func(headers map[string]string, payload []byte) error) error {
	prelude := make([]byte, 12)
	for {
		if _, err := io.ReadFull(r, prelude); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		total := binary.BigEndian.Uint32(prelude[0:4])
		hlen := binary.BigEndian.Uint32(prelude[4:8])
		if crc32.ChecksumIEEE(prelude[:8]) != binary.BigEndian.Uint32(prelude[8:12]) {
			return errors.New("eventstream: prelude checksum mismatch")
		}
		if total < 16 || total > maxEventStreamFrame || hlen > total-16 {
			return fmt.Errorf("eventstream: bad frame length %d/%d", total, hlen)
		}
		rest := make([]byte, total-12)
		if _, err := io.ReadFull(r, rest); err != nil {
			return err
		}
		msgCRC := binary.BigEndian.Uint32(rest[len(rest)-4:])
		h := crc32.NewIEEE()
		h.Write(prelude)
		h.Write(rest[:len(rest)-4])
		if h.Sum32() != msgCRC {
			return errors.New("eventstream: message checksum mismatch")
		}
		headers, err := parseEventHeaders(rest[:hlen])
		if err != nil {
			return err
		}
		if err := fn(headers, rest[hlen:len(rest)-4]); err != nil {
			return err
		}
	}
}

// parseEventHeaders keeps string-valued headers (type 7); others are skipped.
func parseEventHeaders(b []byte) (map[string]string, error) {
	out := map[string]string{}
	for len(b) > 0 {
		nl := int(b[0])
		if len(b) < 1+nl+1 {
			return nil, errors.New("eventstream: truncated header")
		}
		name := string(b[1 : 1+nl])
		typ := b[1+nl]
		b = b[2+nl:]
		var size int
		switch typ {
		case 0, 1: // bool true/false
			size = 0
		case 2: // byte
			size = 1
		case 3: // int16
			size = 2
		case 4: // int32
			size = 4
		case 5, 8: // int64, timestamp
			size = 8
		case 9: // uuid
			size = 16
		case 6, 7: // bytes, string
			if len(b) < 2 {
				return nil, errors.New("eventstream: truncated header value")
			}
			size = int(binary.BigEndian.Uint16(b[:2]))
			b = b[2:]
		default:
			return nil, fmt.Errorf("eventstream: unknown header type %d", typ)
		}
		if len(b) < size {
			return nil, errors.New("eventstream: truncated header value")
		}
		if typ == 7 {
			out[name] = string(b[:size])
		}
		b = b[size:]
	}
	return out, nil
}
