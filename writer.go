package ar

import (
	"fmt"
	"io"
	"os"
	"strconv"
)

// Writer allows for sequential writing of an ar file by consecutively writing
// each file's header using WriteHeader and body using one or more calls to
// Write. Remember to call Close after finishing the last entry. If the
// underlying output returns an error, discard the archive instead of retrying
// or continuing to use the Writer.
type Writer interface {
	// WriteHeader writes the file entry header and if necessary the global ar
	// header. By setting Header.Size == UnknownSize, the file size will be
	// auto-corrected. File names longer than 16 characters will be written
	// using BSD file name extension. The Writer takes a copy of the header;
	// callers may reuse it after WriteHeader returns. If header validation fails,
	// WriteHeader returns an error without writing any output.
	WriteHeader(header *Header) error

	// Write writes the actual file content corresponding to the file header that
	// was previously written using WriteHeader. An ar file can be written in
	// multiple consecutive Write calls. For a known-size member, the Write
	// that completes its body also writes any required alignment byte. The
	// returned count is for data only, and may be positive even on error.
	Write(data []byte) (int, error)

	// Close finishes writing the archive. If no members have been written, it
	// writes the global header for an empty archive. It does not close, flush,
	// or sync the underlying output.
	Close() error
}

// NewWriter creates a new ar Writer that supports optional automatic file size
// correction (see Header.Size). It can update the size in the preceding header
// without buffering the data if the output is a regular *os.File or another
// writer that supports Seek and WriteAt. Other outputs buffer members of
// unknown size in memory.
func NewWriter(w io.Writer) Writer {
	if f, ok := w.(*os.File); ok {
		// Pipes and devices have these methods too, but may not support seeking
		// or writing at an offset.
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return &defaultWriter{w: w}
		}
	}

	if f, ok := w.(fileLike); ok {
		return &fileWriter{f: f}
	}

	return &defaultWriter{w: w}
}

func ensureGlobalHeader(w io.Writer, emitted *bool) error {
	if *emitted {
		return nil
	}

	n, err := w.Write([]byte(GlobalHeader))
	if err != nil {
		return err
	}

	if n != len(GlobalHeader) {
		return io.ErrShortWrite
	}

	*emitted = true

	return nil
}

// encodeHeader validates and builds the fixed-size header without writing output.
func encodeHeader(hdr *Header) ([HeaderSize]byte, error) {
	var raw [HeaderSize]byte

	name := hdr.Name
	nameSize := 0

	if hdr.hasExtendedName() {
		nameSize = hdr.extendedNameSize()
		name = bsdExtendedFormatPrefix + strconv.Itoa(nameSize)
	}

	size := hdr.Size

	switch {
	case size == UnknownSize:
		// The actual size, including any extended name, is set at finalization.
		size = maxSize
	case size < 0:
		return raw, fmt.Errorf("%w: negative file size: %d", ErrInvalidHeader, size)
	case size > maxSize-int64(nameSize):
		return raw, fmt.Errorf("%w: file size %d plus %d name bytes exceeds %d", ErrInvalidHeader, size, nameSize, int64(maxSize))
	default:
		size += int64(nameSize)
	}

	if hdr.Mode&^unixPermissionMask != 0 {
		return raw, fmt.Errorf("%w: file mode %#o includes non-permission bits", ErrInvalidHeader, hdr.Mode)
	}

	var offset int

	for _, field := range []struct {
		name  string
		value string
		width int
	}{
		{"file name", name, nameFieldSize},
		{"mod time", strconv.FormatInt(hdr.ModTime.Unix(), 10), modTimeFieldSize},
		{"UID", strconv.FormatInt(hdr.UID, 10), uidFieldSize},
		{"GID", strconv.FormatInt(hdr.GID, 10), gidFieldSize},
		{"file mode", strconv.FormatUint(uint64(unixRegularFileMode|hdr.Mode), 8), modeFieldSize},
		{"file size", strconv.FormatInt(size, 10), sizeFieldSize},
	} {
		err := packString(raw[offset:offset+field.width], field.value)
		if err != nil {
			return raw, fmt.Errorf("%w: pack %s: %w", ErrInvalidHeader, field.name, err)
		}

		offset += field.width
	}

	copy(raw[offset:], HeaderTerminator)

	return raw, nil
}

func writeHeader(w io.Writer, raw [HeaderSize]byte, hdr *Header) error {
	_, err := w.Write(raw[:])
	if err != nil {
		return fmt.Errorf("write member header: %w", err)
	}

	if hdr.hasExtendedName() {
		// add the extended name at the beginning of the content.
		_, err = w.Write(hdr.extendedNameBytes())
		if err != nil {
			return fmt.Errorf("write BSD extended file name: %w", err)
		}
	}

	return nil
}

// writePadding aligns a member to an even offset. The BSD extended names
// emitted by this package have even length, so the body and member sizes
// require the same padding.
func writePadding(w io.Writer, size int64) error {
	if size%2 == 0 {
		return nil
	}

	n, err := w.Write([]byte{padding})
	if err == nil && n != 1 {
		err = io.ErrShortWrite
	}

	if err != nil {
		return fmt.Errorf("add alignment byte: %w", err)
	}

	return nil
}

func packString(field []byte, value string) error {
	if len(value) > len(field) {
		return fmt.Errorf("%d byte value %q is too large for %d byte field", len(value), value, len(field))
	}

	copy(field, value)

	for i := len(value); i < len(field); i++ {
		field[i] = ' '
	}

	return nil
}
