package relay

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"

	"github.com/neozmmv/silk/internal/proto"
)

const (
	// maxQueuedFrames and maxQueuedBytes bound what the relay holds in
	// memory for one peer that receives slower than others send to it.
	maxQueuedFrames = 1024
	maxQueuedBytes  = 1 << 20 // 1 MiB

	// frameOverhead is added to every frame's size when rate limiting, so
	// that a flood of tiny frames is not free.
	frameOverhead = 64
)

// errPeerDead ends a connection that stopped answering.
var errPeerDead = errors.New("relay: peer stopped responding")

// peer is one authenticated connection.
//
// Many goroutines may send to the same peer, but only its write loop touches
// the network. Everyone else drops frames in a queue and moves on, so a slow
// peer never makes the peers sending to it wait.
type peer struct {
	conn    *websocket.Conn
	limiter *rate.Limiter

	queue       chan []byte
	queuedBytes atomic.Int64

	// lastRead is when the last frame arrived, in Unix nanoseconds.
	lastRead atomic.Int64
}

func newPeer(conn *websocket.Conn, limiter *rate.Limiter) *peer {
	p := &peer{
		conn:    conn,
		limiter: limiter,
		queue:   make(chan []byte, maxQueuedFrames),
	}
	p.lastRead.Store(time.Now().UnixNano())
	return p
}

// enqueue schedules a frame to be written and never blocks. It reports false
// if the frame was dropped because the queue is full. Dropping is fine: the
// payloads are QUIC packets, which QUIC resends, as on any congested network.
func (p *peer) enqueue(f proto.Frame) (bool, error) {
	data, err := proto.Encode(f)
	if err != nil {
		return false, fmt.Errorf("encode frame: %w", err)
	}
	size := int64(len(data))
	if p.queuedBytes.Add(size) > maxQueuedBytes {
		p.queuedBytes.Add(-size)
		return false, nil
	}
	select {
	case p.queue <- data:
		return true, nil
	default:
		p.queuedBytes.Add(-size)
		return false, nil
	}
}

// writeLoop sends queued frames, in order, until ctx ends or a write fails.
func (p *peer) writeLoop(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case data := <-p.queue:
			err := p.write(ctx, data)
			p.queuedBytes.Add(-int64(len(data)))
			if err != nil {
				return err
			}
		}
	}
}

func (p *peer) write(ctx context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := p.conn.Write(ctx, websocket.MessageBinary, data); err != nil {
		return fmt.Errorf("write frame: %w", err)
	}
	return nil
}

// read returns the next frame, slowing down peers over their rate limit.
// Not reading makes TCP push back on the sender, so nothing is lost.
func (p *peer) read(ctx context.Context) (proto.Frame, error) {
	frame, size, err := readFrame(ctx, p.conn)
	if err != nil {
		return nil, err
	}
	p.lastRead.Store(time.Now().UnixNano())
	if err := p.limiter.WaitN(ctx, size+frameOverhead); err != nil {
		return nil, fmt.Errorf("rate limit: %w", err)
	}
	return frame, nil
}

// keepAlive pings the peer until ctx ends, and returns errPeerDead when it
// stops responding. Without this, a peer that loses its network without
// closing the connection would look connected for a very long time.
//
// These are WebSocket pings, which every client library answers on its own.
func (p *peer) keepAlive(ctx context.Context, interval, timeout time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		start := time.Now()
		pingCtx, cancel := context.WithTimeout(ctx, timeout)
		err := p.conn.Ping(pingCtx)
		cancel()
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// The pong may be stuck behind data we are reading slowly because
		// of the rate limit. A peer that sent something is still alive.
		if p.lastRead.Load() >= start.UnixNano() {
			continue
		}
		return fmt.Errorf("%w: %v", errPeerDead, err)
	}
}
