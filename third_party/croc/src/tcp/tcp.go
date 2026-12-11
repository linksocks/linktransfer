package tcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
	"github.com/schollz/pake/v3"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/crypt"
)

type server struct {
	host       string
	port       string
	debugLevel string
	banner     string
	password   string
	rooms      roomMap

	roomCleanupInterval     time.Duration
	roomTTL                 time.Duration
	handshakeTimeout        time.Duration
	maxConcurrentHandshakes int
	handshakeSlots          chan struct{}

	// stopRoomCleanup chan struct{}
	// replaced by stop ctx.go
	*stop
}

type roomInfo struct {
	first  *comm.Comm
	second *comm.Comm
	opened time.Time
	full   bool
}

type roomMap struct {
	rooms map[string]roomInfo
	sync.Mutex
}

const pingRoom = "pinglkasjdlfjsaldjf"

const (
	defaultHandshakeTimeout        = 10 * time.Second
	defaultMaxConcurrentHandshakes = 64
	maxAllowedConcurrentHandshakes = 1024
)

// newDefaultServer initializes a new server, with some default configuration options
func newDefaultServer() *server {
	s := new(server)
	s.roomCleanupInterval = DEFAULT_ROOM_CLEANUP_INTERVAL
	s.roomTTL = DEFAULT_ROOM_TTL
	s.handshakeTimeout = defaultHandshakeTimeout
	s.maxConcurrentHandshakes = defaultMaxConcurrentHandshakes
	s.debugLevel = DEFAULT_LOG_LEVEL
	// s.stopRoomCleanup = make(chan struct{}) replaced by stop
	s.stop = newStop(context.Background())
	return s
}

// RunWithOptionsAsync asynchronously starts a TCP listener.
func RunWithOptionsAsync(host, port, password string, opts ...serverOptsFunc) error {
	s := newDefaultServer()
	s.host = host
	s.port = port
	s.password = password
	for _, opt := range opts {
		err := opt(s)
		if err != nil {
			return fmt.Errorf("could not apply optional configurations: %w", err)
		}
	}
	return s.start()
}

// Run starts a tcp listener, run async
func Run(debugLevel, host, port, password string, banner ...string) (err error) {
	return RunWithOptionsAsync(host, port, password, WithBanner(banner...), WithLogLevel(debugLevel))
}

// Mask our password in logs
func maskedPassword(password string) (s string) {
	if len(password) > 2 {
		s = fmt.Sprintf("%c***%c", password[0], password[len(password)-1])
	} else {
		s = password
	}
	return
}

func (s *server) start() (err error) {
	log.SetLevel(s.debugLevel)
	if s.handshakeTimeout <= 0 || s.maxConcurrentHandshakes <= 0 || s.maxConcurrentHandshakes > maxAllowedConcurrentHandshakes {
		return fmt.Errorf("invalid handshake limits")
	}
	s.handshakeSlots = make(chan struct{}, s.maxConcurrentHandshakes)

	log.Debugf("starting with password '%s'", maskedPassword(s.password))

	s.rooms.Lock()
	s.rooms.rooms = make(map[string]roomInfo)
	s.rooms.Unlock()

	s.stop.wg.Add(1)
	go func() {
		defer s.stop.wg.Done()
		s.deleteOldRooms()
	}()
	defer func() {
		s.stop.Cancel()
		s.stop.wg.Wait()
	}()

	err = s.run()
	err = Ignore(err)
	if err != nil {
		log.Error(err)
	}
	return
}

func listenAddress(host, port string) (network, addr string, err error) {
	network = "tcp"
	addr = net.JoinHostPort(host, port)
	if host == "" {
		return
	}
	ip := net.ParseIP(host)
	if ip == nil {
		var resolved *net.IPAddr
		resolved, err = net.ResolveIPAddr("ip", host)
		if err != nil {
			return
		}
		ip = resolved.IP
	}
	addr = net.JoinHostPort(ip.String(), port)
	if ip.To4() != nil {
		network = "tcp4"
	} else {
		network = "tcp6"
	}
	return
}

