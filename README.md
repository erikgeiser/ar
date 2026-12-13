<p align="center">
  <h1 align="center"><b>ar</b></h1>
  <p align="center"><i>The Unix ar archive library for Go</i></p>
  <p align="center">
    <a href="https://pkg.go.dev/github.com/erikgeiser/ar"><img alt="Go Doc" src="https://img.shields.io/badge/godoc-reference-blue.svg?style=for-the-badge"></a>
    <a href="https://github.com/erikgeiser/ar/actions?workflow=Tests"><img alt="GitHub Action: Tests" src="https://img.shields.io/github/actions/workflow/status/erikgeiser/ar/tests.yml?branch=main&label=Tests&style=for-the-badge"></a>
    <a href="https://github.com/erikgeiser/ar/actions?workflow=Check"><img alt="GitHub Action: Check" src="https://img.shields.io/github/actions/workflow/status/erikgeiser/ar/check.yml?branch=main&label=Check&style=for-the-badge"></a>
    <a href="/LICENSE"><img alt="Software License" src="https://img.shields.io/badge/license-MIT-brightgreen.svg?style=for-the-badge"></a>
  </p>
</p>

This library provides a reader and a writer for Unix `ar` archives. The API is
heavily inspired by the `tar` module from Go's standard library. The following
features set the library apart from other Go `ar` libraries such as
[github.com/blakesmith/ar](https://github.com/blakesmith/ar):

- **Automatic file size determination:** Add files without knowing their size
  beforehand. This is useful when compressing the files on the fly while writing
  them to an `ar` archive by stacking multiple `io.Writer`s.
- **Support for long file names:** The traditional `ar` format has a file name
  size limit of 16 characters. Multiple extensions have been created to work
  around this. `io.Writer` writes long archive names in BSD style and
  `io.Reader` supports BSD and System V/GNU style.
- **Robust `io.Reader`/`io.Writer` APIs:** Files can be written in multiple
  `Write` calls and they can be read in multiple `Read` calls.

## Reader

The `ar` Reader can read traditional, BSD-style and System V/GNU-style archives.
Symbol lookup tables are currently not supported.

```go
arReader, err := ar.NewReader(file)
if err != nil {
  return err
}

// read file header and setup reader to provide the file content
header, err := arReader.Next()
if err != nil {
  return err
}

// read the file content that belongs to the header that was returned by the
// previous Next() call (io.ReadAll calls arReader.Read)
content, err := io.ReadAll(arReader)
if err != nil {
  return err
}
```

## Writer

The `ar` writer supports automatic file size determination. Consider the
following example, where a file is gzip compressed on the fly. Since the final
size of the compressed file is not known until after it is written, the `Size`
field of the `ar` header is set to `ar.UnknownSize` to enable automatic file
size determination.

```go
arWriter := NewWriter(file)

// write a file header for the compressed data while signaling that the file
// size needs to be automatically determined using the UnknownSize constant
err := arWriter.WriteHeader(&Header{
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

_, err = io.Copy(gzipWriter, largeFile)
if err != nil {
  return err
}

err = gzipWriter.Close()
if err != nil {
  return err
}

err = arWriter.Close()
if err != nil {
  return err
}
```

### Tips

When adding actual files to the `ar` archive, the header can be easily populated
using the helper functions `NewHeaderFromFile` and `NewHeaderFromFileInfo`.
`WriteHeader` copies the header, so you can reuse it for later entries.

If writing to the underlying output fails, discard the archive rather than
retrying or resuming it. Check the error from `Close`, too: when writing an
entry of unknown size to a non-seekable output, buffered data may not reach the
output until the next `WriteHeader` or `Close` call. `Close` does not close,
flush, or sync the underlying output. If you need disk durability, call
`file.Sync()` yourself after the archive writer closes successfully.

### Caveats for automatic file size determination:

- A regular `*os.File` or another writer that supports `Seek` and `WriteAt` lets
  the writer patch the size without buffering the member.
- Other outputs, including pipes and devices such as `/dev/null`, buffer members
  of unknown size in memory until the next `WriteHeader` or `Close` call.
  Members with a known size are written directly.

### Long file names

If a file name has more than 16 characters, it will be written in BSD-style
which can also be read by the GNU/binutils `ar` tool.
