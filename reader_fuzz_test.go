package ar

import (
	"bytes"
	"io"
	"testing"
)

func FuzzReader(f *testing.F) {
	for _, path := range []string{
		"testdata/even_file_sizes.a",
		"testdata/uneven_file_sizes.a",
		"testdata/long_filename_bsd.a",
		"testdata/long_filenames_gnu.a",
	} {
		data := readFile(f, path)
		f.Add(data, int64(-1)) // Read the whole member.
		f.Add(data, int64(0))  // Skip the member.
		f.Add(data, int64(1))  // Read part of the member, then skip the rest.
	}

	f.Add([]byte(GlobalHeader+rawMemberHeader("file", -1)), int64(-1))
	f.Add([]byte(GlobalHeader+rawMemberHeader("file", 4)+"ab"), int64(-1))

	f.Fuzz(func(t *testing.T, data []byte, readLimit int64) {
		src := bytes.NewReader(data)

		r, err := NewReader(src)
		if err != nil {
			return
		}

		// No metadata in this input can be larger than the input itself. Avoid
		// repeated large allocations for mutated size fields.
		r.MaxGNUNameTableSize = min(len(data), defaultMaxGNUNameTableSize)
		r.MaxBSDNameSize = min(len(data), defaultMaxBSDNameSize)

		for {
			before := src.Len()

			hdr, err := r.Next()
			if err != nil {
				return
			}

			if src.Len() >= before {
				t.Fatal("Next returned a header without consuming input")
			}

			if hdr.Size < 0 {
				t.Fatalf("Next returned a negative member size: %d", hdr.Size)
			}

			var (
				want           = hdr.Size
				body io.Reader = r
			)

			if readLimit >= 0 && readLimit < want {
				want = readLimit
				body = io.LimitReader(r, readLimit)
			}

			n, err := io.Copy(io.Discard, body)
			if n > want || (err == nil && n != want) {
				t.Fatalf("read %d bytes with error %v, want %d bytes or an error", n, err, want)
			}

			if err != nil {
				return
			}
		}
	})
}
