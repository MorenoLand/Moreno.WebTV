package main

import (
	"bufio"
	"bytes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func clientChallengeResponse(t *testing.T, initialKey, challenge string) (response string, requestKey, replyKey []byte) {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(initialKey)
	if err != nil || len(key) != 8 {
		t.Fatalf("initial key %q: %v", initialKey, err)
	}
	data, err := base64.StdEncoding.DecodeString(challenge)
	if err != nil || len(data) != 112 {
		t.Fatalf("challenge of %d bytes: %v", len(data), err)
	}
	plain := serviceDES(key, data[8:], true)
	if sum := md5.Sum(plain[:80]); !bytes.Equal(sum[:], plain[80:96]) || !bytes.Equal(plain[96:], bytes.Repeat([]byte{8}, 8)) {
		t.Fatal("challenge digest or padding does not match")
	}
	sum := md5.Sum(plain[:40])
	body := append(append(sum[:], plain[:40]...), bytes.Repeat([]byte{8}, 8)...)
	return base64.StdEncoding.EncodeToString(append(bytes.Clone(data[:8]), serviceDES(plain[72:80], body, false)...)), plain[40:56], plain[56:72]
}

func clientStream(t *testing.T, key []byte, incarnation uint32) *rc4.Cipher {
	t.Helper()
	sum := md5.Sum(append(binary.BigEndian.AppendUint32(bytes.Clone(key), incarnation), key...))
	stream, err := rc4.NewCipher(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func TestServiceSignsOnAndEncryptsPages(t *testing.T) {
	login := &serviceLogin{}
	connect := func() (net.Conn, *bufio.Reader) {
		connection, service := net.Pipe()
		t.Cleanup(func() { connection.Close() })
		go login.run(service, func() { t.Error("sign-on ended the call") })
		return connection, bufio.NewReader(connection)
	}
	connection, reader := connect()
	_, headers, _ := serviceExchange(t, connection, reader, "GET wtv-1800:/preregister\r\n\r\n")
	response, requestKey, replyKey := clientChallengeResponse(t, headers["wtv-initial-key"][0], headers["wtv-challenge"][0])
	connection, reader = connect()
	if status, headers, _ := serviceExchange(t, connection, reader, "GET "+serviceLoginURL+"\r\nwtv-challenge-response: "+response+"\r\n\r\n"); status != "200 OK" || len(headers["wtv-ticket"]) != 1 || headers["wtv-visit"][0] != serviceHome {
		t.Fatalf("sign-on %q %v", status, headers)
	}
	connection, reader = connect()
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(connection, "SECURE ON\r\nAccept-Language: en\r\nwtv-encryption: true\r\nwtv-incarnation:7\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	secure := secureConn{connection, cipher.StreamWriter{S: clientStream(t, requestKey, 7), W: connection}}
	replies := clientStream(t, replyKey, 7)
	for range 2 {
		status, headers, body := serviceExchange(t, secure, reader, "GET "+serviceHome+"\r\n\r\n")
		page := make([]byte, len(body))
		replies.XORKeyStream(page, []byte(body))
		if status != "200 OK" || len(headers["wtv-encrypted"]) != 1 || string(page) != serviceHomePage {
			t.Fatalf("home %q %v %q", status, headers, page)
		}
	}
}

type secureConn struct {
	net.Conn
	writer io.Writer
}

func (c secureConn) Write(data []byte) (int, error) { return c.writer.Write(data) }

func TestServiceRejectsWrongChallengeResponse(t *testing.T) {
	login := &serviceLogin{}
	if login.accepts("") {
		t.Fatal("response accepted before a challenge")
	}
	key, challenge := login.challenge()
	response, _, _ := clientChallengeResponse(t, key, challenge)
	login.challenge()
	if login.accepts(response) || login.accepts("") || login.accepts("AAAA") {
		t.Fatal("wrong response accepted")
	}
	key, challenge = login.challenge()
	if response, _, _ = clientChallengeResponse(t, key, challenge); !login.accepts(response) {
		t.Fatal("matching response refused")
	}
}

func TestServiceClosesSecureConnectionWithoutSession(t *testing.T) {
	connection, service := net.Pipe()
	defer connection.Close()
	go new(serviceLogin).run(service, func() {})
	connection.SetDeadline(time.Now().Add(5 * time.Second))
	go io.WriteString(connection, "SECURE ON\r\nwtv-encryption: true\r\nwtv-incarnation:1\r\n\r\n")
	if reply, err := io.ReadAll(connection); err != nil || len(reply) != 0 {
		t.Fatalf("reply %q, %v", reply, err)
	}
}

func TestServiceKeepsPlainConnectionWhenEncryptionIsOff(t *testing.T) {
	connection, service := net.Pipe()
	defer connection.Close()
	go new(serviceLogin).run(service, func() {})
	status, headers, body := serviceExchange(t, connection, bufio.NewReader(connection), "SECURE ON\r\nwtv-incarnation:1\r\n\r\nGET "+serviceHome+"\r\n\r\n")
	if status != "200 OK" || len(headers["wtv-encrypted"]) != 0 || body != serviceHomePage {
		t.Fatalf("home %q %v %q", status, headers, body)
	}
}