func (s *server) run() (err error) {
	listener := s.stop.getServer()
	if listener == nil {
		network, addr, err := listenAddress(s.host, s.port)
		if err != nil {
			return err
		}
		lc := net.ListenConfig{}
		listener, err = lc.Listen(s.stop.ctx, network, addr)
		if err != nil {
			return fmt.Errorf("error listening on %s: %w", addr, err)
		}
		s.stop.setServer(listener)
	}
	defer listener.Close()
	log.Infof("started TCP server on %s", listener.Addr())

	for {
		connection, err := listener.Accept()
		if err != nil {
			return fmt.Errorf("problem accepting connection: %w", err)
		}
		log.Debugf("client %s connected", connection.RemoteAddr().String())
		select {
		case s.handshakeSlots <- struct{}{}:
		default:
			log.Debug("rejecting connection: concurrent handshake limit reached")
			_ = connection.Close()
			continue
		}
		s.stop.wg.Add(1)
		go func(connection net.Conn) {
			defer s.stop.wg.Done()
			var releaseOnce sync.Once
			releaseHandshake := func() {
				releaseOnce.Do(func() { <-s.handshakeSlots })
			}
			defer releaseHandshake()
			handshakeCtx, cancelHandshake := context.WithTimeout(s.stop.ctx, s.handshakeTimeout)
			defer cancelHandshake()
			stopHandshake := context.AfterFunc(s.stop.ctx, func() { _ = connection.Close() })
			defer stopHandshake()
			c := comm.New(connection)
			room, errCommunication := s.clientCommunication(handshakeCtx, c, func() {
				cancelHandshake()
				releaseHandshake()
			})
			log.Debugf("room: %+v", room)
			log.Debugf("err: %+v", errCommunication)
			if errCommunication != nil {
				log.Debugf("relay-%s: %s", connection.RemoteAddr().String(), errCommunication.Error())
				connection.Close()
				return
			}
			if room == pingRoom {
				log.Debugf("got ping")
				connection.Close()
				return
			}
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				s.rooms.Lock()
				roomData, ok := s.rooms.rooms[room]
				if !ok || roomData.first != c {
					s.rooms.Unlock()
					return
				}
				ready := roomData.second != nil
				first := roomData.first
				s.rooms.Unlock()
				if ready {
					log.Debug("rooms ready")
					break
				}
				if err := first.Send([]byte{1}); err != nil {
					log.Debug(err)
					s.deleteRoomIfFirst(room, c)
					return
				}
				select {
				case <-s.stop.ctx.Done():
					log.Tracef("check: %v", s.stop.ctx.Err())
					s.deleteRoomIfFirst(room, c)
					return
				case <-ticker.C:
				}
			}
		}(connection)
	}

}

// deleteOldRooms checks for rooms at a regular interval and removes those that
// have exceeded their allocated TTL.
func (s *server) deleteOldRooms() {
	ticker := time.NewTicker(s.roomCleanupInterval)
	defer func() {
		ticker.Stop()
		log.Debug("room cleanup stopped")
	}()
	type expiredRoom struct {
		name  string
		first *comm.Comm
	}
	for next := true; next; {
		roomsToDelete := []expiredRoom{}
		select {
		case <-ticker.C:
			s.rooms.Lock()
			for room, roomData := range s.rooms.rooms {
				if !roomData.full && time.Since(roomData.opened) > s.roomTTL {
					roomsToDelete = append(roomsToDelete, expiredRoom{name: room, first: roomData.first})
				}
			}
			s.rooms.Unlock()
		case <-s.stop.ctx.Done():
			if listener := s.stop.getServer(); listener != nil {
				log.Debugf("stop TCP server on %s", listener.Addr())
				_ = listener.Close()
			}
			log.Debug("stop room cleanup fired")
			s.rooms.Lock()
			for room, roomData := range s.rooms.rooms {
				roomsToDelete = append(roomsToDelete, expiredRoom{name: room, first: roomData.first})
			}
			s.rooms.Unlock()
			next = false
		}
		for _, room := range roomsToDelete {
			if room.first != nil {
				s.deleteRoomIfFirst(room.name, room.first)
			} else {
				s.deleteRoom(room.name)
			}
			log.Debugf("room cleaned up: %s", room.name)
		}
	}
}

