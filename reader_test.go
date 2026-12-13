package ar

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestReader(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/even_file_sizes.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	expectedFirstHdr := Header{
		Name:    "first_even",
		ModTime: time.Unix(1664113056, 0),
		UID:     501,
		GID:     20,
		Mode:    0o644,
		Size:    16,
	}

	firstHdr, err := r.Next()
	if err != nil {
		t.Fatalf("read first header: %v", err)
	}

	if *firstHdr != expectedFirstHdr {
		t.Fatalf("first header mismatch:\ngot:      %#v\nexpected: %#v",
			firstHdr, expectedFirstHdr)
	}

	firstContent := make([]byte, firstHdr.Size)

	_, err = r.Read(firstContent)
	if err != nil {
		t.Fatalf("read first file: %v", err)
	}

	expectedFirstContent := readFile(t, "testdata/first_even")
	if !bytes.Equal(firstContent, expectedFirstContent) {
		t.Fatalf("first content mismatch: got %q, expected %q",
			string(firstContent), string(expectedFirstContent))
	}

	expectedSecondHdr := Header{
		Name:    "second_even",
		ModTime: time.Unix(1664113074, 0),
		UID:     501,
		GID:     20,
		Mode:    0o644,
		Size:    10,
	}

	secondHdr, err := r.Next()
	if err != nil {
		t.Fatalf("read first header: %v", err)
	}

	if *secondHdr != expectedSecondHdr {
		t.Fatalf("second header mismatch:\ngot:      %#v\nexpected: %#v",
			secondHdr, expectedSecondHdr)
	}

	secondContent := make([]byte, secondHdr.Size)

	_, err = r.Read(secondContent)
	if err != nil {
		t.Fatalf("read first file: %v", err)
	}

	expectedSecondContent := readFile(t, "testdata/second_even")
	if !bytes.Equal(secondContent, expectedSecondContent) {
		t.Fatalf("second content mismatch: got %q, expected %q",
			string(secondContent), string(expectedSecondContent))
	}
}

func TestReaderTruncatedMember(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		body     string
		skip     bool
		fallback bool
	}{
		{"read empty body", "", false, false},
		{"read partial body", "ab", false, false},
		{"skip empty body", "", true, false},
		{"skip partial body", "ab", true, false},
		{"skip partial body without SeekEnd", "ab", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			archive := GlobalHeader + rawMemberHeader("file", 4) + tc.body
			src := &trackingReadSeeker{Reader: strings.NewReader(archive), failSeekEnd: tc.fallback}

			r, err := NewReader(src)
			if err != nil {
				t.Fatalf("new reader: %v", err)
			}

			_, err = r.Next()
			if err != nil {
				t.Fatalf("read header: %v", err)
			}

			if tc.skip {
				_, err = r.Next()
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("skip truncated body: got %v, want unexpected EOF", err)
				}

				return
			}

			body, err := io.ReadAll(r)
			if !errors.Is(err, io.ErrUnexpectedEOF) || string(body) != tc.body {
				t.Fatalf("read truncated body: got (%q, %v), want (%q, unexpected EOF)", body, err, tc.body)
			}
		})
	}
}

func TestReaderDataAndEOF(t *testing.T) {
	t.Parallel()

	// The complete odd-sized body arrives together with EOF, with no final padding.
	const body = "abc"

	archive := GlobalHeader + rawMemberHeader("file", int64(len(body))) + body
	src := iotest.DataErrReader(strings.NewReader(archive))

	r, err := NewReader(src)
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	_, err = r.Next()
	if err != nil {
		t.Fatalf("read header: %v", err)
	}

	data, err := io.ReadAll(r)
	if err != nil || string(data) != body {
		t.Fatalf("read body: got (%q, %v), want (%q, nil)", data, err, body)
	}

	_, err = r.Next()
	if !errors.Is(err, io.EOF) {
		t.Fatalf("after complete body with missing final padding: got %v, want EOF", err)
	}
}

func TestReaderTruncatedNameMetadata(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"//", "#1/4"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r, err := NewReader(strings.NewReader(GlobalHeader + rawMemberHeader(name, 4)))
			if err != nil {
				t.Fatalf("new reader: %v", err)
			}

			_, err = r.Next()
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("read header with missing name metadata: got %v, want unexpected EOF", err)
			}
		})
	}
}

