package ar

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultMaxGNUNameTableSize = 16 << 20 // 16 MiB
	defaultMaxBSDNameSize      = 1 << 20  // 1 MiB
)

// Reader allows to sequentially read ar files by first reading an entry's
// header using Next and then reading the full file content using Read.
type Reader struct {
	// DisableBSDExtensions disables parsing the BSD file format extensions. If
	// this is disabled, the file names and data of ar files written with BSD's
	// or macOS's ar program will be corrupt if a file name is longer than 16
	// characters.
	DisableBSDExtensions bool

	// DisableGnuExtensions disables parsing the System V/GNU file format. If
	// this is disabled, the file names and data of ar files written with the
	// GNU/binutils ar program will be corrupt if a file name is longer than 16
	// characters.
	DisableGnuExtensions bool

	// MaxGNUNameTableSize limits the size in bytes of a GNU long-name table.
	// Non-positive values use the default of 16 MiB.
	MaxGNUNameTableSize int

	// MaxBSDNameSize limits the size in bytes of a BSD extended name, including
	// any NUL padding. Non-positive values use the default of 1 MiB.
	MaxBSDNameSize int

	r             io.Reader
	remainingSize int64
	expectPadding bool
	headerBuffer  []byte
	gnuNameBuffer []byte
}

// NewReader creates a new ar file Reader.
func NewReader(r io.Reader) (*Reader, error) {
	// consume and check the global header
	globalHeaderBuffer := make([]byte, len(GlobalHeader))

	_, err := io.ReadFull(r, globalHeaderBuffer)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("read global header: %w: %w", ErrInvalidGlobalHeader, err)
		}

		return nil, fmt.Errorf("read global header: %w", err)
	}

	if !bytes.Equal(globalHeaderBuffer, []byte(GlobalHeader)) {
		return nil, fmt.Errorf("ar file starts with %q instead of %q: %w",
			string(globalHeaderBuffer), GlobalHeader, ErrInvalidGlobalHeader)
	}

	return &Reader{r: r, headerBuffer: make([]byte, HeaderSize)}, nil
}

// Next returns the header of the next file entry in the ar file and enables
// reading the corresponding body in subsequent Read calls. If Next is called
// before the previous file is completely read, the remaining bytes of the
// previous file will be skipped automatically. For seekable inputs, Next seeks
// past unread data when it can verify that the data exists.
func (r *Reader) Next() (*Header, error) {
	if r.remainingSize > 0 {
		n, err := skipMemberData(r.r, r.remainingSize)
		r.remainingSize -= n

		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}

			return nil, fmt.Errorf("skip unread member data: %w", err)
		}
	}

	if r.expectPadding {
		_, err := io.CopyN(io.Discard, r.r, 1)
		if errors.Is(err, io.EOF) {
			r.expectPadding = false

			return nil, io.EOF
		}

		if err != nil {
			return nil, fmt.Errorf("skip member padding: %w", err)
		}

		r.expectPadding = false
	}

	var hdr Header

	onDiskSize, err := r.parseHeader(&hdr)
	if err != nil {
		return nil, fmt.Errorf("parse header: %w", err)
	}

	r.remainingSize = hdr.Size

	// alignment includes any BSD extended name stored before the body.
	r.expectPadding = onDiskSize%2 != 0 //nolint:mnd

	return &hdr, nil
}

func skipMemberData(src io.Reader, size int64) (int64, error) {
	seeker, ok := src.(io.Seeker)
	if !ok {
		return io.CopyN(io.Discard, src, size)
	}

	start, err := seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return io.CopyN(io.Discard, src, size)
	}

	end, err := seeker.Seek(0, io.SeekEnd)
	if err != nil {
		// SeekEnd may be unsupported, and a failed seek may have moved the cursor.
		pos, err := seeker.Seek(0, io.SeekCurrent)
		if err != nil || pos != start {
			_, err = seeker.Seek(start, io.SeekStart)
			if err != nil {
				return 0, fmt.Errorf("restore position after failed end seek: %w", err)
			}
		}

		return io.CopyN(io.Discard, src, size)
	}

	// Seeking beyond EOF can succeed, so check the remaining length first.
	available := max(end-start, 0)
	if available < size {
		return available, io.ErrUnexpectedEOF
	}

	if available > size {
		_, err = seeker.Seek(start+size, io.SeekStart)
		if err != nil {
			return 0, fmt.Errorf("seek past unread member data: %w", err)
		}
	}

	return size, nil
}