// replaced by stop
// func (s *server) stopRoomDeletion() {
// 	log.Debug("stop room cleanup fired")
// 	s.stopRoomCleanup <- struct{}{}
// }

var weakKey = []byte{1, 2, 3}

func receiveHandshakeMessage(ctx context.Context, c *comm.Comm) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		return c.ReceiveUntil(deadline)
	}
	return c.Receive()
}

func sendHandshakeMessage(ctx context.Context, c *comm.Comm, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_, err := c.WriteContext(ctx, payload, deadline)
		return err
	}
	return c.Send(payload)
}

func (s *server) clientCommunication(ctx context.Context, c *comm.Comm, onHandshakeComplete func()) (room string, err error) {
	// establish secure password with PAKE for communication with relay
	B, err := pake.InitCurve(weakKey, 1, "siec")
	if err != nil {
		return
	}
	Abytes, err := receiveHandshakeMessage(ctx, c)
	if err != nil {
		return
	}
	log.Debugf("Abytes: %s", Abytes)
	if bytes.Equal(Abytes, []byte("ping")) {
		room = pingRoom
		log.Debug("sending back pong")
		if err := sendHandshakeMessage(ctx, c, []byte("pong")); err != nil {
			return "", err
		}
		onHandshakeComplete()
		return
	}
	err = B.Update(Abytes)
	if err != nil {
		return
	}
	err = sendHandshakeMessage(ctx, c, B.Bytes())
	if err != nil {
		return
	}
	strongKey, err := B.SessionKey()
	if err != nil {
		return
	}
	log.Debugf("strongkey: %x", strongKey)

	// receive salt
	salt, err := receiveHandshakeMessage(ctx, c)
	if err != nil {
		return
	}
	strongKeyForEncryption, _, err := crypt.New(strongKey, salt)
	if err != nil {
		return
	}

	log.Debugf("waiting for password")
	passwordBytesEnc, err := receiveHandshakeMessage(ctx, c)
	if err != nil {
		return
	}
	passwordBytes, err := crypt.Decrypt(passwordBytesEnc, strongKeyForEncryption)
	if err != nil {
		return
	}
	if strings.TrimSpace(string(passwordBytes)) != s.password {
		err = fmt.Errorf("bad password")
		enc, _ := crypt.Encrypt([]byte(err.Error()), strongKeyForEncryption)
		if err = sendHandshakeMessage(ctx, c, enc); err != nil {
			return "", fmt.Errorf("send error: %w", err)
		}
		return
	}

	// send ok to tell client they are connected
	banner := s.banner
	if len(banner) == 0 {
		banner = "ok"
	}
	log.Debugf("sending '%s'", banner)
	bSend, err := crypt.Encrypt([]byte(banner+"|||"+c.Connection().RemoteAddr().String()), strongKeyForEncryption)
	if err != nil {
		return
	}
	err = sendHandshakeMessage(ctx, c, bSend)
	if err != nil {
		return
	}

	// wait for client to tell me which room they want
	log.Debug("waiting for answer")
	enc, err := receiveHandshakeMessage(ctx, c)
	if err != nil {
		return
	}
	roomBytes, err := crypt.Decrypt(enc, strongKeyForEncryption)
	if err != nil {
		return
	}
	room = string(roomBytes)

	s.rooms.Lock()
	// create the room if it is new
	if _, ok := s.rooms.rooms[room]; !ok {
		s.rooms.rooms[room] = roomInfo{
			first:  c,
			opened: time.Now(),
		}
		s.rooms.Unlock()
		// tell the client that they got the room

		bSend, err = crypt.Encrypt([]byte("ok"), strongKeyForEncryption)
		if err != nil {
			return
		}
		err = sendHandshakeMessage(ctx, c, bSend)
		if err != nil {
			log.Error(err)
			s.deleteRoomIfFirst(room, c)
			return
		}
		onHandshakeComplete()
		log.Debugf("room %s has 1", room)
		return
	}
	if s.rooms.rooms[room].full {
		s.rooms.Unlock()
		bSend, err = crypt.Encrypt([]byte("room full"), strongKeyForEncryption)
		if err != nil {
			return room, err
		}
		if err = sendHandshakeMessage(ctx, c, bSend); err != nil {
			return room, err
		}
		return room, fmt.Errorf("room full")
	}
	log.Debugf("room %s has 2", room)
	s.rooms.rooms[room] = roomInfo{
		first:  s.rooms.rooms[room].first,
		second: c,
		opened: s.rooms.rooms[room].opened,
		full:   true,
	}
	otherConnection := s.rooms.rooms[room].first
	s.rooms.Unlock()

	// tell the sender everything is ready
	bSend, err = crypt.Encrypt([]byte("ok"), strongKeyForEncryption)
	if err != nil {
		s.deleteRoomIfConnections(room, otherConnection, c)
		return
	}
	if err = sendHandshakeMessage(ctx, c, bSend); err != nil {
		s.deleteRoomIfConnections(room, otherConnection, c)
		return
	}
	onHandshakeComplete()

	var wg sync.WaitGroup
	wg.Add(1)
	go func(com1, com2 *comm.Comm, wg *sync.WaitGroup) {
		defer wg.Done()
		log.Debug("starting pipes")
		pipe(newActivityConn(com1.Connection(), s.roomTTL), newActivityConn(com2.Connection(), s.roomTTL))
		log.Debug("done piping")
	}(otherConnection, c, &wg)
	wg.Wait()
	// delete room
	s.deleteRoomIfConnections(room, otherConnection, c)
	return
}

