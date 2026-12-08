package singbox

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/http2"
)

const (
	queryMethod = "/v2ray.core.app.stats.command.StatsService/QueryStats"
	userPrefix  = "user>>>"
)

func encodeVarint(v uint64) []byte {
	var buf [10]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

// EncodeStatsQuery builds a raw protobuf QueryStatsRequest without codegen deps.
func EncodeStatsQuery(pattern string, reset bool) []byte {
	var out []byte
	if pattern != "" {
		out = append(out, 0x0a)
		out = append(out, encodeVarint(uint64(len(pattern)))...)
		out = append(out, pattern...)
	}
	if reset {
		out = append(out, 0x10, 0x01)
	}
	return out
}

func skipField(buf []byte, pos, wire int) (int, error) {
	switch wire {
	case 0:
		_, n := binary.Uvarint(buf[pos:])
		if n <= 0 {
			return 0, errors.New("invalid varint")
		}
		return pos + n, nil
	case 1:
		return pos + 8, nil
	case 2:
		l, n := binary.Uvarint(buf[pos:])
		if n <= 0 {
			return 0, errors.New("invalid length")
		}
		return pos + n + int(l), nil
	case 5:
		return pos + 4, nil
	default:
		return 0, errors.New("unknown protobuf wire type")
	}
}

func decodeStat(buf []byte) (string, int64, error) {
	var name string
	var val int64
	pos := 0
	for pos < len(buf) {
		tag, n := binary.Uvarint(buf[pos:])
		if n <= 0 {
			return "", 0, errors.New("invalid stat tag")
		}
		pos += n
		field, wire := int(tag>>3), int(tag&7)
		switch {
		case field == 1 && wire == 2:
			l, m := binary.Uvarint(buf[pos:])
			if m <= 0 || pos+m+int(l) > len(buf) {
				return "", 0, errors.New("invalid stat name")
			}
			pos += m
			name = string(buf[pos : pos+int(l)])
			pos += int(l)
		case field == 2 && wire == 0:
			v, m := binary.Uvarint(buf[pos:])
			if m <= 0 {
				return "", 0, errors.New("invalid stat value")
			}
			pos += m
			val = int64(v)
		default:
			var err error
			pos, err = skipField(buf, pos, wire)
			if err != nil {
				return "", 0, err
			}
		}
	}
	return name, val, nil
}

// DecodeStatsResponse parses a protobuf QueryStatsResponse into per-user [uplink, downlink] deltas.
func DecodeStatsResponse(buf []byte) (map[string][2]int64, error) {
	deltas := map[string][2]int64{}
	pos := 0
	for pos < len(buf) {
		tag, n := binary.Uvarint(buf[pos:])
		if n <= 0 {
			return nil, errors.New("invalid response tag")
		}
		pos += n
		field, wire := int(tag>>3), int(tag&7)
		if field == 1 && wire == 2 {
			l, m := binary.Uvarint(buf[pos:])
			if m <= 0 || pos+m+int(l) > len(buf) {
				return nil, errors.New("invalid stat entry")
			}
			pos += m
			name, val, err := decodeStat(buf[pos : pos+int(l)])
			if err != nil {
				return nil, err
			}
			pos += int(l)
			if strings.HasPrefix(name, userPrefix) {
				parts := strings.Split(name, ">>>")
				if len(parts) == 4 && parts[2] == "traffic" {
					cur := deltas[parts[1]]
					if parts[3] == "uplink" {
						cur[0] += val
					} else if parts[3] == "downlink" {
						cur[1] += val
					}
					deltas[parts[1]] = cur
				}
			}
		} else {
			var err error
			pos, err = skipField(buf, pos, wire)
			if err != nil {
				return nil, err
			}
		}
	}
	return deltas, nil
}

// QueryStats invokes sing-box's loopback V2Ray StatsService over h2c gRPC with zero grpc library bloat.
func QueryStats(address string, reset bool, timeout time.Duration) (map[string][2]int64, error) {
	payload := EncodeStatsQuery(userPrefix, reset)
	frame := make([]byte, 5+len(payload))
	frame[0] = 0 // uncompressed gRPC frame
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)

	client := &http.Client{
		Timeout: timeout,
		Transport: &http2.Transport{
			AllowHTTP: true,
			DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				return (&net.Dialer{Timeout: timeout}).DialContext(ctx, network, addr)
			},
		},
	}
	req, err := http.NewRequest("POST", "http://"+address+queryMethod, bytes.NewReader(frame))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if len(body) < 5 {
		return map[string][2]int64{}, nil
	}
	msgLen := binary.BigEndian.Uint32(body[1:5])
	if int(5+msgLen) > len(body) {
		return nil, errors.New("truncated gRPC response")
	}
	return DecodeStatsResponse(body[5 : 5+msgLen])
}
