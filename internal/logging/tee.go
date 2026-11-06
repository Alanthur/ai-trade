package logging

import (
	"io"
	"os"
	"sync"
)

// TeeStdStreams redirects os.Stdout and os.Stderr through pipes that copy to
// both the original streams and w (typically a DailyWriter). Call the returned
// restore function on shutdown so pipe writers close and copy goroutines finish.
func TeeStdStreams(w io.Writer) (restore func(), err error) {
	if w == nil {
		return func() {}, nil
	}
	origOut, origErr := os.Stdout, os.Stderr

	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(io.MultiWriter(origOut, w), outR)
		_ = outR.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(io.MultiWriter(origErr, w), errR)
		_ = errR.Close()
	}()

	os.Stdout = outW
	os.Stderr = errW

	var once sync.Once
	restore = func() {
		once.Do(func() {
			_ = outW.Close()
			_ = errW.Close()
			wg.Wait()
			os.Stdout = origOut
			os.Stderr = origErr
		})
	}
	return restore, nil
}
