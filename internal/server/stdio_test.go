package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testTimeout = 20 * time.Second
	// never is a reply timeout that outlasts any test.
	never = time.Hour
	// sdkWorkers is how many calls mcp-go runs at once, and sdkQueue how many
	// more it accepts.
	sdkWorkers = 5
	sdkQueue   = 100
)

// waitServer returns a server whose "wait" tool behaves like a controller
// request: it succeeds once release is closed and fails if its context is
// cancelled first. A call sends on started unless it was already cancelled.
func waitServer(release <-chan struct{}, started chan<- struct{}) *server.MCPServer {
	s := server.NewMCPServer("test", "1", server.WithToolCapabilities(true))
	s.AddTool(mcp.NewTool("wait"), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if ctx.Err() != nil {
			return mcp.NewToolResultError(ctx.Err().Error()), nil
		}
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return mcp.NewToolResultError(ctx.Err().Error()), nil
		case <-release:
			return mcp.NewToolResultText("done"), nil
		}
	})
	return s
}

func waitCall(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"wait"}}`, id)
}

func waitCalls(n int) string {
	calls := make([]string, n)
	for i := range calls {
		calls[i] = waitCall(i + 1)
	}
	return strings.Join(calls, "\n")
}

func cancelCall(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`, id)
}

// startStdio runs serveStdio in the background. It returns the lines the
// server writes and the channel its result arrives on.
func startStdio(ctx context.Context, s *server.MCPServer, stdin io.Reader, timeout time.Duration) (<-chan string, <-chan error) {
	out, stdout := io.Pipe()
	lines := make(chan string, 1000)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	result := make(chan error, 1)
	go func() {
		err := serveStdio(ctx, s, stdin, stdout, timeout)
		_ = stdout.Close()
		result <- err
	}()
	return lines, result
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testTimeout):
		require.FailNow(t, "timed out waiting for "+what)
		panic("unreachable")
	}
}

func send(t *testing.T, client io.Writer, message string) {
	t.Helper()
	_, err := fmt.Fprintln(client, message)
	require.NoError(t, err)
}

// countReplies reads all replies and counts the successful and failed ones.
func countReplies(t *testing.T, lines <-chan string) (succeeded, failed int) {
	t.Helper()
	for line := range lines {
		var reply struct {
			Result *struct {
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &reply))
		if reply.Result != nil && !reply.Result.IsError {
			succeeded++
		} else {
			failed++
		}
	}
	return succeeded, failed
}

func TestServeStdio_FinishesCallsAfterInputEnds(t *testing.T) {
	const calls = sdkWorkers + 3
	readErr := errors.New("read failed")
	for _, tt := range []struct {
		name    string
		input   io.Reader
		wantErr error
	}{
		{"terminated", strings.NewReader(waitCalls(calls) + "\n"), nil},
		{"last line unterminated", strings.NewReader(waitCalls(calls)), nil},
		{"end reported with data", iotest.DataErrReader(strings.NewReader(waitCalls(calls))), nil},
		{"longer than the read buffer", strings.NewReader(strings.ReplaceAll(waitCalls(calls), `"wait"`, `"wait","arguments":{"text":"`+strings.Repeat("x", 10000)+`"}`)), nil},
		{"read error", io.MultiReader(strings.NewReader(waitCalls(calls)), iotest.ErrReader(readErr)), readErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			release := make(chan struct{})
			started := make(chan struct{}, calls)

			lines, result := startStdio(t.Context(), waitServer(release, started), tt.input, never)
			receive(t, started, "the first call to start")
			for range calls - 1 {
				release <- struct{}{}
			}
			// Give the server time to stop too early.
			time.Sleep(100 * time.Millisecond)
			close(release)

			require.ErrorIs(t, receive(t, result, "the server to stop"), tt.wantErr)
			succeeded, failed := countReplies(t, lines)
			assert.Equal(t, calls, succeeded)
			assert.Zero(t, failed)
		})
	}
}

