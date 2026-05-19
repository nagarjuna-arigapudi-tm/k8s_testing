package helm

import (
	"bufio"
	"bytes"
	"io"
)

// newBufioReader wraps a byte slice in a bufio.Reader so it satisfies
// the io.Reader interface expected by k8s YAML decoders.
func newBufioReader(data []byte) *bufio.Reader {
	return bufio.NewReader(bytes.NewReader(data))
}

// Ensure io.Reader is still in the import set even if other callers
// stop using it (cheap symbol so go vet stays quiet).
var _ io.Reader = (*bytes.Reader)(nil)
