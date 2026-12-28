package nativeusage

import "errors"

var errMalformedProto = errors.New("agy nativeusage: malformed protobuf")

type wireField struct {
	num    int
	wire   int
	varint uint64
	bytes  []byte
}

func readVarint(buf []byte, pos *int) (uint64, error) {
	var value uint64
	var shift uint
	for *pos < len(buf) {
		b := buf[*pos]
		*pos++
		if shift >= 64 {
			return 0, errMalformedProto
		}
		value |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return value, nil
		}
		shift += 7
	}
	return 0, errMalformedProto
}

// parseWireFields 解析一层 protobuf 字段；未知字段原样保留供调用方按编号挑选。
func parseWireFields(buf []byte) ([]wireField, error) {
	out := make([]wireField, 0, 16)
	pos := 0
	for pos < len(buf) {
		tag, err := readVarint(buf, &pos)
		if err != nil {
			return nil, err
		}
		field := wireField{num: int(tag >> 3), wire: int(tag & 7)}
		if field.num <= 0 {
			return nil, errMalformedProto
		}
		switch field.wire {
		case 0:
			v, vErr := readVarint(buf, &pos)
			if vErr != nil {
				return nil, vErr
			}
			field.varint = v
		case 1:
			if pos+8 > len(buf) {
				return nil, errMalformedProto
			}
			field.bytes = buf[pos : pos+8]
			pos += 8
		case 2:
			ln, lErr := readVarint(buf, &pos)
			if lErr != nil || ln > uint64(len(buf)-pos) {
				return nil, errMalformedProto
			}
			field.bytes = buf[pos : pos+int(ln)]
			pos += int(ln)
		case 5:
			if pos+4 > len(buf) {
				return nil, errMalformedProto
			}
			field.bytes = buf[pos : pos+4]
			pos += 4
		default:
			return nil, errMalformedProto
		}
		out = append(out, field)
	}
	return out, nil
}

func firstMessageField(fields []wireField, num int) []byte {
	for _, f := range fields {
		if f.num == num && f.wire == 2 {
			return f.bytes
		}
	}
	return nil
}

func firstStringField(fields []wireField, num int) string {
	for _, f := range fields {
		if f.num == num && f.wire == 2 && len(f.bytes) > 0 {
			return string(f.bytes)
		}
	}
	return ""
}