func TestServeStdio_LimitsWaitAfterInputEnds(t *testing.T) {
	started := make(chan struct{}, 1)

	lines, result := startStdio(t.Context(), waitServer(nil, started), strings.NewReader(waitCall(1)), 200*time.Millisecond)

	require.NoError(t, receive(t, result, "the server to stop"))
	assert.Contains(t, receive(t, lines, "the reply"), context.Canceled.Error())
}

func TestServeStdio_MakesClientWaitWhenBusy(t *testing.T) {
	const calls = 5 * maxPendingCalls
	stdin, client := io.Pipe()
	release := make(chan struct{})
	started := make(chan struct{}, calls)

	lines, result := startStdio(t.Context(), waitServer(release, started), stdin, never)
	var sent atomic.Int64
	go func() {
		for id := range calls {
			_, _ = fmt.Fprintln(client, waitCall(id))
			sent.Add(1)
		}
		_ = client.Close()
	}()
	require.Eventually(t, func() bool { return sent.Load() > sdkQueue }, testTimeout, time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.EqualValues(t, sdkQueue+1, sent.Load(), "the server should hold back the last call it read")
	close(release)

	require.NoError(t, receive(t, result, "the server to stop"))
	succeeded, failed := countReplies(t, lines)
	assert.Equal(t, calls, succeeded)
	assert.Zero(t, failed)
}

// If mcp-go stops answering cancelled calls, they stay pending and the server
// stops reading for good.
func TestServeStdio_KeepsReadingAfterManyCancelledCalls(t *testing.T) {
	const calls = 3 * maxPendingCalls
	stdin, client := io.Pipe()
	started := make(chan struct{}, calls)

	lines, result := startStdio(t.Context(), waitServer(nil, started), stdin, never)
	go func() {
		for id := range calls {
			_, _ = fmt.Fprintln(client, waitCall(id))
			_, _ = fmt.Fprintln(client, cancelCall(id))
		}
		_ = client.Close()
	}()

	require.NoError(t, receive(t, result, "the server to stop"))
	succeeded, failed := countReplies(t, lines)
	assert.Zero(t, succeeded)
	assert.Equal(t, calls, failed)
}

func TestServeStdio_ClientCanCancelCall(t *testing.T) {
	stdin, client := io.Pipe()
	started := make(chan struct{}, 1)

	lines, result := startStdio(t.Context(), waitServer(nil, started), stdin, never)
	send(t, client, waitCall(1))
	receive(t, started, "the call to start")
	send(t, client, cancelCall(1))

	assert.Contains(t, receive(t, lines, "the reply"), context.Canceled.Error())
	require.NoError(t, client.Close())
	require.NoError(t, receive(t, result, "the server to stop"))
}

func TestServeStdio_KeepsReadingWhenBusy(t *testing.T) {
	const timeout = 200 * time.Millisecond
	for _, tt := range []struct {
		name    string
		timeout time.Duration
		message string
		want    int // replies before input ends
	}{
		{"cancellation", never, cancelCall(1), 1},
		{"other request", never, `{"jsonrpc":"2.0","id":"ping","method":"ping"}`, 1},
		{"end of input", timeout, "", 0},
		{"another call and end of input", timeout, waitCall(maxPendingCalls + 1), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdin, client := io.Pipe()
			started := make(chan struct{}, 2*maxPendingCalls)
			ctx, shutdown := context.WithCancel(t.Context())
			defer shutdown()

			lines, result := startStdio(ctx, waitServer(nil, started), stdin, tt.timeout)
			send(t, client, waitCalls(maxPendingCalls))
			receive(t, started, "the first call to start")
			if tt.message != "" {
				send(t, client, tt.message)
			}
			for range tt.want {
				receive(t, lines, "the reply")
			}
			require.NoError(t, client.Close())
			if tt.timeout == never {
				shutdown()
			}
			// Only a shutdown, which these cases don't all use, is an error.
			_ = receive(t, result, "the server to stop")
		})
	}
}

