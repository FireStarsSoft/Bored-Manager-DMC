package controller

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/store"
)

// Serve works until ctx ends. Then it says Bye to everybody, stores the state for the last time and returns the error of that. It
// closes l. All that decides runs in the goroutine that calls it.
func (c *Controller) Serve(ctx context.Context, l net.Listener) error {
	var door sync.WaitGroup
	door.Go(func() { c.accept(l) })
	c.all.Go(c.answerReads)

	tick := time.NewTicker(c.o.Conf.Timing.Tick)
	defer tick.Stop()
	c.owe(store.Event{Time: c.o.Now().UTC().Round(0), What: "start", Text: c.o.Version + c.began})
	c.tick(c.unsaved) // an error is in Now.Trouble, for everybody to see; without a disk nobody gets a seat, but all can look
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case f := <-c.deciding:
			f()
		case <-tick.C:
			c.tick(c.unsaved)
		}
	}

	l.Close()
	door.Wait()
	close(c.over) // each connection says Bye when it sees this
	// One whose lines nobody takes does not see it. It is closed all the same.
	defer time.AfterFunc(farewell, c.hangUp).Stop()
	c.owe(store.Event{Time: c.o.Now().UTC().Round(0), What: "stop"})
	err := c.tick(true)
	for _, s := range c.spans {
		c.flush(s)
	}
	c.all.Wait()
	return err
}

// accept takes connections until the listener is closed.
func (c *Controller) accept(l net.Listener) {
	for {
		conn, err := l.Accept()
		switch {
		case err == nil:
			c.connect(conn, noGate)
		case errors.Is(err, net.ErrClosed):
			return
		default: // such as too many open files: that passes, and the seats of all others are still needed
			c.o.Log("cannot take a connection: " + err.Error())
			time.Sleep(time.Second)
		}
	}
}

// answerReads runs the read commands of all connections, one after the other. With several goroutines it would only be a little
// faster.
func (c *Controller) answerReads() {
	for {
		select {
		case f := <-c.reading:
			f()
		case <-c.over:
			return
		}
	}
}

// on lets the goroutine behind ch run f, and returns when that is done. It is false when that goroutine has ended.
func (c *Controller) on(ch chan func(), f func()) bool {
	done := make(chan struct{})
	select {
	case ch <- func() { defer close(done); f() }:
		<-done
		return true
	case <-c.over:
		return false
	}
}
