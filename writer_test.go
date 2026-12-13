package ar

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestNewWriterFile(t *testing.T) {
	t.Parallel()

	f := tempFile(t)

	w := NewWriter(f)

	fw, ok := w.(*fileWriter)
	if !ok {
		t.Fatalf("NewWriter returned %T instead of %T", w, fw)
	}
}

func TestNewWriterDefault(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}

	w := NewWriter(buf)

	dw, ok := w.(*defaultWriter)
	if !ok {
		t.Fatalf("NewWriter returned %T instead of %T", w, dw)
	}
}

func TestWriterDevNull(t *testing.T) {
	t.Parallel()

	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open null device: %v", err)
	}

	t.Cleanup(func() {
		_ = f.Close()
	})

	empty := NewWriter(f)

	err = empty.Close()
	if err != nil {
		t.Fatalf("close empty archive on null device: %v", err)
	}

	const body = "abc"

	w := NewWriter(f)
	for _, size := range []int64{int64(len(body)), UnknownSize} {
		err = w.WriteHeader(&Header{Name: "entry", Size: size})
		if err != nil {
			t.Fatalf("write header with size %d to null device: %v", size, err)
		}

		n, err := w.Write([]byte(body))
		if n != len(body) || err != nil {
			t.Fatalf("write to null device: got (%d, %v), want (%d, nil)", n, err, len(body))
		}
	}

	err = w.Close()
	if err != nil {
		t.Fatalf("close archive on null device: %v", err)
	}
}

func TestWriterPipeUnknownSize(t *testing.T) {
	t.Parallel()

	src, dst, err := os.Pipe()
	if err != nil {
		t.Fatalf("open pipe: %v", err)
	}

	t.Cleanup(func() {
		_ = src.Close()
		_ = dst.Close()
	})

	w := NewWriter(dst)

	err = w.WriteHeader(&Header{Name: "entry", ModTime: time.Unix(0, 0), Mode: 0o644, Size: UnknownSize})
	if err != nil {
		t.Fatalf("write header to pipe: %v", err)
	}

	_, err = w.Write([]byte("abc"))
	if err != nil {
		t.Fatalf("write to pipe: %v", err)
	}

	err = w.Close()
	if err != nil {
		t.Fatalf("close archive on pipe: %v", err)
	}

	err = dst.Close()
	if err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}

	data, err := io.ReadAll(src)
	if err != nil {
		t.Fatalf("read archive from pipe: %v", err)
	}

	want := GlobalHeader + rawMemberHeader("entry", 3) + "abc\n"
	if string(data) != want {
		t.Fatalf("archive from pipe: got %q, want %q", data, want)
	}
}

func TestWriterEmptyArchive(t *testing.T) {
	t.Parallel()

	for _, backend := range []string{"stream", "file"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			var dst io.ReadWriter = &buf
			if backend == "file" {
				dst = tempFile(t)
			}

			w := NewWriter(dst)
			for range 2 {
				err := w.Close()
				if err != nil {
					t.Fatalf("close empty archive: %v", err)
				}
			}

			if seeker, ok := dst.(io.Seeker); ok {
				_, err := seeker.Seek(0, io.SeekStart)
				if err != nil {
					t.Fatalf("rewind archive: %v", err)
				}
			}

			data, err := io.ReadAll(dst)
			if err != nil {
				t.Fatalf("read archive: %v", err)
			}

			if string(data) != GlobalHeader {
				t.Fatalf("empty archive: got %q, want %q", data, GlobalHeader)
			}
		})
	}
}

func TestWriterEmptyArchiveOutputError(t *testing.T) {
	t.Parallel()

	outputErr := errors.New("output failed")
	w := NewWriter(writerFunc(func([]byte) (int, error) {
		return 0, outputErr
	}))

	err := w.Close()
	if !errors.Is(err, outputErr) {
		t.Fatalf("close: got %v, want %v", err, outputErr)
	}
}