func TestReaderSkip(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/even_file_sizes.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	_, err = r.Next()
	if err != nil {
		t.Fatalf("skip first header: %v", err)
	}

	secondHdr, err := r.Next()
	if err != nil {
		t.Fatalf("read second header: %v", err)
	}

	data := make([]byte, secondHdr.Size)

	_, err = r.Read(data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	expected := readFile(t, "testdata/second_even")
	if !bytes.Equal(data, expected) {
		t.Fatalf("content mismatch: got %q, expected %q", string(data), string(expected))
	}
}

func TestReaderSkipUnreadData(t *testing.T) {
	t.Parallel()

	const firstBody = "abcde"

	for _, tc := range []struct {
		name        string
		seekable    bool
		failSeekEnd bool
		wantRead    int
	}{
		{"seek", true, false, 1 + HeaderSize},
		{"failed SeekEnd", true, true, len(firstBody) + HeaderSize},
		{"non-seekable", false, false, len(firstBody) + HeaderSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data := GlobalHeader + rawMemberHeader("first", int64(len(firstBody))) + firstBody + "\n" +
				rawMemberHeader("second", 2) + "ok"
			src := &trackingReadSeeker{Reader: strings.NewReader(data), failSeekEnd: tc.failSeekEnd}

			var input io.Reader = src
			if !tc.seekable {
				input = struct{ io.Reader }{src}
			}

			r, err := NewReader(input)
			if err != nil {
				t.Fatalf("new reader: %v", err)
			}

			_, err = r.Next()
			if err != nil {
				t.Fatalf("read first header: %v", err)
			}

			var firstByte [1]byte

			_, err = io.ReadFull(r, firstByte[:])
			if err != nil {
				t.Fatalf("read part of first member: %v", err)
			}

			before := src.readBytes

			hdr, err := r.Next()
			if err != nil {
				t.Fatalf("read second header: %v", err)
			}

			if hdr.Name != "second" {
				t.Fatalf("next member: got %q, want second", hdr.Name)
			}

			if got := src.readBytes - before; got != tc.wantRead {
				t.Fatalf("Next read %d bytes from source, want %d", got, tc.wantRead)
			}

			body, err := io.ReadAll(r)
			if err != nil || string(body) != "ok" {
				t.Fatalf("read second member: got (%q, %v), want (ok, nil)", body, err)
			}
		})
	}
}

type trackingReadSeeker struct {
	*strings.Reader
	readBytes   int
	failSeekEnd bool
}

func (r *trackingReadSeeker) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.readBytes += n

	return n, err
}

func (r *trackingReadSeeker) Seek(offset int64, whence int) (int64, error) {
	pos, err := r.Reader.Seek(offset, whence)
	if whence == io.SeekEnd && r.failSeekEnd {
		// Simulate a failed seek that moves the cursor anyway.
		return 0, errors.New("SeekEnd unsupported")
	}

	return pos, err
}

func TestReaderSkipPadded(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/uneven_file_sizes.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	_, err = r.Next()
	if err != nil {
		t.Fatalf("skip first header: %v", err)
	}

	secondHdr, err := r.Next()
	if err != nil {
		t.Fatalf("read second header: %v", err)
	}

	data := make([]byte, secondHdr.Size)

	_, err = r.Read(data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	expected := readFile(t, "testdata/second_uneven")
	if !bytes.Equal(data, expected) {
		t.Fatalf("content mismatch: got %q, expected %q", string(data), string(expected))
	}
}

func TestReaderPaddingReset(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := NewWriter(buf)

	for _, entry := range []struct {
		name string
		data string
	}{
		{name: "odd", data: "1"},
		{name: "even", data: "22"},
		{name: "third", data: "333"},
	} {
		err := w.WriteHeader(&Header{Name: entry.name, Size: int64(len(entry.data))})
		if err != nil {
			t.Fatalf("write header %q: %v", entry.name, err)
		}

		_, err = w.Write([]byte(entry.data))
		if err != nil {
			t.Fatalf("write data %q: %v", entry.name, err)
		}
	}

	err := w.Close()
	if err != nil {
		t.Fatalf("close writer: %v", err)
	}

	r, err := NewReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	for _, name := range []string{"odd", "even", "third"} {
		hdr, err := r.Next()
		if err != nil {
			t.Fatalf("read header %q: %v", name, err)
		}

		if hdr.Name != name {
			t.Fatalf("got header %q, expected %q", hdr.Name, name)
		}
	}
}

func TestReadBSDNameExtension(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/long_filename_bsd.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	hdr, err := r.Next()
	if err != nil {
		t.Fatalf("read header with BSD extended filename: %v", err)
	}

	expectedName := "very_long_file_name_that_does_not_fit_into_name_field.txt"

	if hdr.Name != expectedName {
		t.Fatalf("name is %q instead of %q", hdr.Name, expectedName)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData := "content\n"
	if !bytes.Equal(data, []byte(expectedData)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data), expectedData)
	}
}

