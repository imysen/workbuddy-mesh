package worker

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestProviderIdleExcludesDownstreamTime(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	rd, wr := io.Pipe()
	defer rd.Close()
	defer wr.Close()
	go func() { <-ctx.Done(); _ = wr.CloseWithError(context.Cause(ctx)) }()
	go func() { _, _ = wr.Write([]byte("ab")) }()
	r := idleReader{rd, 100 * time.Millisecond, cancel}
	buf := make([]byte, 1)
	for i := 0; i < 2; i++ {
		if n, err := r.Read(buf); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if i == 0 {
			time.Sleep(150 * time.Millisecond)
		}
	}
	if _, err := r.Read(buf); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