// Read reads the file content of the entry whose header was previously read using Next.
func (r *Reader) Read(buffer []byte) (n int, err error) {
	if r.remainingSize == 0 {
		return 0, io.EOF
	}

	if int64(len(buffer)) > r.remainingSize {
		buffer = buffer[:r.remainingSize]
	}

	n, err = r.r.Read(buffer)
	r.remainingSize -= int64(n)

	if r.remainingSize > 0 && errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}

	return n, err
}

var (
	bsdExtendedNameRE = regexp.MustCompile(`^#1\/(\d+)$`)
	gnuExtendedNameRE = regexp.MustCompile(`^\/(\d+)$`)
)

// parseHeader returns the member size before removing any BSD extended name.
func (r *Reader) parseHeader(hdr *Header) (int64, error) {
	for {
		_, err := io.ReadFull(r.r, r.headerBuffer)
		if err != nil {
			return 0, fmt.Errorf("read header: %w", err)
		}

		err = parseTraditionalHeader(hdr, r.headerBuffer)
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrInvalidHeader, err)
		}

		if r.DisableGnuExtensions || hdr.Name != gnuExtendedFormatNameTable {
			break
		}

		err = r.readGNUNameTable(hdr.Size)
		if err != nil {
			return 0, err
		}
	}

	onDiskSize := hdr.Size
	if r.DisableBSDExtensions && r.DisableGnuExtensions {
		return onDiskSize, nil
	}

	return onDiskSize, r.parseExtendedName(hdr)
}

func (r *Reader) readGNUNameTable(size int64) error {
	limit := r.MaxGNUNameTableSize
	if limit <= 0 {
		limit = defaultMaxGNUNameTableSize
	}

	if size > int64(limit) {
		return fmt.Errorf("%w: GNU name table size %d exceeds limit %d", ErrMetadataLimit, size, limit)
	}

	r.gnuNameBuffer = make([]byte, size)

	_, err := io.ReadFull(r.r, r.gnuNameBuffer)
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}

		return fmt.Errorf("read GNU name table: %w", err)
	}

	if size%2 != 0 {
		_, err = io.CopyN(io.Discard, r.r, 1)
		if err != nil {
			return fmt.Errorf("skip GNU name table padding: %w", err)
		}
	}

	return nil
}

func (r *Reader) parseExtendedName(hdr *Header) error {
	bsdExtendedNameSize := bsdExtendedNameRE.FindStringSubmatch(hdr.Name)
	gnuExtendedNameOffset := gnuExtendedNameRE.FindStringSubmatch(hdr.Name)

	switch {
	case len(gnuExtendedNameOffset) == 2 && !r.DisableGnuExtensions:
		// lookup actual file name from the GNU file name lookup table
		if r.gnuNameBuffer == nil {
			return fmt.Errorf("%w: encountered name reference without prior name table declaration", ErrInvalidHeader)
		}

		nameOffset, err := strconv.Atoi(gnuExtendedNameOffset[1])
		if err != nil {
			return fmt.Errorf("%w: parse GNU extended name offset: %w", ErrInvalidHeader, err)
		}

		if nameOffset < 0 {
			return fmt.Errorf("%w: invalid GNU name table offset: %d", ErrInvalidHeader, nameOffset)
		}

		if nameOffset >= len(r.gnuNameBuffer) {
			return fmt.Errorf(
				"%w: GNU name table offset %d out of bounds for table of size %d",
				ErrInvalidHeader, nameOffset, len(r.gnuNameBuffer))
		}

		// determine end of file name
		terminatorIndex := bytes.Index(r.gnuNameBuffer[nameOffset:], []byte{'\n'})
		if terminatorIndex < 0 {
			terminatorIndex = len(r.gnuNameBuffer) - nameOffset
		}

		hdr.Name = string(r.gnuNameBuffer[nameOffset : nameOffset+terminatorIndex])
	case len(bsdExtendedNameSize) == 2 && !r.DisableBSDExtensions:
		// read actual file name from the beginning of the data section in BSD style
		actualNameSize, err := strconv.ParseInt(bsdExtendedNameSize[1], 10, 64)
		if err != nil {
			return fmt.Errorf("%w: parse BSD extended name size: %w", ErrInvalidHeader, err)
		}

		if actualNameSize > hdr.Size {
			return fmt.Errorf("%w: BSD extended name size %d exceeds member size %d", ErrInvalidHeader, actualNameSize, hdr.Size)
		}

		limit := r.MaxBSDNameSize
		if limit <= 0 {
			limit = defaultMaxBSDNameSize
		}

		if actualNameSize > int64(limit) {
			return fmt.Errorf("%w: BSD extended name size %d exceeds limit %d", ErrMetadataLimit, actualNameSize, limit)
		}

		nameBuffer := make([]byte, actualNameSize)

		_, err = io.ReadFull(r.r, nameBuffer)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}

			return fmt.Errorf("read BSD extended name: %w", err)
		}

		hdr.Size -= actualNameSize // correct file size
		hdr.Name = strings.TrimRight(string(nameBuffer), "\x00")
	}

	if !r.DisableGnuExtensions {
		hdr.Name = strings.TrimSuffix(hdr.Name, "/")
	}

	return nil
}