func TestReadBSDNameExtensionPadding(t *testing.T) {
	t.Parallel()

	const name = "abcde"

	for _, tc := range []struct {
		name string
		body string
		pad  string
		skip bool
	}{
		{"read member with padding", "abcd", "\n", false},
		{"read member without padding", "abc", "", false},
		{"skip member with padding", "abcd", "\n", true},
		{"skip member without padding", "abc", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			archive := GlobalHeader + rawMemberHeader("#1/5", int64(len(name)+len(tc.body))) + name + tc.body + tc.pad +
				rawMemberHeader("next", 2) + "ok"

			r, err := NewReader(strings.NewReader(archive))
			if err != nil {
				t.Fatalf("new reader: %v", err)
			}

			hdr, err := r.Next()
			if err != nil {
				t.Fatalf("read BSD member header: %v", err)
			}

			if hdr.Name != name || hdr.Size != int64(len(tc.body)) {
				t.Fatalf("BSD member: got (%q, %d), want (%q, %d)", hdr.Name, hdr.Size, name, len(tc.body))
			}

			if !tc.skip {
				body, err := io.ReadAll(r)
				if err != nil || string(body) != tc.body {
					t.Fatalf("read BSD member: got (%q, %v), want (%q, nil)", body, err, tc.body)
				}
			}

			hdr, err = r.Next()
			if err != nil {
				t.Fatalf("read following header: %v", err)
			}

			if hdr.Name != "next" || hdr.Size != 2 {
				t.Fatalf("following member: got (%q, %d), want (next, 2)", hdr.Name, hdr.Size)
			}

			body, err := io.ReadAll(r)
			if err != nil || string(body) != "ok" {
				t.Fatalf("read following member: got (%q, %v), want (ok, nil)", body, err)
			}
		})
	}
}

func TestReadBSDNameExtensionDisabled(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/long_filename_bsd.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	r.DisableBSDExtensions = true

	hdr, err := r.Next()
	if err != nil {
		t.Fatalf("read header with Gnu extended filename: %v", err)
	}

	expectedName := "#1/60"

	if hdr.Name != expectedName {
		t.Fatalf("name is %q instead of %q", hdr.Name, expectedName)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData := "very_long_file_name_that_does_not_fit_into_name_field.txt\x00\x00\x00content\n"
	if !bytes.Equal(data, []byte(expectedData)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data), expectedData)
	}
}

func TestReadGNUNameTablePadding(t *testing.T) {
	t.Parallel()

	// Skip both tables, including the second one's padding, and use the latest
	// table when resolving the following member's name.
	archive := GlobalHeader + rawMemberHeader("//", 6) + "oldx/\n" +
		rawMemberHeader("//", 3) + "x/\n\n" + rawMemberHeader("/0", 4) + "data"

	r, err := NewReader(strings.NewReader(archive))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	hdr, err := r.Next()
	if err != nil {
		t.Fatalf("read header after GNU name table: %v", err)
	}

	if hdr.Name != "x" {
		t.Fatalf("name is %q instead of %q", hdr.Name, "x")
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	if !bytes.Equal(data, []byte("data")) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data), "data")
	}
}

func TestReadInvalidMemberSizes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		member string
		size   int64
		want   error
	}{
		{"negative body", "file", -2, ErrInvalidHeader},
		{"negative GNU table", "//", -2, ErrInvalidHeader},
		{"missing GNU table", "/0", 0, ErrInvalidHeader},
		{"oversized GNU table", "//", defaultMaxGNUNameTableSize + 1, ErrMetadataLimit},
		{"BSD name larger than member", "#1/4", 2, ErrInvalidHeader},
		{"oversized BSD name", fmt.Sprintf("#1/%d", defaultMaxBSDNameSize+1), defaultMaxBSDNameSize + 1, ErrMetadataLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			const payload = "data"

			src := strings.NewReader(GlobalHeader + rawMemberHeader(tc.member, tc.size) + payload)

			r, err := NewReader(src)
			if err != nil {
				t.Fatalf("new reader: %v", err)
			}

			_, err = r.Next()
			if !errors.Is(err, tc.want) {
				t.Fatalf("Next: got %v, want error matching %v", err, tc.want)
			}

			if src.Len() != len(payload) {
				t.Fatal("Next read member data before rejecting the header")
			}
		})
	}
}

