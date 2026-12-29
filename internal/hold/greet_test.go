package hold

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// far is a side that says something at once, and takes what comes.
func greets(t *testing.T, says string, ends bool) (io.ReadWriteCloser, func() bool) {
	here, there := net.Pipe()
	over := make(chan struct{})
	go func() {
		io.WriteString(there, says)
		if ends {
			there.Close()
		}
		io.Copy(io.Discard, there)
		close(over)
	}()
	t.Cleanup(func() { here.Close(); there.Close() })
	return here, func() bool {
		synctest.Wait()
		select {
		case <-over:
			return true
		default:
			return false
		}
	}
}

func TestGreeted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const hi = `{"hold":1,"version":"0.3.1"}` + "\n"
		conn, closed := greets(t, "welcome to win-2\n"+hi+"more", false)
		got, err := Greeted(t.Context(), conn, 20*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour) // the limit is only for the greeting
		if closed() {
			t.Fatal("a good connection is closed")
		}
		r := bufio.NewReader(got)
		g, err := greeting(r)
		more := make([]byte, 4)
		io.ReadFull(r, more)
		if err != nil || g.Hold != 1 || string(more) != "more" {
			t.Errorf("read again: %+v, %q, %v", g, more, err)
		}
		if got.Close(); !closed() {
			t.Error("Close does not reach it")
		}

		began := time.Now()
		conn, closed = greets(t, "drip", false)
		if _, err := Greeted(t.Context(), conn, 20*time.Second); err == nil || !strings.Contains(err.Error(), "nothing has answered in 20 s") || time.Since(began) != 20*time.Second || !closed() {
			t.Errorf("one that hangs: %v after %s, closed: %v", err, time.Since(began), closed())
		}
		conn, closed = greets(t, "", true)
		if _, err := Greeted(t.Context(), conn, 20*time.Second); !errors.Is(err, io.EOF) || !closed() {
			t.Errorf("one that ends: %v", err)
		}
		ctx, stop := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, stop)
		conn, closed = greets(t, "", false)
		if _, err := Greeted(ctx, conn, 20*time.Second); !errors.Is(err, context.Canceled) || !closed() {
			t.Errorf("nobody waits any more: %v", err)
		}
	})
}

// What another way has needed before does not shorten the time in which this one has to greet.
func TestTheTimeOfAnotherWayDoesNotCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tries := 0
		times := DefaultTimes()
		c := Start(Asked{Times: times, In: strings.NewReader(""), Note: func(string) {}, Request: Request{Name: Name{Project: "shop", Job: "j1"}},
			Dial: func(context.Context) (io.ReadWriteCloser, error) {
				if tries++; tries == 1 {
					time.Sleep(times.First + time.Minute)
				}
				here, there := net.Pipe()
				there.Close()
				return here, nil
			}})
		began := time.Now()
		if e := c.Wait(); e.What != Away || tries < 5 || time.Since(began) < 2*times.First {
			t.Errorf("%+v after %d tries and %s", e, tries, time.Since(began))
		}
	})
}