func TestServeStdio_ShutdownCancelsCalls(t *testing.T) {
	for _, tt := range []struct {
		name       string
		calls      int
		closeStdin bool
	}{
		{"while input is open", sdkWorkers + 20, false},
		{"while the client has to wait", maxPendingCalls, false},
		{"after input ends", sdkWorkers + 20, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			stdin, client := io.Pipe()
			defer func() { _ = client.Close() }()
			started := make(chan struct{}, tt.calls)

			lines, result := startStdio(ctx, waitServer(nil, started), stdin, never)
			send(t, client, waitCalls(tt.calls))
			for range sdkWorkers {
				receive(t, started, "a call to start")
			}
			if tt.closeStdin {
				require.NoError(t, client.Close())
			}
			shutdown()

			require.ErrorIs(t, receive(t, result, "the server to stop"), context.Canceled)
			succeeded, _ := countReplies(t, lines)
			assert.Zero(t, succeeded)
		})
	}
}

func TestServe_StopsWhenStdinEnds(t *testing.T) {
	devNull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer func() { _ = devNull.Close() }()
	original := os.Stdin
	os.Stdin = devNull
	defer func() { os.Stdin = original }()

	assert.NoError(t, Serve(waitServer(nil, nil)))
}

func TestParseMessage(t *testing.T) {
	for _, tt := range []struct {
		name, message string
		id, method    string
	}{
		{"call", `{"id":1,"method":"tools/call"}`, "int64:1", "tools/call"},
		{"reply", `{"id":1,"result":{}}`, "int64:1", ""},
		{"string ID", `{"id":"1","result":{}}`, "string:1", ""},
		{"ID too large for a float", `{"id":9007199254740993,"result":{}}`, "int64:9007199254740993", ""},
		{"no ID", `{"method":"ping"}`, "", "ping"},
		{"null ID", `{"id":null,"error":{}}`, "", ""},
		{"invalid ID", `{"id":true,"method":"ping"}`, "", "ping"},
		{"invalid JSON", `{`, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			id, method := parseMessage([]byte(tt.message))
			assert.Equal(t, tt.id, id)
			assert.Equal(t, tt.method, method)
		})
	}
}

func TestOutputWriter_RemovesAnsweredCalls(t *testing.T) {
	calls := newPendingCalls()
	id, _ := parseMessage([]byte(waitCall(1)))
	calls.add(id)
	output := &outputWriter{output: io.Discard, calls: calls}

	_, err := output.Write([]byte(`{"id":1,"method":"roots/list"}`))
	require.NoError(t, err)
	assert.Equal(t, 1, calls.count(), "a request from the server is not a reply")

	_, err = output.Write([]byte(`{"id":1,"result":{}}`))
	require.NoError(t, err)
	assert.Zero(t, calls.count())
}

func TestOutputWriter_KeepsCallThatReusesID(t *testing.T) {
	calls := newPendingCalls()
	id, _ := parseMessage([]byte(waitCall(1)))
	calls.add(id)
	// The client can read the reply and reuse its ID before Write returns.
	client := writerFunc(func(p []byte) (int, error) {
		calls.add(id)
		return len(p), nil
	})

	_, err := (&outputWriter{output: client, calls: calls}).Write([]byte(`{"id":1,"result":{}}`))

	require.NoError(t, err)
	assert.Equal(t, 1, calls.count(), "the new call has not been answered")
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestPendingCalls_WaitsForProgress(t *testing.T) {
	const timeout = 30 * time.Second
	for _, tt := range []struct {
		name     string
		answered int
		want     time.Duration
	}{
		{"all calls answered slowly", 5, 5 * 20 * time.Second},
		{"a call is never answered", 4, 4*20*time.Second + timeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pending := newPendingCalls()
				for id := range 5 {
					pending.add(strconv.Itoa(id))
				}
				go func() {
					for id := range tt.answered {
						time.Sleep(20 * time.Second)
						pending.remove(strconv.Itoa(id))
					}
				}()

				start := time.Now()
				pending.wait(0, timeout)

				assert.Equal(t, tt.want, time.Since(start))
			})
		})
	}
}
