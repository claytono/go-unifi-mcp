package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	// maxPendingCalls is how many tool calls can be waiting for a reply before
	// the server holds back the next one, which makes the client wait. mcp-go's
	// queue holds 100 calls. It rejects any that don't fit, and stops the
	// server if the rejections pile up, so this must not be higher.
	maxPendingCalls = 100

	// replyTimeout is how long to hold back a call or the end of the input
	// without any reply being written. Otherwise a controller that never
	// answers could block the client's cancellations, or keep the process alive
	// after the client is gone.
	replyTimeout = 2 * time.Minute
)

// Serve runs the MCP server on stdin and stdout until the client closes stdin
// or the process is told to stop.
func Serve(s *server.MCPServer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveStdio(ctx, s, os.Stdin, os.Stdout, replyTimeout)
}

func serveStdio(ctx context.Context, s *server.MCPServer, stdin io.Reader, stdout io.Writer, timeout time.Duration) error {
	calls := newPendingCalls()
	input := &inputReader{input: bufio.NewReader(stdin), calls: calls, timeout: timeout}
	return server.NewStdioServer(s).Listen(ctx, input, &outputWriter{output: stdout, calls: calls})
}

// inputReader passes the client's messages to mcp-go one line at a time. It
// holds back a tool call while too many are pending, and the end of the input
// until all calls have been answered. mcp-go cancels them as soon as it sees
// the end, which fails requests piped into the server and can cut off a change
// to the controller partway.
type inputReader struct {
	input   *bufio.Reader
	calls   *pendingCalls
	timeout time.Duration
	line    []byte // rest of the current line
	err     error  // why the input ended
}

func (r *inputReader) Read(p []byte) (int, error) {
	if len(r.line) == 0 && r.err == nil {
		r.line, r.err = r.input.ReadBytes('\n')
		if r.err != nil && len(r.line) > 0 {
			// mcp-go handles an unterminated last line only once it sees the
			// end of the input, so terminate it.
			r.line = append(r.line, '\n')
		}
		if id, method := parseMessage(r.line); id != "" && method == string(mcp.MethodToolsCall) {
			r.calls.wait(maxPendingCalls-1, r.timeout)
			r.calls.add(id)
		}
	}
	if len(r.line) == 0 {
		r.calls.wait(0, r.timeout)
		return 0, r.err
	}
	n := copy(p, r.line)
	r.line = r.line[n:]
	return n, nil
}

// outputWriter passes on mcp-go's messages, which it writes one at a time.
type outputWriter struct {
	output io.Writer
	calls  *pendingCalls
}

func (w *outputWriter) Write(p []byte) (int, error) {
	if id, method := parseMessage(p); id != "" && method == "" {
		// The client can reuse the ID as soon as it has the reply. mcp-go
		// finishes writing replies even after the input ends.
		w.calls.remove(id)
	}
	return w.output.Write(p)
}

// parseMessage returns the ID and method of a JSON-RPC message. Either is empty
// if the message doesn't have a valid one.
func parseMessage(message []byte) (id, method string) {
	var m struct {
		ID     mcp.RequestId `json:"id"`
		Method string        `json:"method"`
	}
	if json.Unmarshal(message, &m) != nil || m.ID.IsNil() {
		return "", m.Method
	}
	return m.ID.String(), m.Method
}

// pendingCalls tracks the tool calls that have been read but not answered. It
// relies on mcp-go answering every call, including cancelled ones.
type pendingCalls struct {
	mu       sync.Mutex
	ids      map[string]struct{}
	answered chan struct{}
}

func newPendingCalls() *pendingCalls {
	return &pendingCalls{ids: map[string]struct{}{}, answered: make(chan struct{}, 1)}
}

func (c *pendingCalls) add(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ids[id] = struct{}{}
}

func (c *pendingCalls) remove(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.ids, id)
	select {
	case c.answered <- struct{}{}:
	default:
	}
}

func (c *pendingCalls) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.ids)
}

// wait returns once no more than limit calls are pending, or once timeout has
// passed without a reply.
func (c *pendingCalls) wait(limit int, timeout time.Duration) {
	for c.count() > limit {
		select {
		case <-c.answered:
		case <-time.After(timeout):
			return
		}
	}
}