func TestReaderNameLimits(t *testing.T) {
	t.Parallel()

	gnu := rawMemberHeader("//", 4) + "ab/\n" + rawMemberHeader("/0", 0)
	bsd := rawMemberHeader("#1/4", 4) + "abcd"

	for _, tc := range []struct {
		name     string
		member   string
		gnuLimit int
		bsdLimit int
		wantName string
		wantErr  string
	}{
		{"GNU exceeds limit", gnu, 3, 4, "", "GNU name table size 4 exceeds limit 3"},
		{"GNU exactly at limit", gnu, 4, 3, "ab", ""},
		{"BSD exceeds limit", bsd, 4, 3, "", "BSD extended name size 4 exceeds limit 3"},
		{"BSD exactly at limit", bsd, 3, 4, "abcd", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r, err := NewReader(strings.NewReader(GlobalHeader + tc.member))
			if err != nil {
				t.Fatalf("new reader: %v", err)
			}

			r.MaxGNUNameTableSize = tc.gnuLimit
			r.MaxBSDNameSize = tc.bsdLimit

			hdr, err := r.Next()
			if tc.wantErr != "" {
				if !errors.Is(err, ErrMetadataLimit) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Next: got %v, want %v with detail %q", err, ErrMetadataLimit, tc.wantErr)
				}

				if errors.Is(err, ErrInvalidHeader) {
					t.Fatalf("Next: a metadata limit should not be classified as an invalid header: %v", err)
				}

				return
			}

			if err != nil {
				t.Fatalf("Next: %v", err)
			}

			if hdr.Name != tc.wantName {
				t.Fatalf("name: got %q, want %q", hdr.Name, tc.wantName)
			}
		})
	}
}

func TestReadLargeMemberHeader(t *testing.T) {
	t.Parallel()

	// Member bodies are streamed and need not fit within either metadata limit.
	r, err := NewReader(strings.NewReader(GlobalHeader + rawMemberHeader("file", maxSize)))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	hdr, err := r.Next()
	if err != nil {
		t.Fatalf("read header: %v", err)
	}

	if hdr.Size != maxSize {
		t.Fatalf("member size: got %d, want %d", hdr.Size, int64(maxSize))
	}
}

func TestReaderModeField(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want uint32
	}{
		{"100000", 0},
		{"100644", 0o644},
		{"104755", 0o4755},
		{"102755", 0o2755},
		{"101000", 0o1000},
		{"4755", 0o4755},
		{"1000", 0o1000},
		{"", 0},
	} {
		archive := GlobalHeader + rawMemberHeaderWithMode("file", 0, tc.raw)

		r, err := NewReader(strings.NewReader(archive))
		if err != nil {
			t.Fatalf("new reader: %v", err)
		}

		hdr, err := r.Next()
		if err != nil {
			t.Fatalf("read header with mode %q: %v", tc.raw, err)
		}

		if hdr.Mode != tc.want {
			t.Errorf("mode field %q: got %#o, want %#o", tc.raw, hdr.Mode, tc.want)
		}
	}
}

func rawMemberHeader(name string, size int64) string {
	return rawMemberHeaderWithMode(name, size, "100644")
}

func rawMemberHeaderWithMode(name string, size int64, mode string) string {
	return fmt.Sprintf("%-16s%-12d%-6d%-6d%-8s%-10d%s", name, 0, 0, 0, mode, size, HeaderTerminator)
}

func TestReadGNUNameExtension(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/long_filenames_gnu.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	hdr, err := r.Next()
	if err != nil {
		t.Fatalf("read header with GNU extended filename: %v", err)
	}

	expectedName := "very_long_file_name_that_does_not_fit_into_name_field.txt"

	if hdr.Name != expectedName {
		t.Fatalf("name is %q instead of %q", hdr.Name, expectedName)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData := "content\n"
	if !bytes.Equal(data, []byte(expectedData)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data), expectedData)
	}

	hdr2, err := r.Next()
	if err != nil {
		t.Fatalf("read header with BSD extended filename: %v", err)
	}

	expectedName2 := "another_very_long_file_name_that_does_not_fit_into_name_field.txt"

	if hdr2.Name != expectedName2 {
		t.Fatalf("name is %q instead of %q", hdr2.Name, expectedName2)
	}

	data2, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData2 := "data\n"
	if !bytes.Equal(data2, []byte(expectedData2)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data2), expectedData2)
	}
}