func (s *server) deleteRoomIfFirst(room string, first *comm.Comm) {
	s.rooms.Lock()
	defer s.rooms.Unlock()
	roomData, ok := s.rooms.rooms[room]
	if !ok || roomData.first != first {
		return
	}
	log.Debugf("deleting room: %s", room)
	if roomData.first != nil {
		roomData.first.Close()
	}
	if roomData.second != nil {
		roomData.second.Close()
	}
	delete(s.rooms.rooms, room)
}

func (s *server) deleteRoomIfConnections(room string, first, second *comm.Comm) {
	s.rooms.Lock()
	defer s.rooms.Unlock()
	roomData, ok := s.rooms.rooms[room]
	if !ok || roomData.first != first || roomData.second != second {
		return
	}
	log.Debugf("deleting room: %s", room)
	if roomData.first != nil {
		roomData.first.Close()
	}
	if roomData.second != nil {
		roomData.second.Close()
	}
	delete(s.rooms.rooms, room)
}

func (s *server) deleteRoom(room string) {
	s.rooms.Lock()
	defer s.rooms.Unlock()
	roomData, ok := s.rooms.rooms[room]
	if !ok {
		return
	}
	log.Debugf("deleting room: %s", room)
	if roomData.first != nil {
		roomData.first.Close()
	}
	if roomData.second != nil {
		roomData.second.Close()
	}
	delete(s.rooms.rooms, room)
}

type activityConn struct {
	net.Conn
	idleTimeout time.Duration
}

func newActivityConn(conn net.Conn, idleTimeout time.Duration) net.Conn {
	_ = conn.SetDeadline(time.Now().Add(idleTimeout))
	return &activityConn{Conn: conn, idleTimeout: idleTimeout}
}

func (c *activityConn) touch() {
	_ = c.Conn.SetDeadline(time.Now().Add(c.idleTimeout))
}

func (c *activityConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.touch()
	}
	return n, err
}

func (c *activityConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.touch()
	}
	return n, err
}

func closeWrite(conn net.Conn) (bool, error) {
	if wrapped, ok := conn.(*activityConn); ok {
		return closeWrite(wrapped.Conn)
	}
	if halfCloser, ok := conn.(interface{ CloseWrite() error }); ok {
		return true, halfCloser.CloseWrite()
	}
	return false, conn.Close()
}