func parseTraditionalHeader(hdr *Header, rawHeader []byte) (err error) {
	if len(rawHeader) != HeaderSize {
		return fmt.Errorf("parsing header requires %d bytes instead of %d",
			HeaderSize, len(rawHeader))
	}

	// check if header ends with the correct byte sequence
	if !bytes.Equal(rawHeader[HeaderSize-len(HeaderTerminator):], []byte(HeaderTerminator)) {
		return fmt.Errorf("unexpected header terminator: %q",
			string(rawHeader[HeaderSize-len(HeaderTerminator):]))
	}

	offset := 0

	hdr.Name = unpackString(rawHeader[offset : offset+nameFieldSize])
	offset += nameFieldSize

	rawModTime, err := unpackUint64(rawHeader[offset : offset+modTimeFieldSize])
	if err != nil {
		return fmt.Errorf("parse mod time: %w", err)
	}

	hdr.ModTime = time.Unix(rawModTime, 0)
	offset += modTimeFieldSize

	uid, err := unpackUint64(rawHeader[offset : offset+uidFieldSize])
	if err != nil {
		return fmt.Errorf("parse uid: %w", err)
	}

	hdr.UID = uid
	offset += uidFieldSize

	gid, err := unpackUint64(rawHeader[offset : offset+gidFieldSize])
	if err != nil {
		return fmt.Errorf("parse gid: %w", err)
	}

	hdr.GID = gid
	offset += gidFieldSize

	hdr.Mode, err = unpackMode(rawHeader[offset : offset+modeFieldSize])
	if err != nil {
		return fmt.Errorf("parse mode: %w", err)
	}

	offset += modeFieldSize

	hdr.Size, err = unpackUint64(rawHeader[offset : offset+sizeFieldSize])
	if err != nil {
		return fmt.Errorf("parse file size: %w", err)
	}

	if hdr.Size < 0 {
		return fmt.Errorf("negative file size: %d", hdr.Size)
	}

	return nil
}

func unpackUint64(field []byte) (int64, error) {
	fieldString := extractFromByteField(field)
	if fieldString == "" {
		return 0, nil // GNU file name lookup tables leave the field empty
	}

	return strconv.ParseInt(fieldString, 10, 64)
}

func unpackMode(field []byte) (uint32, error) {
	octalStr := extractFromByteField(field)
	if octalStr == "" {
		return 0, nil // GNU file name lookup tables leave the field empty
	}

	i, err := strconv.ParseUint(octalStr, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("parse int: %w", err)
	}

	return uint32(i) & unixPermissionMask, nil
}

func unpackString(field []byte) string {
	return extractFromByteField(field)
}

func extractFromByteField(field []byte) string {
	return strings.TrimRight(string(field), " ")
}