func TestWriterReusesHeader(t *testing.T) {
	t.Parallel()

	for _, seekable := range []bool{false, true} {
		for _, unknownSize := range []bool{false, true} {
			name := "stream"
			if seekable {
				name = "file"
			}

			if unknownSize {
				name += "/unknown-size"
			} else {
				name += "/known-size"
			}

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var (
					buf bytes.Buffer
					dst io.Writer = &buf
					f   *os.File
				)

				if seekable {
					f = tempFile(t)
					dst = f
				}

				entries := []struct{ name, body string }{{"first", "abc"}, {"second", "de"}}
				w := NewWriter(dst)

				var hdr Header
				for i, entry := range entries {
					hdr.Name, hdr.Size = entry.name, int64(len(entry.body))
					if i == 0 && unknownSize {
						hdr.Size = UnknownSize
					}

					err := w.WriteHeader(&hdr)
					if err != nil {
						t.Fatalf("write header for %s: %v", entry.name, err)
					}

					_, err = w.Write([]byte(entry.body))
					if err != nil {
						t.Fatalf("write body for %s: %v", entry.name, err)
					}
				}

				err := w.Close()
				if err != nil {
					t.Fatalf("close: %v", err)
				}

				// Check the padding byte itself, not just whether our reader skips it.
				archive := buf.Bytes()

				if f != nil {
					var err error

					archive, err = os.ReadFile(f.Name())
					if err != nil {
						t.Fatalf("read archive: %v", err)
					}
				}

				padOffset := len(GlobalHeader) + HeaderSize + len(entries[0].body)
				if len(archive) <= padOffset || archive[padOffset] != '\n' {
					t.Fatal("first entry is missing its alignment byte")
				}

				r, err := NewReader(bytes.NewReader(archive))
				if err != nil {
					t.Fatalf("open archive: %v", err)
				}

				for _, want := range entries {
					got, err := r.Next()
					if err != nil {
						t.Fatalf("read header for %s: %v", want.name, err)
					}

					if got.Name != want.name || got.Size != int64(len(want.body)) {
						t.Fatalf("got header (%q, %d), want (%q, %d)", got.Name, got.Size, want.name, len(want.body))
					}

					body, err := io.ReadAll(r)
					if err != nil || string(body) != want.body {
						t.Fatalf("read %s: got (%q, %v), want (%q, nil)", want.name, body, err, want.body)
					}
				}

				_, err = r.Next()
				if !errors.Is(err, io.EOF) {
					t.Fatalf("after last entry: got %v, want EOF", err)
				}
			})
		}
	}
}

func TestWriterModeField(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		mode uint32
		want string
	}{
		{0, "100000  "},
		{0o7, "100007  "},
		{0o644, "100644  "},
		{0o4755, "104755  "},
		{0o2755, "102755  "},
		{0o1000, "101000  "},
	} {
		var buf bytes.Buffer

		w := NewWriter(&buf)

		err := w.WriteHeader(&Header{Name: "entry", Mode: tc.mode})
		if err != nil {
			t.Fatalf("write header: %v", err)
		}

		err = w.Close()
		if err != nil {
			t.Fatalf("close: %v", err)
		}

		offset := len(GlobalHeader) + nameFieldSize + modTimeFieldSize + uidFieldSize + gidFieldSize

		if got := buf.String()[offset : offset+modeFieldSize]; got != tc.want {
			t.Errorf("mode field for %o: got %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestWriterRejectsInvalidHeaderBeforeOutput(t *testing.T) {
	t.Parallel()

	for _, backend := range []string{"stream", "file"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()

			var (
				buf bytes.Buffer
				dst io.Writer = &buf
				f   *os.File
			)

			if backend == "file" {
				f = tempFile(t)
				dst = f
			}

			contents := func() []byte {
				t.Helper()

				if f == nil {
					return buf.Bytes()
				}

				data, err := os.ReadFile(f.Name())
				if err != nil {
					t.Fatalf("read output: %v", err)
				}

				return data
			}

			w := NewWriter(dst)
			invalid := []Header{
				{Name: "bad_uid", Size: 1, UID: 1_000_000},
				{Name: "bad_gid", Size: UnknownSize, GID: 1_000_000},
				{Name: "negative", Size: -1},
				{Name: "oversize", Size: maxSize + 1},
				{Name: "mode_with_file_type", Mode: 0o10000},
				{Name: "extended size overflow", Size: maxSize},
			}

			for _, header := range invalid {
				err := w.WriteHeader(&header)
				if !errors.Is(err, ErrInvalidHeader) {
					t.Fatalf("WriteHeader(%q): got %v, want %v", header.Name, err, ErrInvalidHeader)
				}

				if n := len(contents()); n != 0 {
					t.Fatalf("invalid header %q emitted %d bytes", header.Name, n)
				}
			}

			err := w.WriteHeader(&Header{Name: "first", ModTime: time.Unix(0, 0), Mode: 0o644, Size: UnknownSize})
			if err != nil {
				t.Fatalf("write valid header: %v", err)
			}

			_, err = w.Write([]byte("abc"))
			if err != nil {
				t.Fatalf("write valid body: %v", err)
			}

			before := bytes.Clone(contents())

			err = w.WriteHeader(&invalid[0])
			if !errors.Is(err, ErrInvalidHeader) {
				t.Fatalf("invalid header after valid member: got %v, want %v", err, ErrInvalidHeader)
			}

			if !bytes.Equal(contents(), before) {
				t.Fatal("invalid header changed the output of the pending member")
			}

			err = w.Close()
			if err != nil {
				t.Fatalf("finalize valid member: %v", err)
			}

			want := GlobalHeader + rawMemberHeader("first", 3) + "abc\n"
			if got := string(contents()); got != want {
				t.Fatalf("archive after Close: got %q, want %q", got, want)
			}
		})
	}
}