func pipe(conn1 net.Conn, conn2 net.Conn) {
	done := make(chan error, 2)
	copyDirection := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if err == nil {
			_, err = closeWrite(dst)
		}
		if err != nil {
			_ = conn1.Close()
			_ = conn2.Close()
		}
		done <- err
	}
	go copyDirection(conn2, conn1)
	go copyDirection(conn1, conn2)

	for i := 0; i < 2; i++ {
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
			log.Debugf("relay pipe stopped: %v", err)
		}
	}
	_ = conn1.Close()
	_ = conn2.Close()
}
func PingServer(address string) error {
	log.Debugf("pinging %s", address)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	c, err := comm.NewConnectionCtx(ctx, address, 300*time.Millisecond)
	if err != nil {
		log.Debug(err)
		return err
	}
	stopClose := context.AfterFunc(ctx, c.Close)
	defer stopClose()
	defer c.Close()

	if err := c.Send([]byte("ping")); err != nil {
		log.Debug(err)
		return err
	}
	b, err := c.Receive()
	if err != nil {
		log.Debug(err)
		return err
	}
	if bytes.Equal(b, []byte("pong")) {
		return nil
	}
	return fmt.Errorf("no pong")
}

// ConnectToTCPServer initiates a new connection to the specified address.
func ConnectToTCPServer(address, password, room string, timelimit ...time.Duration) (*comm.Comm, string, string, error) {
	return ConnectToTCPServerCtx(context.Background(), address, password, room, timelimit...)
}

func ConnectToTCPServerCtx(ctx context.Context, address, password, room string, timelimit ...time.Duration) (c *comm.Comm, banner string, ipaddr string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(timelimit) > 0 && timelimit[0] > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timelimit[0])
		defer cancel()
	}
	c, err = comm.NewConnectionCtx(ctx, address, timelimit...)
	if err != nil {
		return nil, "", "", err
	}
	stopClose := context.AfterFunc(ctx, func() { c.Close() })
	defer func() {
		if !stopClose() && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil && c != nil {
			c.Close()
			c = nil
		}
	}()

	A, err := pake.InitCurve(weakKey, 0, "siec")
	if err != nil {
		return
	}
	if err = c.Send(A.Bytes()); err != nil {
		return
	}
	Bbytes, err := c.Receive()
	if err != nil {
		return
	}
	if err = A.Update(Bbytes); err != nil {
		return
	}
	strongKey, err := A.SessionKey()
	if err != nil {
		return
	}
	log.Debugf("strong key: %x", strongKey)

	strongKeyForEncryption, salt, err := crypt.New(strongKey, nil)
	if err != nil {
		return
	}
	if err = c.Send(salt); err != nil {
		return
	}

	log.Debugf("sending password '%s'", maskedPassword(password))
	bSend, err := crypt.Encrypt([]byte(password), strongKeyForEncryption)
	if err != nil {
		return
	}
	if err = c.Send(bSend); err != nil {
		return
	}
	log.Debug("waiting for first ok")
	enc, err := c.Receive()
	if err != nil {
		return
	}
	data, err := crypt.Decrypt(enc, strongKeyForEncryption)
	if err != nil {
		return
	}
	if !strings.Contains(string(data), "|||") {
		err = fmt.Errorf("bad response: %s", string(data))
		return
	}
	parts := strings.SplitN(string(data), "|||", 2)
	banner, ipaddr = parts[0], parts[1]
	log.Debugf("sending room; %s", room)
	bSend, err = crypt.Encrypt([]byte(room), strongKeyForEncryption)
	if err != nil {
		return
	}
	if err = c.Send(bSend); err != nil {
		return
	}
	log.Debug("waiting for room confirmation")
	enc, err = c.Receive()
	if err != nil {
		return
	}
	data, err = crypt.Decrypt(enc, strongKeyForEncryption)
	if err != nil {
		return
	}
	if !bytes.Equal(data, []byte("ok")) {
		err = fmt.Errorf("got bad response: %s", data)
		return
	}
	if err = ctx.Err(); err != nil {
		return
	}
	log.Debug("all set")
	return
}
