package runner

import "bytes"

// maxOutputBytes is the most a process may print to stdout, and also to stderr.
// 1 MB of logs can grow to about 6 MB when special characters are escaped in JSON.
const maxOutputBytes = 10 * 1024 * 1024

// limitedBuffer collects output and calls stop when there is too much.
//
// The buffer is not embedded, because io.Copy would then use its ReadFrom method
// and skip the check in Write.
type limitedBuffer struct {
	data     bytes.Buffer
	stop     func()
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > maxOutputBytes {
		b.exceeded = true
		b.stop()
		return 0, ErrOutputTooLarge
	}
	return b.data.Write(p)
}
