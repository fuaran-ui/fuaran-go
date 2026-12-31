package serverdriven

import (
	"sync"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// One live connection binds a Session to a Channel. On each inbound event it
// steps the driver, advances the op sequence, and pushes a Frame when the step
// produced ops. A rejected step pushes nothing and leaves the session
// unchanged — the reject is surfaced through the OnReject sink. The connection
// owns the connection's mutable session (a connection is inherently stateful —
// one evolving tree).

// DefaultReplayBufferCapacity bounds the per-connection reconnect-replay
// buffer, in frames. At capacity the OLDEST frame is evicted, so a
// never-reconnecting client cannot grow server memory without limit; a client
// reconnecting from behind the retained window gets a partial replay.
const DefaultReplayBufferCapacity = 512

// Connection drives one Session through one Channel, buffering frames for
// reconnect-replay.
//
// IT SERIALISES ITS OWN INBOUND PATH. The package comment used to say "a real
// transport serialises a connection's inbound events" and leave it there, which
// was not true of the transport shipped beside it: the SSE companion POST is an
// ordinary HTTP handler, so every inbound event arrives on net/http's own
// goroutine for that request while the streaming response is written from a
// different one. Two rapid clicks then had Handle → Step → Push racing itself
// over the session tree, the sequence counter, the replay buffer and the
// ResponseWriter — interleaved SSE bytes, a lost or duplicated seq, a torn
// tree. A documentation sentence cannot fix that, because the host cannot
// serialise what net/http hands it in parallel.
//
// So the mutex lives here, at the one point that owns all four pieces of shared
// state. Handle and Resync take it; Sequence and Session read under it. The
// session's own "not safe for concurrent Step" contract is unchanged — this is
// what makes it hold.
type Connection struct {
	connID        string
	session       *Session
	channel       Channel
	mu            sync.Mutex
	seq           int
	buffer        []Frame
	bufferHead    int
	bufferCount   int
	bufferCap     int
	onReject      func(Reject)
	projectReject func(Reject) []wire.Obj
}

// ConnectionOption configures a Connection at construction.
type ConnectionOption func(*Connection)

// WithReplayBufferCapacity overrides the default replay-buffer cap.
func WithReplayBufferCapacity(capacity int) ConnectionOption {
	return func(c *Connection) {
		if capacity > 0 {
			c.bufferCap = capacity
		}
	}
}

// WithOnReject registers a sink for rejected steps — the always-on audit hook.
func WithOnReject(sink func(Reject)) ConnectionOption {
	return func(c *Connection) { c.onReject = sink }
}

// WithRejectProjection lets a refusal reach the CLIENT, as an ordinary frame of
// TreeOps the host projects from the reject.
//
// Until now a rejected step pushed nothing at all, so from the browser a
// refused click and a click that never arrived were the same event: nothing
// happened. The audit hook told the operator; the person who clicked was told
// nothing.
//
// It is a host-supplied PROJECTION rather than a reject envelope this package
// invents, deliberately. Showing a refusal is a UI decision — a banner, a
// toast, a disabled control, a field-level message — and a new client-facing
// wire shape would have to be specified, versioned and adopted by every client
// before it could carry any of them. Ops are the vocabulary both ends already
// speak, so this needs no wire change and no client change.
//
// The projected ops are pushed as a normal sequenced frame, so they replay on
// reconnect like any other. Returning nil pushes nothing — the right answer for
// a reject the user should not see. The projection runs under the connection
// lock: keep it pure.
func WithRejectProjection(project func(Reject) []wire.Obj) ConnectionOption {
	return func(c *Connection) { c.projectReject = project }
}

// NewConnection binds a session to a channel and wires the channel's inbound
// handler to Handle (delivering only events addressed to this connId).
func NewConnection(connID string, session *Session, channel Channel, opts ...ConnectionOption) *Connection {
	c := &Connection{
		connID:    connID,
		session:   session,
		channel:   channel,
		bufferCap: DefaultReplayBufferCapacity,
	}
	for _, opt := range opts {
		opt(c)
	}
	channel.Receive(func(ev Event) {
		if ev.ConnID == "" || ev.ConnID == connID {
			c.Handle(ev)
		}
	})
	return c
}

// Session returns the current server-held session. The session pointer is
// stable; reading the tree THROUGH it while another goroutine is in Handle is
// the caller's own race to avoid.
func (c *Connection) Session() *Session { return c.session }

// Sequence returns the current op sequence pushed to this connection, read
// under the connection lock.
func (c *Connection) Sequence() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seq
}

// Handle steps the connection with one inbound event: drive the session,
// advance the op sequence, and push a Frame when the step produced ops. A
// rejected step records the reject and changes nothing.
func (c *Connection) Handle(ev Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	opsList, reject := c.session.Step(ev)
	if reject != nil {
		if c.onReject != nil {
			c.onReject(*reject)
		}
		if c.projectReject == nil {
			return nil
		}
		rejectOps := c.projectReject(*reject)
		if len(rejectOps) == 0 {
			return nil
		}
		return c.pushOps(rejectOps)
	}
	if len(opsList) == 0 {
		return nil // a legitimate no-op — no frame, no seq advance.
	}
	return c.pushOps(opsList)
}

// pushOps advances the sequence, buffers the frame for replay, and pushes it.
// Callers hold the connection lock.
func (c *Connection) pushOps(opsList []wire.Obj) error {
	c.seq++
	frame := Frame{Seq: c.seq, Ops: opsList}
	c.bufferFrame(frame)
	return c.channel.Push(frame)
}

// evictOldestFrame zeroes the oldest ring-buffer slot so its Frame.Ops slice is
// immediately eligible for garbage collection, then advances the head cursor.
func (c *Connection) evictOldestFrame() {
	if c.bufferCount == 0 {
		return
	}
	c.buffer[c.bufferHead] = Frame{}
	c.bufferHead = (c.bufferHead + 1) % c.bufferCap
	c.bufferCount--
}

// bufferFrame writes to the bounded ring buffer, evicting and zeroing the
// oldest slot at capacity without reslicing or reallocating the backing array.
func (c *Connection) bufferFrame(frame Frame) {
	if c.bufferCap <= 0 {
		return
	}
	if c.buffer == nil {
		c.buffer = make([]Frame, c.bufferCap)
	}
	for c.bufferCount >= c.bufferCap {
		c.evictOldestFrame()
	}
	slot := (c.bufferHead + c.bufferCount) % c.bufferCap
	c.buffer[slot] = frame
	c.bufferCount++
}

// Resync re-pushes every RETAINED buffered frame newer than lastSeq — the
// transport-agnostic reconnect replay. A backend calls this when a client
// reconnects carrying its last-applied sequence, so a brief transport drop
// loses no state. The buffer is bounded: a client reconnecting from behind the
// retained window gets only the retained tail. Returns the number of frames
// replayed, or the first push error.
func (c *Connection) Resync(lastSeq int) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	replayed := 0
	for i := 0; i < c.bufferCount; i++ {
		frame := c.buffer[(c.bufferHead+i)%c.bufferCap]
		if frame.Seq > lastSeq {
			if err := c.channel.Push(frame); err != nil {
				return replayed, err
			}
			replayed++
		}
	}
	return replayed, nil
}
