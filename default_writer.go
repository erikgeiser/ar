package ar

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

type defaultWriter struct {
	w                   io.Writer
	currentHeader       *Header
	currentBuffer       *bytes.Buffer
	emittedGlobalHeader bool
	remainingBytes      int64
}

var _ Writer = &defaultWriter{}

func (w *defaultWriter) WriteHeader(hdr *Header) error {
	header := *hdr

	raw, err := encodeHeader(&header)
	if err != nil {
		return err
	}

	err = ensureGlobalHeader(w.w, &w.emittedGlobalHeader)
	if err != nil {
		return err
	}

	// ensure that the previous entry is completely finished and padding is
	// applied
	err = w.finalizeEntry()
	if err != nil {
		return fmt.Errorf("finalize previous entry: %w", err)
	}

	w.currentHeader = &header

	if header.Size == UnknownSize { // auto-correcting (buffered) mode
		// prepare a buffer for the data and flush it later in the next
		// finalizeEntry call together with the corrected header
		w.currentBuffer = &bytes.Buffer{}

		return nil
	}

	// in direct mode the file size has to be tracked but no buffer is needed
	w.currentBuffer = nil
	w.remainingBytes = header.Size

	return writeHeader(w.w, raw, &header)
}

func (w *defaultWriter) Write(data []byte) (int, error) {
	if w.currentHeader == nil {
		return 0, errors.New("writing data without header")
	}

	// in auto-correcting mode the data is buffered until the size is known
	if w.currentHeader.Size == UnknownSize {
		return w.currentBuffer.Write(data)
	}

	if int64(len(data)) > w.remainingBytes {
		return 0, fmt.Errorf(
			"writing %d bytes when only %d bytes remain for file %s of size %d: %w",
			len(data), w.remainingBytes, w.currentHeader.Name,
			w.currentHeader.Size, ErrWriteTooLong)
	}

	// in direct mode the header is already flushed and the data can be written
	// directly without buffering while keeping tracks of the number of bytes
	// written compared to the advertised file size
	n, err := w.w.Write(data)

	w.remainingBytes -= int64(n)
	if err != nil {
		return n, fmt.Errorf("writing file content: %w", err)
	}

	if n > 0 && w.remainingBytes == 0 {
		return n, writePadding(w.w, w.currentHeader.Size)
	}

	return n, nil
}

func (w *defaultWriter) finalizeEntry() error {
	if w.currentHeader == nil {
		return nil
	}

	switch w.currentHeader.Size {
	case UnknownSize: // auto-correcting (buffered) mode
		header := *w.currentHeader
		header.Size = int64(w.currentBuffer.Len())

		raw, err := encodeHeader(&header)
		if err != nil {
			return fmt.Errorf("encoding previous header: %w", err)
		}

		// now we can flush the corrected header and buffer
		err = writeHeader(w.w, raw, &header)
		if err != nil {
			return fmt.Errorf("flushing previous header: %w", err)
		}

		_, err = io.Copy(w.w, w.currentBuffer)
		if err != nil {
			return fmt.Errorf("flushing previous file content: %w", err)
		}

		err = writePadding(w.w, header.Size)
		if err != nil {
			return err
		}
	default: // direct mode
		// check if the advertised file size was written
		if w.remainingBytes > 0 {
			return fmt.Errorf(
				"%d bytes missing for file %s of size %d: %w",
				w.remainingBytes, w.currentHeader.Name,
				w.currentHeader.Size, ErrWriteTooShort)
		}
	}

	// entry is finished, reset the state
	w.currentHeader = nil
	w.currentBuffer = nil

	return nil
}

func (w *defaultWriter) Close() error {
	err := ensureGlobalHeader(w.w, &w.emittedGlobalHeader)
	if err != nil {
		return err
	}

	return w.finalizeEntry()
}
