package main

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	eventLogQueueSize     = 4096
	eventLogFlushInterval = 100 * time.Millisecond
)

type asyncEventLogger struct {
	f         *os.File
	ch        chan []byte
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	dropped   atomic.Uint64
}

func newAsyncEventLogger(path string) (*asyncEventLogger, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	l := &asyncEventLogger{
		f:    f,
		ch:   make(chan []byte, eventLogQueueSize),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go l.run()
	return l, nil
}

func (l *asyncEventLogger) run() {
	defer close(l.done)
	bw := bufio.NewWriterSize(l.f, 64*1024)
	ticker := time.NewTicker(eventLogFlushInterval)
	defer ticker.Stop()

	writeLine := func(line []byte) {
		if _, err := bw.Write(line); err != nil {
			log.Print(err)
		}
	}

	for {
		select {
		case <-l.stop:
			for {
				select {
				case line := <-l.ch:
					writeLine(line)
				default:
					if err := bw.Flush(); err != nil {
						log.Print(err)
					}
					return
				}
			}
		case line := <-l.ch:
			writeLine(line)
			if len(l.ch) == 0 {
				if err := bw.Flush(); err != nil {
					log.Print(err)
				}
			}
		case <-ticker.C:
			if bw.Buffered() > 0 {
				if err := bw.Flush(); err != nil {
					log.Print(err)
				}
			}
		}
	}
}

func (l *asyncEventLogger) Log(v map[string]any) {
	if l == nil || v == nil {
		return
	}
	select {
	case <-l.stop:
		return
	default:
	}
	v["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(v)
	if err != nil {
		log.Print(err)
		return
	}
	raw = append(raw, '\n')
	select {
	case <-l.stop:
		return
	case l.ch <- raw:
	default:
		l.dropped.Add(1)
	}
}

func (l *asyncEventLogger) Close() error {
	if l == nil {
		return nil
	}
	var closeErr error
	l.closeOnce.Do(func() {
		close(l.stop)
		<-l.done
		closeErr = l.f.Close()
	})
	return closeErr
}
