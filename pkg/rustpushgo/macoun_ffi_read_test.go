// macoun-matrix: tests for reading zero-length strings and byte arrays out of
// uniffi buffers.
// SPDX-License-Identifier: MPL-2.0

package rustpushgo

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// ffiBuffer serialises values the way the Rust side of uniffi does: an i32
// big-endian length, then the bytes.
func ffiBuffer(values ...string) []byte {
	var buf bytes.Buffer
	for _, v := range values {
		_ = binary.Write(&buf, binary.BigEndian, int32(len(v)))
		buf.WriteString(v)
	}
	return buf.Bytes()
}

type recordingLogSink struct {
	calls [][3]string
}

func (s *recordingLogSink) Log(level, target, message string) {
	s.calls = append(s.calls, [3]string{level, target, message})
}

// TestMacounInvokeLogEmptyMessage: Rust can log a record whose message is
// empty. The message is the last of the three strings in the callback's
// argument buffer, so its zero-length read happens at the end of the buffer.
func TestMacounInvokeLogEmptyMessage(t *testing.T) {
	cases := []struct {
		name                   string
		level, target, message string
	}{
		{"empty message", "DEBUG", "rustpush::cloudkit", ""},
		{"empty target and message", "WARN", "", ""},
		{"all empty", "", "", ""},
		{"empty level only", "", "rustpushgo", "text"},
		{"no empties", "INFO", "rustpushgo", "hello"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingLogSink{}
			args := ffiBuffer(tc.level, tc.target, tc.message)
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("InvokeLog panicked: %v", r)
					}
				}()
				res := foreignCallbackCallbackInterfaceRustLogSink{}.InvokeLog(sink, args, nil)
				if res != uniffiCallbackResultSuccess {
					t.Fatalf("InvokeLog returned %d", res)
				}
			}()
			want := [3]string{tc.level, tc.target, tc.message}
			if len(sink.calls) != 1 || sink.calls[0] != want {
				t.Fatalf("sink got %q, want one call with %q", sink.calls, want)
			}
		})
	}
}

// TestMacounReadEmptyStringAtEnd: a string of length zero as the last value in
// a buffer reads as empty, and the value before it is intact.
func TestMacounReadEmptyStringAtEnd(t *testing.T) {
	r := bytes.NewReader(ffiBuffer("abc", ""))
	var first, last string
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("FfiConverterString.Read panicked: %v", p)
			}
		}()
		first = FfiConverterStringINSTANCE.Read(r)
		last = FfiConverterStringINSTANCE.Read(r)
	}()
	if first != "abc" || last != "" || r.Len() != 0 {
		t.Fatalf("got %q, %q with %d bytes left", first, last, r.Len())
	}
}

// TestMacounReadEmptyBytesAtEnd: the same for a byte array.
func TestMacounReadEmptyBytesAtEnd(t *testing.T) {
	r := bytes.NewReader(ffiBuffer("xy", ""))
	var b1, b2 []byte
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("FfiConverterBytes.Read panicked: %v", p)
			}
		}()
		b1 = FfiConverterBytesINSTANCE.Read(r)
		b2 = FfiConverterBytesINSTANCE.Read(r)
	}()
	if string(b1) != "xy" || len(b2) != 0 || r.Len() != 0 {
		t.Fatalf("got %q, %q with %d bytes left", b1, b2, r.Len())
	}
}

// TestMacounReadOptionalEmptyStringAtEnd: Some("") as the last field, the
// shape of an empty optional string at the end of a record.
func TestMacounReadOptionalEmptyStringAtEnd(t *testing.T) {
	buf := append([]byte{1}, ffiBuffer("")...)
	var got *string
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("FfiConverterOptionalString.Read panicked: %v", p)
			}
		}()
		got = FfiConverterOptionalStringINSTANCE.Read(bytes.NewReader(buf))
	}()
	if got == nil || *got != "" {
		t.Fatalf("got %v, want pointer to empty string", got)
	}
}

// TestMacounReadShortStringPanics: a buffer that ends before the announced
// length is still a hard error, as it is for every other uniffi reader.
func TestMacounReadShortStringPanics(t *testing.T) {
	buf := ffiBuffer("abcdef")[:6] // length 6, only two bytes of data
	defer func() {
		if recover() == nil {
			t.Fatal("reading a truncated string did not panic")
		}
	}()
	FfiConverterStringINSTANCE.Read(bytes.NewReader(buf))
}
