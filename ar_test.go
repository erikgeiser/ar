//nolint:errcheck
package ar

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"
	"time"
)

func TestNewHeaderFromFileInfoMode(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"setuid": {Mode: 0o751 | fs.ModeSetuid},
		"setgid": {Mode: 0o750 | fs.ModeSetgid},
		"sticky": {Mode: 0o755 | fs.ModeSticky},
	}

	for name, want := range map[string]uint32{"setuid": 0o4751, "setgid": 0o2750, "sticky": 0o1755} {
		info, err := fs.Stat(files, name)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}

		if got := NewHeaderFromFileInfo(info).Mode; got != want {
			t.Errorf("mode for %s: got %#o, want %#o", name, got, want)
		}
	}
}

func ExampleNewWriter() {
	// Open a file to copy into the archive.
	f, err := os.Open("testdata/first_even")
	if err != nil {
		panic(err)
	}
	defer f.Close()

	var buffer bytes.Buffer

	arWriter := NewWriter(&buffer)

	stat, err := f.Stat()
	if err != nil {
		panic(err)
	}

	// write file header based on the file's stat
	err = arWriter.WriteHeader(NewHeaderFromFileInfo(stat))
	if err != nil {
		panic(err)
	}

	// write the file body (io.Copy uses arWriter.Write)
	_, err = io.Copy(arWriter, f)
	if err != nil {
		panic(err)
	}

	// make sure everything is written to the archive
	err = arWriter.Close()
	if err != nil {
		panic(err)
	}

	// Read back the member header from the finished archive.
	arReader, err := NewReader(&buffer)
	if err != nil {
		panic(err)
	}

	member, err := arReader.Next()
	if err != nil {
		panic(err)
	}

	fmt.Printf("Archived %s (%d bytes)\n", member.Name, member.Size)
	// Output: Archived first_even (16 bytes)
}

func ExampleWriter_WriteHeader_unknownSize() {
	// setup temporary ar file
	f, err := os.CreateTemp("", "ar_example")
	if err != nil {
		panic(err)
	}

	defer os.Remove(f.Name())
	defer f.Close()

	data := []byte("compressible data: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")

	// write ar into a file such that the file size can be automatically
	// determined without buffering the file's data
	arWriter := NewWriter(f)

	// write a file header for the compressed data while signaling that the file
	// size needs to be automatically determined using the UnknownSize constant
	err = arWriter.WriteHeader(&Header{
		Name:    "data.gz",
		ModTime: time.Now(),
		Mode:    0o644,
		Size:    UnknownSize,
	})
	if err != nil {
		panic(err)
	}

	// write compressed data
	gzipWriter := gzip.NewWriter(arWriter)

	_, err = gzipWriter.Write(data)
	if err != nil {
		panic(err)
	}

	err = gzipWriter.Close()
	if err != nil {
		panic(err)
	}

	err = arWriter.Close()
	if err != nil {
		panic(err)
	}

	// Read back the header to check that the size was filled in.
	_, err = f.Seek(0, io.SeekStart)
	if err != nil {
		panic(err)
	}

	arReader, err := NewReader(f)
	if err != nil {
		panic(err)
	}

	member, err := arReader.Next()
	if err != nil {
		panic(err)
	}

	fmt.Printf("%s: compressed size recorded: %t\n", member.Name, member.Size > 0 && member.Size != UnknownSize)
	// Output: data.gz: compressed size recorded: true
}

func ExampleNewReader() {
	f, err := os.Open("testdata/even_file_sizes.a")
	if err != nil {
		panic(err)
	}
	defer f.Close()

	arReader, err := NewReader(f)
	if err != nil {
		panic(err)
	}

	// read file header and setup reader to provide the file content
	header, err := arReader.Next()
	if err != nil {
		panic(err)
	}

	fmt.Println(header.Name + ":")

	// read the file content that belongs to the header that was returned by the
	// previous Next() call (io.ReadAll calls arReader.Read)
	content, err := io.ReadAll(arReader)
	if err != nil {
		panic(err)
	}

	fmt.Print(string(content))

	// Output:
	// first_even:
	// even file size!
}
