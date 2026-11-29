package message

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/crypt"
	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
	"github.com/stretchr/testify/assert"
)

var TypeMessage Type = "message"

func TestMessage(t *testing.T) {
	log.SetLevel("debug")
	m := Message{Type: TypeMessage, Message: "hello, world"}
	e, salt, err := crypt.New([]byte("pass"), nil)
	assert.Nil(t, err)
	fmt.Println(string(salt))
	b, err := Encode(e, m)
	assert.Nil(t, err)
	fmt.Printf("%x\n", b)

	m2, err := Decode(e, b)
	assert.Nil(t, err)
	assert.Equal(t, m, m2)
	assert.Equal(t, `{"t":"message","m":"hello, world"}`, m.String())
	_, err = Decode([]byte("not pass"), b)
	assert.NotNil(t, err)
	_, err = Encode([]byte("0"), m)
	assert.NotNil(t, err)
}

func TestMessageNoPass(t *testing.T) {
	log.SetLevel("debug")
	m := Message{Type: TypeMessage, Message: "hello, world"}
	b, err := Encode(nil, m)
	assert.Nil(t, err)
	fmt.Printf("%x\n", b)

	m2, err := Decode(nil, b)
	assert.Nil(t, err)
	assert.Equal(t, m, m2)
	assert.Equal(t, `{"t":"message","m":"hello, world"}`, m.String())
}

func TestSend(t *testing.T) {
	server, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NoError(t, err)
	if err != nil {
		return
	}
	defer server.Close()

	type sendResult struct {
		message Message
		err     error
	}
	m := Message{Type: TypeMessage, Message: "hello, world"}
	e, salt, err := crypt.New([]byte("pass"), nil)
	log.Debug(salt)
	assert.NoError(t, err)
	if err != nil {
		return
	}
	serverResult := make(chan sendResult, 1)
	go func() {
		connection, acceptErr := server.Accept()
		if acceptErr != nil {
			serverResult <- sendResult{err: acceptErr}
			return
		}
		defer connection.Close()
		log.Debugf("client %s connected", connection.RemoteAddr().String())
		c := comm.New(connection)
		data, receiveErr := c.Receive()
		if receiveErr != nil {
			serverResult <- sendResult{err: receiveErr}
			return
		}
		decoded, decodeErr := Decode(e, data)
		serverResult <- sendResult{message: decoded, err: decodeErr}
	}()

	a, err := comm.NewConnection(server.Addr().String(), 10*time.Minute)
	assert.Nil(t, err)
	if err != nil {
		return
	}
	defer a.Close()

	assert.Nil(t, Send(a, e, m))
	select {
	case result := <-serverResult:
		assert.NoError(t, result.err)
		assert.Equal(t, m, result.message)
	case <-time.After(10 * time.Second):
		t.Fatal("server did not finish processing the message")
	}
}