func TestWriterKnownSizePadding(t *testing.T) {
	t.Parallel()

	for _, backend := range []string{"stream", "file"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			var dst io.Writer = &buf

			contents := buf.String

			if backend == "file" {
				f := tempFile(t)
				dst = f
				contents = func() string {
					return string(readFile(t, f.Name()))
				}
			}

			w := NewWriter(dst)

			err := w.WriteHeader(&Header{Name: "entry", ModTime: time.Unix(0, 0), Mode: 0o644, Size: 3})
			if err != nil {
				t.Fatalf("write header: %v", err)
			}

			want := GlobalHeader + rawMemberHeader("entry", 3)

			for _, chunk := range []struct{ data, output string }{{"a", "a"}, {"bc", "bc\n"}, {"", ""}} {
				n, err := w.Write([]byte(chunk.data))
				if err != nil || n != len(chunk.data) {
					t.Fatalf("write %q: got (%d, %v), want (%d, nil)", chunk.data, n, err, len(chunk.data))
				}

				want += chunk.output
				if got := contents(); got != want {
					t.Fatalf("archive after writing %q: got %q, want %q", chunk.data, got, want)
				}
			}

			err = w.Close()
			if err != nil {
				t.Fatalf("close: %v", err)
			}

			if got := contents(); got != want {
				t.Fatalf("archive after Close: got %q, want %q", got, want)
			}
		})
	}
}

func TestWriterKnownSizePaddingError(t *testing.T) {
	t.Parallel()

	outputErr := errors.New("alignment write failed")

	for _, backend := range []string{"stream", "file"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			var dst io.Writer = &buf

			failPadding := writerFunc(func(p []byte) (int, error) {
				if bytes.Equal(p, []byte{padding}) {
					return 0, outputErr
				}

				return dst.Write(p)
			})

			var out io.Writer = failPadding

			if backend == "file" {
				f := tempFile(t)
				dst = f
				out = struct {
					io.Writer
					io.Seeker
					io.WriterAt
				}{failPadding, f, f}
			}

			w := NewWriter(out)

			err := w.WriteHeader(&Header{Name: "entry", Size: 3})
			if err != nil {
				t.Fatalf("write header: %v", err)
			}

			n, err := w.Write([]byte("abc"))
			if n != 3 || !errors.Is(err, outputErr) {
				t.Fatalf("final write: got (%d, %v), want (3, %v)", n, err, outputErr)
			}
		})
	}
}

func TestStreamWriterOutputError(t *testing.T) {
	t.Parallel()

	outputErr := errors.New("output failed")

	for _, tc := range []struct {
		name     string
		size     int64
		body     string
		accepted int
	}{
		{"partial direct write", 2, "ab", 1},
		{"partial buffered flush", UnknownSize, "ab", 1},
		{"buffered alignment write", UnknownSize, "abc", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			remaining := len(GlobalHeader) + HeaderSize + tc.accepted

			w := NewWriter(writerFunc(func(p []byte) (int, error) {
				if len(p) > remaining {
					n := remaining
					remaining = 0

					return n, outputErr
				}

				remaining -= len(p)

				return len(p), nil
			}))

			err := w.WriteHeader(&Header{Name: "entry", Size: tc.size})
			if err != nil {
				t.Fatalf("write header: %v", err)
			}

			n, err := w.Write([]byte(tc.body))
			if tc.size != UnknownSize && tc.accepted < len(tc.body) {
				if n != tc.accepted || !errors.Is(err, outputErr) {
					t.Fatalf("write: got (%d, %v), want (%d, %v)", n, err, tc.accepted, outputErr)
				}

				return // discard the failed archive, without attempting to finalize it
			}

			if n != len(tc.body) || err != nil {
				t.Fatalf("write: got (%d, %v), want (%d, nil)", n, err, len(tc.body))
			}

			err = w.Close()
			if !errors.Is(err, outputErr) {
				t.Fatalf("close: got %v, want %v", err, outputErr)
			}
		})
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func tempFile(tb testing.TB) *os.File {
	tb.Helper()

	f, err := os.CreateTemp(tb.TempDir(), "ar_test")
	if err != nil {
		tb.Fatalf("create temp file: %v", err)
	}

	tb.Cleanup(func() {
		err := f.Close()
		if err != nil {
			tb.Fatalf("close temp file: %v", err)
		}

		err = os.RemoveAll(f.Name())
		if err != nil {
			tb.Fatalf("remove temp file: %v", err)
		}
	})

	return f
}
