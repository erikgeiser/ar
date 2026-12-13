package ar

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

func FuzzWriterRoundTrip(f *testing.F) {
	f.Add([]byte("abcde"), uint16(3), uint8(1), uint8(0b010), int32(0o4755))
	f.Add([]byte("abcdefg"), uint16(4), uint8(0), uint8(0b101), int32(0o2755))
	f.Add([]byte{}, uint16(0), uint8(0), uint8(0b111), int32(0))

	f.Fuzz(func(t *testing.T, data []byte, split uint16, chunk uint8, unknown uint8, metadata int32) {
		const maxBodySize = 4 << 10

		data = data[:min(len(data), maxBodySize)]
		cut := int(split) % (len(data) + 1)

		// Use safe filename characters while varying the length of the name field.
		name := hex.EncodeToString(data[:min(len(data), nameFieldSize)])
		names := []string{"f" + name[:min(len(name), nameFieldSize-1)], "long-" + name + "-extended-name", "with spaces"}
		bodies := [][]byte{data[:cut], data[cut:], nil}

		var stream bytes.Buffer

		var seekable fuzzArchiveFile

		for _, dst := range []io.Writer{&stream, &seekable} {
			w := NewWriter(dst)

			for i, body := range bodies {
				hdr := fuzzMemberHeader(names[i], body, metadata)
				if unknown&(1<<i) != 0 {
					hdr.Size = UnknownSize
				}

				err := w.WriteHeader(&hdr)
				if err != nil {
					t.Fatalf("%T: write header %q: %v", dst, hdr.Name, err)
				}

				writeFuzzMember(t, w, body, int(chunk)+1)
			}

			err := w.Close()
			if err != nil {
				t.Fatalf("%T: close archive: %v", dst, err)
			}
		}

		if !bytes.Equal(stream.Bytes(), seekable.Bytes()) {
			t.Fatal("streaming and seekable writers produced different archives")
		}

		r, err := NewReader(bytes.NewReader(stream.Bytes()))
		if err != nil {
			t.Fatalf("new reader: %v", err)
		}

		for i, body := range bodies {
			want := fuzzMemberHeader(names[i], body, metadata)

			got, err := r.Next()
			if err != nil {
				t.Fatalf("read header %q: %v", want.Name, err)
			}

			got.ModTime = got.ModTime.UTC()
			if *got != want {
				t.Fatalf("header mismatch: got %+v, want %+v", *got, want)
			}

			read, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(read, body) {
				t.Fatalf("read %q: got %x (%v), want %x", want.Name, read, err, body)
			}
		}

		_, err = r.Next()
		if !errors.Is(err, io.EOF) {
			t.Fatalf("after final member: got %v, want EOF", err)
		}
	})
}

func fuzzMemberHeader(name string, body []byte, metadata int32) Header {
	const idMask = 0xffff

	return Header{
		Name:    name,
		ModTime: time.Unix(int64(metadata), 0).UTC(),
		UID:     int64(metadata & idMask),
		GID:     int64(^metadata & idMask),
		Mode:    uint32(metadata & unixPermissionMask),
		Size:    int64(len(body)),
	}
}

func writeFuzzMember(t *testing.T, w Writer, body []byte, chunk int) {
	t.Helper()

	for len(body) > 0 {
		part := body[:min(len(body), chunk)]

		n, err := w.Write(part)
		if n != len(part) || err != nil {
			t.Fatalf("write body chunk: got (%d, %v), want (%d, nil)", n, err, len(part))
		}

		body = body[n:]
	}
}

// fuzzArchiveFile models the seeks and in-place patches used by fileWriter
// without creating a temporary file for every fuzz input.
type fuzzArchiveFile struct{ bytes.Buffer }

func (f *fuzzArchiveFile) Seek(offset int64, whence int) (int64, error) {
	if offset != 0 || whence != io.SeekCurrent {
		return 0, fmt.Errorf("unexpected seek: offset %d, whence %d", offset, whence)
	}

	return int64(f.Len()), nil
}

func (f *fuzzArchiveFile) WriteAt(p []byte, offset int64) (int, error) {
	if offset < 0 || offset > int64(f.Len()) {
		return 0, fmt.Errorf("patch offset %d is outside the archive", offset)
	}

	n := copy(f.Bytes()[offset:], p)
	if n != len(p) {
		return n, io.ErrShortWrite
	}

	return n, nil
}