func TestReadGNUNameExtensionDisabled(t *testing.T) {
	t.Parallel()

	r, err := NewReader(openFile(t, "testdata/long_filenames_gnu.a"))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	r.DisableGnuExtensions = true

	hdr, err := r.Next()
	if err != nil {
		t.Fatalf("read header with GNU extended filename: %v", err)
	}

	expectedName := "//"

	if hdr.Name != expectedName {
		t.Fatalf("name is %q instead of %q", hdr.Name, expectedName)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData := ("very_long_file_name_that_does_not_fit_into_name_field.txt/\n" +
		"another_very_long_file_name_that_does_not_fit_into_name_field.txt/\n")

	if !bytes.Equal(data, []byte(expectedData)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data), expectedData)
	}

	hdr2, err := r.Next()
	if err != nil {
		t.Fatalf("read header with BSD extended filename: %v", err)
	}

	expectedName2 := "/0"

	if hdr2.Name != expectedName2 {
		t.Fatalf("name is %q instead of %q", hdr2.Name, expectedName2)
	}

	data2, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData2 := "content\n"
	if !bytes.Equal(data2, []byte(expectedData2)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data2), expectedData2)
	}

	hdr3, err := r.Next()
	if err != nil {
		t.Fatalf("read header with BSD extended filename: %v", err)
	}

	expectedName3 := "/59"

	if hdr3.Name != expectedName3 {
		t.Fatalf("name is %q instead of %q", hdr3.Name, expectedName3)
	}

	data3, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read file content: %v", err)
	}

	expectedData3 := "data\n"
	if !bytes.Equal(data3, []byte(expectedData3)) {
		t.Fatalf("data mismatch: got %q instead of %q", string(data3), expectedData3)
	}
}

func TestInvalidGlobalHeader(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		input string
		cause error
	}{
		{"non-ar file content", nil},
		{"", io.EOF},
		{"!<ar", io.ErrUnexpectedEOF},
	} {
		_, err := NewReader(strings.NewReader(tc.input))
		if !errors.Is(err, ErrInvalidGlobalHeader) {
			t.Errorf("NewReader(%q): got %v, want %v", tc.input, err, ErrInvalidGlobalHeader)
		}

		if tc.cause != nil && !errors.Is(err, tc.cause) {
			t.Errorf("NewReader(%q): got %v, want underlying %v", tc.input, err, tc.cause)
		}
	}
}

func TestHeaderInputError(t *testing.T) {
	t.Parallel()

	inputErr := errors.New("input failed")

	_, err := NewReader(iotest.ErrReader(inputErr))
	if !errors.Is(err, inputErr) || errors.Is(err, ErrInvalidGlobalHeader) {
		t.Fatalf("NewReader: got %v, want only the underlying input error", err)
	}

	r, err := NewReader(io.MultiReader(strings.NewReader(GlobalHeader), iotest.ErrReader(inputErr)))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	_, err = r.Next()
	if !errors.Is(err, inputErr) || errors.Is(err, ErrInvalidHeader) {
		t.Fatalf("Next: got %v, want only the underlying input error", err)
	}
}

func TestInvalidHeaderParseCause(t *testing.T) {
	t.Parallel()

	header := []byte(rawMemberHeader("file", 0))
	header[nameFieldSize+modTimeFieldSize+uidFieldSize] = 'x'

	r, err := NewReader(strings.NewReader(GlobalHeader + string(header)))
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}

	_, err = r.Next()
	if !errors.Is(err, ErrInvalidHeader) || !strings.Contains(err.Error(), "parse gid") {
		t.Fatalf("Next: got %v, want invalid member header with GID detail", err)
	}

	var numErr *strconv.NumError
	if !errors.As(err, &numErr) {
		t.Fatalf("Next: error %v lost the underlying parse error", err)
	}
}

func openFile(tb testing.TB, filename string) *os.File {
	tb.Helper()

	f, err := os.Open(filename)
	if err != nil {
		tb.Fatalf("open: %v", err)
	}

	return f
}

func readFile(tb testing.TB, filename string) []byte {
	tb.Helper()

	data, err := os.ReadFile(filename)
	if err != nil {
		tb.Fatalf("read file: %v", err)
	}

	return data
}
