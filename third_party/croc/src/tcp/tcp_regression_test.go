package tcp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
)

func TestPingServerTimesOutWhenPeerDoesNotRespond(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	started := time.Now()
	if err := PingServer(listener.Addr().String()); err == nil {
		t.Fatal("PingServer() succeeded without a pong response")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("PingServer() took %v, want a bounded timeout", elapsed)
	}
	select {
	case conn := <-accepted:
		_ = conn.Close()
	default:
	}
}

func TestConnectToTCPServerCtxCancelsHandshake(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	type result struct {
		conn *comm.Comm
		err  error
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan result, 1)
	go func() {
		conn, _, _, err := ConnectToTCPServerCtx(ctx, listener.Addr().String(), "pass123", "cancel-room")
		done <- result{conn: conn, err: err}
	}()

	serverConn, err := listener.Accept()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer serverConn.Close()
	cancel()

	select {
	case res := <-done:
		if res.err == nil {
			t.Fatal("ConnectToTCPServerCtx() returned without a handshake error")
		}
		if res.conn != nil {
			t.Fatal("ConnectToTCPServerCtx() returned a connection after cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("ConnectToTCPServerCtx() did not stop after context cancellation")
	}
}

func openTCPPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	client, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	server := <-accepted
	_ = listener.Close()
	return server, client
}

func TestPipePreservesTCPHalfClose(t *testing.T) {
	relayLeft, peerLeft := openTCPPair(t)
	relayRight, peerRight := openTCPPair(t)
	for _, conn := range []net.Conn{relayLeft, peerLeft, relayRight, peerRight} {
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		defer conn.Close()
	}

	pipeDone := make(chan struct{})
	go func() {
		pipe(relayLeft, relayRight)
		close(pipeDone)
	}()

	if _, err := peerLeft.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	if err := peerLeft.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	request, err := io.ReadAll(peerRight)
	if err != nil {
		t.Fatal(err)
	}
	if string(request) != "request" {
		t.Fatalf("request = %q, want request", request)
	}
	if _, err := peerRight.Write([]byte("response")); err != nil {
		t.Fatal(err)
	}
	if err := peerRight.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(peerLeft)
	if err != nil {
		t.Fatal(err)
	}
	if string(response) != "response" {
		t.Fatalf("response = %q, want response", response)
	}
	select {
	case <-pipeDone:
	case <-time.After(time.Second):
		t.Fatal("relay did not stop after both TCP half-closes")
	}
}

func startRoomTestServer(t *testing.T, ttl, cleanupInterval time.Duration) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	address := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunWithOptionsAsync("127.0.0.1", fmt.Sprint(port), "pass123",
			WithLogLevel("error"),
			WithRoomTTL(ttl),
			WithRoomCleanupInterval(cleanupInterval),
			WithCtx(ctx))
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if PingServer(address) == nil {
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Error("TCP test server did not stop")
				}
			})
			return address
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	t.Fatal("TCP test server did not become ready")
	return ""
}

func TestActiveRoomSurvivesTTLWhileTransferring(t *testing.T) {
	address := startRoomTestServer(t, 300*time.Millisecond, 10*time.Millisecond)
	left, _, _, err := ConnectToTCPServer(address, "pass123", "active-room")
	if err != nil {
		t.Fatal(err)
	}
	defer left.Close()
	right, _, _, err := ConnectToTCPServer(address, "pass123", "active-room")
	if err != nil {
		t.Fatal(err)
	}
	defer right.Close()

	for i := 0; i < 8; i++ {
		payload := []byte{byte(i + 2)}
		if err := left.Send(payload); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		for {
			data, err := right.Receive()
			if err != nil {
				t.Fatalf("receive %d: %v", i, err)
			}
			if bytes.Equal(data, []byte{1}) {
				continue
			}
			if !bytes.Equal(data, payload) {
				t.Fatalf("receive %d = %v, want %v", i, data, payload)
			}
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
}

func TestIdleActiveRoomExpires(t *testing.T) {
	address := startRoomTestServer(t, 120*time.Millisecond, 10*time.Millisecond)
	left, _, _, err := ConnectToTCPServer(address, "pass123", "idle-room")
	if err != nil {
		t.Fatal(err)
	}
	defer left.Close()
	right, _, _, err := ConnectToTCPServer(address, "pass123", "idle-room")
	if err != nil {
		t.Fatal(err)
	}
	defer right.Close()

	received := make(chan error, 1)
	go func() {
		for {
			data, err := right.Receive()
			if err != nil {
				received <- err
				return
			}
			if !bytes.Equal(data, []byte{1}) {
				received <- nil
				return
			}
		}
	}()
	select {
	case err := <-received:
		if err == nil {
			t.Fatal("idle room unexpectedly received data")
		}
	case <-time.After(time.Second):
		t.Fatal("idle room connections were not closed after the room TTL")
	}
}

func TestDeleteRoomIfConnectionsPreservesReplacementRoom(t *testing.T) {
	server := newDefaultServer()
	oldFirstConn, oldFirstPeer := net.Pipe()
	oldSecondConn, oldSecondPeer := net.Pipe()
	newFirstConn, newFirstPeer := net.Pipe()
	newSecondConn, newSecondPeer := net.Pipe()
	defer oldFirstPeer.Close()
	defer oldSecondPeer.Close()
	defer newFirstPeer.Close()
	defer newSecondPeer.Close()

	oldFirst := comm.New(oldFirstConn)
	oldSecond := comm.New(oldSecondConn)
	newFirst := comm.New(newFirstConn)
	newSecond := comm.New(newSecondConn)
	server.rooms.rooms = map[string]roomInfo{
		"shared-room": {first: newFirst, second: newSecond, full: true},
	}

	server.deleteRoomIfConnections("shared-room", oldFirst, oldSecond)
	room, ok := server.rooms.rooms["shared-room"]
	if !ok || room.first != newFirst || room.second != newSecond {
		t.Fatal("cleanup for an old connection pair deleted the replacement room")
	}

	server.deleteRoomIfConnections("shared-room", newFirst, newSecond)
	if _, ok := server.rooms.rooms["shared-room"]; ok {
		t.Fatal("cleanup for the current connection pair did not delete its room")
	}
}

func TestRoomOptionsRejectNonPositiveDurations(t *testing.T) {
	server := newDefaultServer()
	if err := WithRoomCleanupInterval(0)(server); err == nil {
		t.Fatal("WithRoomCleanupInterval accepted zero")
	}
	if err := WithRoomCleanupInterval(-time.Second)(server); err == nil {
		t.Fatal("WithRoomCleanupInterval accepted a negative duration")
	}
	if err := WithRoomTTL(0)(server); err == nil {
		t.Fatal("WithRoomTTL accepted zero")
	}
	if err := WithRoomTTL(-time.Second)(server); err == nil {
		t.Fatal("WithRoomTTL accepted a negative duration")
	}
}
